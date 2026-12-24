// SPDX-License-Identifier: MPL-2.0

package ui

// The calls the agent makes between two messages, in one card (Settings:
// Group tool calls). While it works the last few are in view and roll up as
// new ones come in, so the chat keeps its height. Once it writes, or stops,
// the card folds to a line that says what was done, with the pictures it
// looked at in small below. A click on that line shows every call.

import (
	"fmt"
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/platform"
)

const (
	toolGroupWindow = 3 // the calls in view while the agent works
	toolGroupPad    = float32(6)
	toolGroupMotion = 280 * time.Millisecond
)

// toolCallsApart is Settings: Group tool calls, turned off.
var toolCallsApart bool

// toolGroup is one row of the transcript: calls that follow one another.
// A call alone looks as it does without the card.
type toolGroup struct {
	widget.BaseWidget
	ui   *desktopUI
	chat *conversation
	rows []*toolRow
	live bool // the agent may still add to it
	open bool // unfolded by a click

	pose, goal toolGroupPose // as drawn, and where it is going
	moving     *fyne.Animation
	width      float32

	pictures groupPictures
	words    string // what was done (agent.SummarizeTools), once asked for

	// The band worth drawing, in the group's coordinates: thousands of calls
	// can be unfolded, and only those around the view exist on screen.
	top, bottom float32
	drawn       *toolGroupRenderer
}

// toolGroupPose is all that moves in a group. Every change (a call comes in,
// the group folds, a first picture) goes from one pose to another, from
// wherever the last one had got to.
type toolGroupPose struct {
	card   float32 // 0: a call alone; 1: a card, with its title
	body   float32 // the height in which the calls show
	scroll float32 // how far they rolled up in it
	strip  float32 // the height of the pictures
	film   float32 // how far these slid left
}

func (pose toolGroupPose) towards(goal toolGroupPose, p float32) toolGroupPose {
	if p >= 1 {
		return goal
	}
	at := func(from, to float32) float32 { return from + (to-from)*p }
	return toolGroupPose{at(pose.card, goal.card), at(pose.body, goal.body), at(pose.scroll, goal.scroll), at(pose.strip, goal.strip), at(pose.film, goal.film)}
}

func newToolGroup(ui *desktopUI, chat *conversation) *toolGroup {
	group := &toolGroup{ui: ui, chat: chat, top: -math.MaxFloat32, bottom: math.MaxFloat32}
	group.ExtendBaseWidget(group)
	return group
}

// toolRowHeight is the height of a call, and of the group's title.
func toolRowHeight() float32 { return textSize("Ag", 13.5, fyne.TextStyle{}).Height + 12 }

// add puts a call at the end of the group.
func (group *toolGroup) add(row *toolRow) {
	row.group = group
	row.Hide() // until it is in view (arrange)
	group.rows = append(group.rows, row)
	group.live = group.chat.working()
	group.changed()
}

// setLive tells whether the agent is still at it: the group folds when not.
func (group *toolGroup) setLive(live bool) {
	if group.live != live {
		group.live = live
		group.changed()
	}
}

// changed brings the group up to date with its calls.
func (group *toolGroup) changed() {
	group.words = ""
	group.pictures.collect(group.rows)
	group.pictures.spread(group.width, group.open)
	group.move()
	if group.drawn != nil {
		group.drawn.head.Refresh()
	}
}

func (group *toolGroup) toggle() {
	if !group.open && group.pose.body == 0 {
		group.pose.scroll = 0 // unfolds from the first call
	}
	group.open = !group.open
	platform.Devf("ui", "tool group of %d calls open %v", len(group.rows), group.open)
	if group.open {
		group.ui.followTail = false // its title stays under the pointer
	}
	group.changed()
}

// target is the pose the group's state asks for.
func (group *toolGroup) target() toolGroupPose {
	row, count := toolRowHeight(), len(group.rows)
	pose := toolGroupPose{body: row, strip: group.pictures.height, film: group.pictures.film}
	if count < 2 {
		return pose
	}
	pose.card = 1
	switch {
	case group.open:
		pose.body = float32(count) * row
	case group.live:
		pose.body = float32(min(count, toolGroupWindow)) * row
		pose.scroll = float32(group.first()) * row
	default:
		pose.body, pose.scroll = 0, group.pose.scroll // closes over what it showed
	}
	return pose
}

// first is the first call in view while the agent works: the last ones are,
// or the one that waits for the user's approval.
func (group *toolGroup) first() int {
	first := max(0, len(group.rows)-toolGroupWindow)
	for i, row := range group.rows[:first] {
		if row.state == "pending" {
			return i
		}
	}
	return first
}

// move takes the group to its target.
func (group *toolGroup) move() {
	goal := group.target()
	if group.moving != nil && goal == group.goal {
		return // on its way there
	}
	stopMotion(&group.moving)
	group.goal = goal
	if goal == group.pose {
		return
	}
	if !group.placed() {
		group.pose = goal
		group.ui.items.changed(group)
		return
	}
	start := group.pose
	if window := toolGroupWindow * toolRowHeight(); goal.scroll-start.scroll > window {
		start.scroll = goal.scroll - window // many at once: only the last ones roll in
	}
	group.moving = motion(toolGroupMotion, easeOutCubic, func(p float32) {
		if !group.placed() { // another chat was opened meanwhile
			group.settle()
			return
		}
		group.show(start.towards(goal, p))
		if p >= 1 {
			group.moving = nil
			group.ui.followTail = group.ui.atTail()
		}
	})
}

// settle ends the group's motion at once.
func (group *toolGroup) settle() {
	stopMotion(&group.moving)
	group.pose = group.goal
}

// placed tells whether the group is in the chat on screen: only there does
// it move.
func (group *toolGroup) placed() bool {
	if group.ui.building || group.ui.loadingChat != nil {
		return false
	}
	_, placed := group.ui.items.index[group]
	return placed
}

func (group *toolGroup) show(pose toolGroupPose) {
	before := group.pose.height()
	group.pose = pose
	if pose.height() != before { // calls that only roll move nothing else in the chat
		group.ui.items.changed(group)
		group.ui.relayoutColumn()
	}
	if group.drawn != nil {
		group.drawn.arrange()
	}
}

func (pose toolGroupPose) height() float32 {
	return pose.card*(toolRowHeight()+2*toolGroupPad) + pose.body + pose.strip
}

// MinSize is known without drawing anything, as for the calls themselves.
func (group *toolGroup) MinSize() fyne.Size { return fyne.NewSize(120, group.pose.height()) }

// fit gives the group the width of the column, which its pictures wrap in.
func (group *toolGroup) fit(width float32) {
	if width == group.width {
		return
	}
	group.width = width
	group.pictures.spread(width, group.open)
	stopMotion(&group.moving)
	group.goal = group.target()
	group.pose = group.goal
}

// reveal tells which part of the group is around the view.
func (group *toolGroup) reveal(top, bottom float32) {
	group.top, group.bottom = top, bottom
	if group.drawn != nil {
		group.drawn.arrange()
	}
}

// title is what the group's first line says: what was done, how many calls
// there are while the agent works, and how many failed.
func (group *toolGroup) title() (title, count, failed string) {
	n := 0
	for _, row := range group.rows {
		if row.item.Failed != "" && row.item.Failed != stoppedCall {
			n++
		}
	}
	if n > 0 {
		failed = fmt.Sprintf("%d failed", n)
	}
	if group.live {
		return "Working", fmt.Sprintf("%d actions", len(group.rows)), failed
	}
	if group.words == "" {
		items := make([]agent.ChatItem, len(group.rows))
		for i, row := range group.rows {
			items[i] = row.item
		}
		group.words = agent.SummarizeTools(items)
	}
	return group.words, "", failed
}

func (group *toolGroup) CreateRenderer() fyne.WidgetRenderer {
	group.drawn = newToolGroupRenderer(group)
	return group.drawn
}

// ---------------------------------------------------------------------------
// In the transcript

// working tells whether the agent is at work in the chat.
func (chat *conversation) working() bool {
	if chat.server != nil {
		return chat.server.meta.Running
	}
	return chat.run != nil
}

// lastToolGroup is the group at the end of the transcript, nil when it ends
// with something else.
func (ui *desktopUI) lastToolGroup() *toolGroup {
	if n := len(ui.transcript.Objects); n > 0 {
		group, _ := ui.transcript.Objects[n-1].(*toolGroup)
		return group
	}
	return nil
}

// placeTool adds a call to the transcript: to the group at its end, or in a
// new one.
func (ui *desktopUI) placeTool(row *toolRow) {
	if toolCallsApart {
		ui.place(row)
		return
	}
	group := ui.lastToolGroup()
	if group == nil {
		group = newToolGroup(ui, row.chat)
		group.add(row)
		ui.place(group)
	} else {
		group.add(row)
	}
	ui.items.own(row, group)
}

// setGroupToolCalls groups the calls, or shows each on its own line again,
// in the chats on screen too.
func (ui *desktopUI) setGroupToolCalls(on bool) {
	if toolCallsApart == !on {
		return
	}
	toolCallsApart = !on
	platform.Devf("ui", "group tool calls %v", on)
	for _, pane := range ui.allPanes() {
		pane.regroupTools()
	}
	ui.save()
}

// regroupTools makes the transcript's rows follow the setting, in place: a
// reload would close the settings the user is in.
func (ui *desktopUI) regroupTools() {
	ui.cachedChat = nil // drawn the other way
	if load := ui.loadingChat; load != nil {
		ui.reloadChat(load.chat)
		return
	}
	var objects []fyne.CanvasObject
	var group *toolGroup
	ui.building = true
	for _, object := range ui.transcript.Objects {
		switch object := object.(type) {
		case *toolGroup:
			for _, row := range object.rows {
				row.group = nil
				row.Hide() // measured and shown again by the next layout
				delete(ui.items.owner, row)
				objects = append(objects, row)
			}
			continue
		case *toolRow:
			if !toolCallsApart {
				if group == nil {
					group = newToolGroup(ui, object.chat)
					objects = append(objects, group)
				}
				group.add(object)
				ui.items.own(object, group)
				continue
			}
		}
		if group != nil {
			group.setLive(false)
			group = nil
		}
		objects = append(objects, object)
	}
	ui.building = false
	ui.transcript.Objects = objects
	ui.items.swapped = true
	ui.relayoutColumn()
	canvas.Refresh(ui.transcript)
}

// ---------------------------------------------------------------------------
// Drawing

type toolGroupRenderer struct {
	group      *toolGroup
	card       *canvas.Rectangle
	head       *toolGroupHead
	rows       *fyne.Container // the calls in view, in clip
	clip       *container.Clip
	fade, foot *canvas.LinearGradient // over the call that leaves, and the one that comes in
	lo, hi     int                    // the calls in rows
	strip      *container.Clip
	objects    []fyne.CanvasObject
}

func newToolGroupRenderer(group *toolGroup) *toolGroupRenderer {
	renderer := &toolGroupRenderer{group: group, card: canvas.NewRectangle(colSurface), head: newToolGroupHead(group),
		rows: container.NewWithoutLayout(), fade: canvas.NewVerticalGradient(colSurface, withAlpha(colSurface, 0)),
		foot: canvas.NewVerticalGradient(withAlpha(colSurface, 0), colSurface)}
	renderer.card.CornerRadius, renderer.card.StrokeWidth = rounded(12), 1
	renderer.clip = container.NewClip(renderer.rows)
	renderer.strip = container.NewClip(group.pictures.box())
	renderer.objects = []fyne.CanvasObject{renderer.card, renderer.clip, renderer.fade, renderer.foot, renderer.head, renderer.strip}
	for _, row := range group.rows {
		row.Hide() // shown again when in view
	}
	renderer.arrange()
	return renderer
}

// arrange draws the group in its pose: only the calls and pictures around
// the view are there.
func (renderer *toolGroupRenderer) arrange() {
	group := renderer.group
	size, pose, height := group.Size(), group.pose, toolRowHeight()
	if size.Width <= 0 {
		return
	}
	inset := pose.card * toolGroupPad
	width := fyne.Max(0, size.Width-2*inset)
	renderer.card.Resize(size)
	showIf(renderer.card, pose.card > 0)
	if fill, stroke := withAlpha(colSurface, pose.card), withAlpha(colBorderSoft, pose.card); renderer.card.FillColor != fill || renderer.card.StrokeColor != stroke {
		renderer.card.FillColor, renderer.card.StrokeColor = fill, stroke
		renderer.card.Refresh()
	}
	renderer.head.Move(fyne.NewPos(inset, inset))
	renderer.head.Resize(fyne.NewSize(width, pose.card*height))
	renderer.head.appear(clamp01(pose.card*2 - 1)) // once the first call has made room

	top := inset + pose.card*height
	renderer.clip.Move(fyne.NewPos(inset, top))
	renderer.clip.Resize(fyne.NewSize(width, pose.body))
	showIf(renderer.clip, pose.body > 0)
	from := fyne.Max(pose.scroll, group.top-top+pose.scroll)
	to := fyne.Min(pose.scroll+pose.body, group.bottom-top+pose.scroll)
	lo := min(max(0, int(from/height)), len(group.rows))
	hi := max(lo, min(len(group.rows), int(math.Ceil(float64(to/height)))))
	if pose.body <= 0 {
		hi = lo
	}
	for i := renderer.lo; i < renderer.hi && i < len(group.rows); i++ {
		if i < lo || i >= hi {
			group.rows[i].Hide()
		}
	}
	shown := make([]fyne.CanvasObject, 0, hi-lo)
	for i, row := range group.rows[lo:hi] {
		row.Move(fyne.NewPos(0, float32(lo+i)*height-pose.scroll))
		row.Resize(fyne.NewSize(width, height))
		if !row.Visible() {
			row.Show()
			row.Refresh() // it may have changed while out of view
		}
		shown = append(shown, row)
	}
	if lo != renderer.lo || hi != renderer.hi || len(shown) != len(renderer.rows.Objects) {
		renderer.lo, renderer.hi, renderer.rows.Objects = lo, hi, shown
		canvas.Refresh(renderer.rows)
	}

	// The oldest call in view fades out under the title when there are more
	// above it, and one coming in clears as it arrives.
	above, below := float32(0), float32(0)
	if pose.body > 0 && !group.open {
		above = clamp01(pose.scroll/height) * 0.7
	}
	if group.moving != nil && group.live && !group.open {
		coming := fyne.Max(group.goal.scroll-pose.scroll, group.goal.body-pose.body)
		below = clamp01(coming / height)
	}
	shade := fyne.Min(height, pose.body)
	renderer.shade(renderer.fade, &renderer.fade.StartColor, above, fyne.NewPos(inset, top), fyne.NewSize(width, shade))
	renderer.shade(renderer.foot, &renderer.foot.EndColor, below, fyne.NewPos(inset, top+pose.body-shade), fyne.NewSize(width, shade))

	// Under the calls' words. What slides left is cut there.
	line := fyne.Max(0, width-groupPicturesLeft)
	renderer.strip.Move(fyne.NewPos(inset+groupPicturesLeft, top+pose.body))
	renderer.strip.Resize(fyne.NewSize(line, pose.strip))
	showIf(renderer.strip, pose.strip > 0)
	if pose.strip > 0 {
		at := top + pose.body
		group.pictures.arrange(group, line, pose.film, group.top-at, group.bottom-at)
	}
}

// shade draws one of the two gradients, its strength in steps: each is a
// picture made again.
func (renderer *toolGroupRenderer) shade(gradient *canvas.LinearGradient, end *color.Color, strength float32, at fyne.Position, size fyne.Size) {
	strength = quantize(strength, 10)
	showIf(gradient, strength > 0)
	if strength == 0 {
		return
	}
	gradient.Move(at)
	gradient.Resize(size)
	if ink := withAlpha(colSurface, strength); *end != ink {
		gradient.StartColor, gradient.EndColor = withAlpha(colSurface, 0), withAlpha(colSurface, 0)
		*end = ink
		gradient.Refresh()
	}
}

func showIf(object fyne.CanvasObject, show bool) {
	if show == object.Visible() {
		return
	}
	if show {
		object.Show()
	} else {
		object.Hide()
	}
}

func (renderer *toolGroupRenderer) Layout(fyne.Size) { renderer.arrange() }
func (renderer *toolGroupRenderer) MinSize() fyne.Size {
	return renderer.group.MinSize()
}
func (renderer *toolGroupRenderer) Objects() []fyne.CanvasObject { return renderer.objects }
func (renderer *toolGroupRenderer) Destroy() {
	if renderer.group.drawn == renderer {
		renderer.group.drawn = nil
	}
}

func (renderer *toolGroupRenderer) Refresh() {
	renderer.arrange()
	renderer.head.Refresh()
	for _, row := range renderer.rows.Objects {
		row.Refresh()
	}
}

// ---------------------------------------------------------------------------
// The title: a click unfolds the calls.

type toolGroupHead struct {
	widget.BaseWidget
	group   *toolGroup
	hover   float32
	anim    *fyne.Animation
	visible float32 // how far it has come in
}

func newToolGroupHead(group *toolGroup) *toolGroupHead {
	head := &toolGroupHead{group: group}
	head.ExtendBaseWidget(head)
	return head
}

func (head *toolGroupHead) Tapped(*fyne.PointEvent)        { head.group.toggle() }
func (head *toolGroupHead) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (head *toolGroupHead) MouseIn(*desktop.MouseEvent)    { head.fade(1) }
func (head *toolGroupHead) MouseMoved(*desktop.MouseEvent) {}
func (head *toolGroupHead) MouseOut()                      { head.fade(0) }

func (head *toolGroupHead) fade(to float32) {
	stopMotion(&head.anim)
	from := head.hover
	head.anim = motion(130*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		head.hover = from + (to-from)*p
		head.Refresh()
	})
}

// appear fades the title in and out, in steps: each colour of a text is a
// texture.
func (head *toolGroupHead) appear(visible float32) {
	visible = quantize(visible, 4)
	showIf(head, visible > 0)
	if visible != head.visible {
		head.visible = visible
		head.Refresh()
	}
}

func (head *toolGroupHead) CreateRenderer() fyne.WidgetRenderer {
	renderer := &toolGroupHeadRenderer{head: head, bg: canvas.NewRectangle(color.Transparent), icon: canvas.NewImageFromResource(nil),
		title: textLine("", 13.5, colText), count: textLine("", 12.5, colFaint), failed: textLine("", 12.5, colDanger)}
	renderer.bg.CornerRadius = rounded(8)
	renderer.icon.FillMode = canvas.ImageFillContain
	renderer.Refresh()
	return renderer
}

type toolGroupHeadRenderer struct {
	head                 *toolGroupHead
	bg                   *canvas.Rectangle
	icon                 *canvas.Image
	title, count, failed *canvas.Text
	full                 string // untruncated title
}

func (renderer *toolGroupHeadRenderer) MinSize() fyne.Size {
	return fyne.NewSize(120, toolRowHeight())
}

// Layout lines the title up with the calls under it.
func (renderer *toolGroupHeadRenderer) Layout(size fyne.Size) {
	renderer.bg.Resize(size)
	renderer.icon.Resize(fyne.NewSquareSize(toolRowIcon))
	renderer.icon.Move(fyne.NewPos(toolRowPadX, (size.Height-toolRowIcon)/2))
	x, right := toolRowPadX+toolRowIcon+8, float32(0)
	for _, text := range []*canvas.Text{renderer.count, renderer.failed} {
		if text.Text != "" {
			right += 10 + text.MinSize().Width
		}
	}
	renderer.title.Text = fitText(renderer.full, renderer.title.TextSize, renderer.title.TextStyle, size.Width-x-right-toolRowPadX)
	for _, text := range []*canvas.Text{renderer.title, renderer.count, renderer.failed} {
		if text.Text == "" {
			continue
		}
		min := text.MinSize()
		text.Move(fyne.NewPos(x, (size.Height-min.Height)/2))
		text.Resize(min)
		x += min.Width + 10
	}
}

func (renderer *toolGroupHeadRenderer) Refresh() {
	head := renderer.head
	if !head.Visible() {
		return
	}
	renderer.full, renderer.count.Text, renderer.failed.Text = head.group.title()
	renderer.title.Color = withAlpha(colText, head.visible)
	renderer.count.Color = withAlpha(colFaint, head.visible)
	renderer.failed.Color = withAlpha(colDanger, head.visible)
	renderer.bg.FillColor = mix(color.NRGBA{}, colHover, head.hover)
	chevron := iconChevronRight
	if head.group.open {
		chevron = iconChevron
	}
	if icon := tinted(chevron, colMuted); icon != renderer.icon.Resource {
		renderer.icon.Resource = icon
		renderer.icon.Refresh()
	}
	renderer.icon.Translucency = float64(1 - head.visible)
	renderer.Layout(head.Size())
	for _, object := range []fyne.CanvasObject{renderer.bg, renderer.title, renderer.count, renderer.failed} {
		object.Refresh()
	}
}

func (renderer *toolGroupHeadRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{renderer.bg, renderer.icon, renderer.title, renderer.count, renderer.failed}
}

func (renderer *toolGroupHeadRenderer) Destroy() {}
