// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/browser"
	"1loop/internal/core"
)

// toolPanel is the foldable panel on the right of the conversation. Each
// tool call opened from the transcript gets a tab showing the call itself
// (command, path, diff), its full output and how long it ran.
type toolPanel struct {
	ui     *desktopUI
	view   fyne.CanvasObject
	strip  *tabStrip // the tabs (panel_strip.go)
	body   *kineticScroll
	page   *fyne.Container
	texts  []*outputView // the code wells of the call on display
	tabs   []panelTab
	active int
	owner  *conversation // the chat whose panel this is now; nil on the start screen
	home   panelState    // the start screen's own panel
	width  float32       // this chat's width, 0 for the default one
	shown  float32       // 0 folded .. 1 open, eased by slide
	target float32       // where the slide is going
	snap   bool          // the conversation is too long to follow the slide frame by frame
	anim   *fyne.Animation
	header *fyne.Container // the tabs and buttons on top: the panel toggle lies over its end

	resizePending bool
	openCommands  map[string]bool // the background commands shown in full in the Tasks tab, by task

	// The Background tab (background_tab.go, #597): the command to bring
	// into view, and whose output is open, by task.
	backgroundFocus string
	backgroundOpen  map[string]bool

	uses     int64 // counts the tabs shown, to tell the last used (panelTab.used)
	stop     chan struct{}
	stopOnce sync.Once
}

type panelTab struct {
	kind            string // "tool", "todo", "changes", "files", "terminal", "browser" or "github": what to open again with the chat
	chat            *conversation
	index           int
	title           string
	icon            fyne.Resource
	content         fyne.CanvasObject
	browser         *browser.Page
	terminal        *panelTerminal
	cancel          func()
	todoChat        *conversation
	todoView        *fyne.Container
	todoContext     *fyne.Container
	todoContextText string
	todoUsage       *contextUsageState // what the user opened in the context breakdown
	todoTimes       map[string]*canvas.Text
	todoMarks       []*taskMark  // the rings of the list as drawn, stopped when it is drawn again
	goalClock       *canvas.Text // the goal card's time spent, ticking while the agent works (goal.go)
	workspace       string       // manual tabs belong to a workspace, not a transcript item
	files           *fileBrowser
	review          *reviewView // an edit waiting for approval (review.go)
	ref             string      // github: the issue or pull request shown, owner/name#N
	used            int64       // when it was last shown, by toolPanel.uses: the strip keeps the last ones in view

	backgroundChat   *conversation // commands: the chat whose background commands it shows
	backgroundView   *fyne.Container
	backgroundScroll *kineticScroll
}

const panelWidth = 840

// panelButtonPad makes the header's buttons as high as its tabs.
const panelButtonPad = (stripHeight - 18) / 2

// panelHeaderPad is the room around the panel's tabs.
const panelHeaderPad = 4

func newToolPanel(ui *desktopUI) *toolPanel {
	panel := &toolPanel{ui: ui, active: -1, openCommands: map[string]bool{}, backgroundOpen: map[string]bool{}, stop: make(chan struct{})}
	go func() {
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ui.ctx.Done():
				return
			case <-panel.stop:
				return
			case <-timer.C:
				fyne.Do(func() {
					if ui.ctx.Err() == nil {
						panel.tickTodoClocks()
						panel.tickBackground()
					}
				})
			}
		}
	}()
	panel.strip = newTabStrip(panel)
	add := newRow("", iconPlus, styleWindow, nil)
	add.padPx = panelButtonPad
	add.onTap = func() {
		ui := panel.ui // the pane with the focus, in a split window (panes.go)
		if ui.server != nil {
			ui.server.panelMenu(add)
			return
		}
		showMenu(ui.window, add, []menuAction{
			{label: "Tasks", icon: iconCheck, run: panel.openTodo},
			{label: "Background", icon: toolGlyph("shell"), run: func() { panel.openBackground(ui.current, "") }},
			{label: "Browser", icon: iconBrowser, run: panel.openBrowser},
			{label: "Terminal", icon: toolGlyph("shell"), run: panel.openTerminal},
			{label: "Git changes", icon: iconBranch, run: panel.openChanges},
			{label: "Files", icon: iconFolder, run: panel.openFiles},
		})
	}
	// The fold button is the window's panel toggle, laid over this slot
	// (splitLayout), so it stays where it is when the panel folds.
	fold := canvas.NewRectangle(color.Transparent)
	fold.SetMinSize(ui.panelToggle.MinSize())
	panel.hint(add, "Open a tab")
	header := container.New(panelHeaderLayout{}, panel.strip, add, fold)
	panel.header = header
	rule := canvas.NewRectangle(colBorderSoft)
	rule.SetMinSize(fyne.NewSize(0, 1))
	panel.body = newKineticVScroll(spacer(0, 0))
	panel.body.OnScrolled = func(fyne.Position) { panel.place() }
	panel.page = container.NewStack(panel.body)
	card := canvas.NewRectangle(colSurface)
	card.CornerRadius = rounded(12)
	card.StrokeColor = colBorderSoft
	card.StrokeWidth = 1
	content := container.NewBorder(container.NewVBox(padded(panelHeaderPad, panelHeaderPad, panelHeaderPad, panelHeaderPad, header), rule), nil, nil, nil, panel.page)
	// The panel goes nearly to the window's edges: only a thin margin, which
	// also leaves the window's own resize border within reach.
	panel.view = padded(0, 6, 0, 6, container.NewStack(blurBehind("panel", card, &colSurface), content))
	panel.render()
	return panel
}

// splitLayout gives the panel its slice of the width as it slides in.
type splitLayout struct{ toolPanel *toolPanel }

func (layoutSpec splitLayout) width(total float32) float32 {
	width := layoutSpec.toolPanel.width
	if width <= 0 {
		width = layoutSpec.toolPanel.ui.panelWidth // the last width chosen anywhere
	}
	if width <= 0 {
		width = fyne.Min(panelWidth, total*0.58)
	}
	return panelWidthWithin(width, total)
}

// The least the chat and the panel get side by side; with less than both,
// the panel covers the chat instead of crushing it (#429).
const chatLeast, panelLeast = 300, 280

func panelCovers(total float32) bool { return total < chatLeast+panelLeast }

func panelWidthWithin(width, total float32) float32 {
	if panelCovers(total) {
		return fyne.Max(0, total)
	}
	chat := fyne.Max(chatLeast, fyne.Min(360, total-320)) // the chat gives up room first
	return fyne.Max(panelLeast, fyne.Min(width, total-chat))
}

func (layoutSpec splitLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return objects[0].MinSize()
}

func (layoutSpec splitLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	ui := layoutSpec.toolPanel.ui
	panes := ui.panesOf() // every pane follows its answer as the panel takes room (panes.go)
	following := make([]bool, len(panes))
	for i, pane := range panes {
		following[i] = pane.followTail
	}
	previousWidth := objects[0].Size().Width
	full := layoutSpec.width(size.Width)
	width := full * layoutSpec.toolPanel.shown
	covered := panelCovers(size.Width)
	if covered { // at its full width, under the panel
		objects[0].Resize(size)
	} else if layoutSpec.toolPanel.snap {
		// Wrapping a long conversation again on every frame is what made
		// the slide stutter: it takes its final width at once instead.
		objects[0].Resize(fyne.NewSize(size.Width-full*layoutSpec.toolPanel.target, size.Height))
	} else {
		objects[0].Resize(fyne.NewSize(size.Width-width, size.Height))
	}
	// Covered for good, nothing of it shows through a translucent panel.
	if covered && layoutSpec.toolPanel.shown >= 1 {
		objects[0].Hide()
	} else {
		objects[0].Show()
	}
	if objects[0].Size().Width != previousWidth {
		for i, pane := range panes {
			if following[i] && pane.scroll != nil {
				pane.scroll.ScrollToBottom()
				pane.followTail = true
			}
		}
	}
	// Folded, the panel waits just past the right edge of the window,
	// hidden: in a split window that is where the next pane is (panes.go).
	objects[1].Move(fyne.NewPos(size.Width-width, 0))
	objects[1].Resize(fyne.NewSize(full, size.Height))
	if width <= 0 && layoutSpec.toolPanel.target <= 0 {
		objects[1].Hide()
	} else {
		objects[1].Show()
	}
	objects[2].Move(fyne.NewPos(size.Width-width-4, 0))
	objects[2].Resize(fyne.NewSize(8, size.Height-6))
	if layoutSpec.toolPanel.target > 0 {
		objects[2].Show()
	} else {
		objects[2].Hide()
	}
	// The panel toggle, at the end of the panel's header (its view's and
	// header's margins), open or folded alike.
	toggle := objects[3].MinSize()
	row := layoutSpec.toolPanel.header.MinSize().Height
	objects[3].Resize(toggle)
	// In a split window, folded, it sits under the last pane's header, not
	// over its ✕ (#285); it rises to the panel's header as the panel opens.
	drop := float32(0)
	if ui.isSplit() {
		drop = paneHeadHeight * (1 - fyne.Min(1, layoutSpec.toolPanel.shown))
	}
	objects[3].Move(fyne.NewPos(size.Width-6-panelHeaderPad-toggle.Width, drop+panelHeaderPad+(row-toggle.Height)/2))
}

type panelResizeHandle struct {
	widget.BaseWidget
	panel *toolPanel
	grip  *canvas.Rectangle
}

func newPanelResizeHandle(panel *toolPanel) *panelResizeHandle {
	handle := &panelResizeHandle{panel: panel, grip: canvas.NewRectangle(colBorderSoft)}
	handle.grip.CornerRadius = 1
	handle.grip.SetMinSize(fyne.NewSize(2, 40))
	handle.ExtendBaseWidget(handle)
	return handle
}

func (handle *panelResizeHandle) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewCenter(handle.grip))
}

func (handle *panelResizeHandle) Cursor() desktop.Cursor { return desktop.HResizeCursor }
func (handle *panelResizeHandle) MouseIn(*desktop.MouseEvent) {
	handle.grip.FillColor = colAmber
	handle.grip.Refresh()
}

func (handle *panelResizeHandle) MouseMoved(*desktop.MouseEvent) {}
func (handle *panelResizeHandle) MouseOut() {
	handle.grip.FillColor = colBorderSoft
	handle.grip.Refresh()
}

func (handle *panelResizeHandle) Dragged(e *fyne.DragEvent) {
	panel := handle.panel
	if panel.anim != nil {
		panel.anim.Stop()
	}
	panel.shown, panel.target, panel.snap = 1, 1, false
	total := panel.ui.split.Size().Width
	panel.width = panelWidthWithin((splitLayout{panel}).width(total)-e.Dragged.DX, total)
	panel.ui.panelWidth = panel.width // what a chat without a width of its own takes
	// GLFW can deliver many pointer movements before the next frame. Only
	// the latest width needs to reflow the conversation.
	panel.resizePending = true
}

func (panel *toolPanel) flushResize() {
	if panel.resizePending {
		panel.resizePending = false
		relayout(panel.ui.split)
	}
}

func (handle *panelResizeHandle) DragEnd() {
	handle.panel.flushResize()
	handle.panel.ui.save()
}

func (panel *toolPanel) slide(to float32) {
	if panel.anim != nil {
		panel.anim.Stop()
	}
	from := panel.shown
	panel.target, panel.snap = to, false
	panel.syncBrowsers()
	panel.anim = motion(200*time.Millisecond, easeOutQuint, func(t float32) {
		panel.shown = from + (to-from)*t
		started := time.Now()
		relayout(panel.ui.split) // never Refresh: it would redraw the whole conversation on every frame
		if time.Since(started) > 8*time.Millisecond {
			panel.snap = true
		}
		if t >= 1 {
			panel.snap = false
		}
	})
	panel.ui.panelToggle.SetSelected(to > 0)
	for _, pane := range panel.ui.panesOf() {
		pane.relayoutColumn()
	}
	panel.syncRows()
	if to > 0 { // the context changed while the panel was folded: it was not redrawn
		panel.refreshTodoStatus()
	}
	panel.ui.save() // open or folded is part of what the chat remembers
}

func (panel *toolPanel) fold()   { panel.slide(0) }
func (panel *toolPanel) unfold() { panel.slide(1) }

// of is the side panel of the window showing chat (windows.go), else this
// one.
func (panel *toolPanel) of(chat *conversation) *toolPanel {
	if panel.ui == nil {
		return panel
	}
	if view := panel.ui.viewOf(chat); view.panel != nil {
		return view.panel
	}
	return panel
}

func (panel *toolPanel) find(chat *conversation, index int) int {
	for i, tab := range panel.tabs {
		if tab.chat == chat && tab.index == index {
			return i
		}
	}
	return -1
}

// showing reports whether a call is the one the panel shows.
func (panel *toolPanel) showing(chat *conversation, index int) bool {
	panel = panel.of(chat)
	return panel.shown > 0 && panel.active >= 0 && panel.find(chat, index) == panel.active
}

// open shows a call, in its existing tab or a new one.
func (panel *toolPanel) open(chat *conversation, index int) {
	panel = panel.of(chat)
	if chat != panel.owner && chat != nil { // another pane's chat: its own tabs get it, for when it has the focus
		state := panel.stateOf(chat)
		state.tabs = append(state.tabs, panelTab{kind: "tool", chat: chat, index: index})
		state.active, state.open = len(state.tabs)-1, true
		panel.renderStrip()
		return
	}
	i := panel.find(chat, index)
	if i < 0 {
		panel.tabs = append(panel.tabs, panelTab{kind: "tool", chat: chat, index: index})
		i = len(panel.tabs) - 1
	}
	panel.choose(i)
	if panel.shown < 1 {
		panel.unfold()
	}
}

func (panel *toolPanel) choose(i int) {
	panel.display(i)
	if terminal := panel.tabs[i].terminal; terminal != nil {
		panel.ui.window.Canvas().Focus(terminal.widget)
	}
}

// display is choose without giving the keyboard to what the tab holds.
func (panel *toolPanel) display(i int) {
	if panel.active != i {
		panel.releaseKeys()
	}
	panel.active = i
	panel.render()
	panel.refreshTodoStatus() // the context changed while another tab was shown: it was not redrawn
	panel.body.ScrollToTop()
	panel.ui.save()
}

// releaseKeys is for when the tab shown goes: a terminal or a page that no
// longer shows must not go on taking the keys, nor the shortcuts.
func (panel *toolPanel) releaseKeys() {
	view := panel.ui.window.Canvas()
	if object, ok := view.Focused().(fyne.CanvasObject); ok && holds(panel.page, object) {
		view.Unfocus()
	}
}

func (panel *toolPanel) close(i int) {
	if i == panel.active {
		panel.releaseKeys()
	}
	panel.tabs[i].dispose()
	panel.tabs = append(panel.tabs[:i], panel.tabs[i+1:]...)
	switch {
	case len(panel.tabs) == 0:
		panel.active = -1
		panel.render()
		panel.fold()
		return
	default:
		panel.active = activeAfterClose(panel.active, i, len(panel.tabs))
	}
	panel.render()
	panel.ui.save()
}

// activeAfterClose is the active tab once tab closed is gone, remaining
// tabs left: the same tab when another one closed, the next one (or the
// new last) when it was the one closed, -1 when none remain.
func activeAfterClose(active, closed, remaining int) int {
	if active > closed {
		active--
	}
	return min(active, remaining-1)
}

func (tab panelTab) dispose() {
	if tab.browser != nil {
		tab.browser.Close()
	}
	if tab.terminal != nil {
		tab.terminal.close()
	}
	if tab.cancel != nil {
		tab.cancel()
	}
}

// dispose ends what every chat's panel runs (terminals, loads), on closing.
func (panel *toolPanel) dispose() {
	panel.stash()
	for _, tab := range panel.home.tabs {
		tab.dispose()
	}
	for _, chat := range panel.ui.chats {
		chat.disposePanel()
	}
	if panel.ui.browser != nil {
		panel.ui.browser.Cancel()
	}
}

// changed refreshes the panel when a call it shows gets its result.
func (panel *toolPanel) changed(chat *conversation, index int) {
	panel = panel.of(chat)
	if i := panel.find(chat, index); i >= 0 {
		panel.render()
	}
}

func (panel *toolPanel) renderStrip() {
	if panel.active >= 0 && panel.active < len(panel.tabs) {
		panel.uses++
		panel.tabs[panel.active].used = panel.uses
	}
	panel.strip.set(panel.stripTabs())
}

// hint names one of the header's buttons under the pointer.
func (panel *toolPanel) hint(button *tapRow, text string) {
	button.onHover = func(in bool) {
		if tips := panel.ui.tips; tips != nil && in {
			tips.show(button, text)
		} else if tips != nil {
			tips.hide()
		}
	}
}

// panelHeaderLayout puts the strip first, then the buttons, against the
// right edge: the strip takes the width those that show leave.
type panelHeaderLayout struct{}

const panelHeaderGap = 2

func (panelHeaderLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	size := fyne.Size{}
	for i, object := range objects {
		if !object.Visible() {
			continue
		}
		least := object.MinSize()
		size.Width += least.Width
		if i > 0 {
			size.Width += panelHeaderGap
		}
		size.Height = max(size.Height, least.Height)
	}
	return size
}

func (panelHeaderLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	right := size.Width
	for i := len(objects) - 1; i > 0; i-- {
		if !objects[i].Visible() {
			continue
		}
		least := objects[i].MinSize()
		right -= least.Width
		objects[i].Resize(least)
		objects[i].Move(fyne.NewPos(right, (size.Height-least.Height)/2))
		right -= panelHeaderGap
	}
	objects[0].Move(fyne.Position{})
	objects[0].Resize(fyne.NewSize(max(0, right-2), size.Height))
}

func (panel *toolPanel) render() {
	if panel.ui.server != nil {
		defer panel.ui.server.activateTabs()
	}
	panel.renderStrip()
	panel.syncBrowsers()
	panel.texts = nil
	if panel.active >= 0 {
		tab := panel.tabs[panel.active]
		if tab.content != nil {
			panel.page.Objects = []fyne.CanvasObject{tab.content}
		} else {
			item := tab.chat.Items[tab.index]
			if item.Diff != "" {
				panel.page.Objects = []fyne.CanvasObject{container.NewBorder(padded(6, 8, 14, 14, panel.ui.selectable(toolDetailHeading(item, runState(tab.chat, tab.index)))), nil, nil, nil, newDiffView(item.Diff))}
			} else {
				panel.body.Content = padded(6, 18, 14, 14, panel.details(item, runState(tab.chat, tab.index)))
				panel.page.Objects = []fyne.CanvasObject{panel.body}
			}
		}
	} else {
		panel.page.Objects = []fyne.CanvasObject{padded(28, 20, 20, 20, container.NewVBox(textLine("Side panel", 18, colText), note("Open a browser, terminal or Git changes with the + button, or click a tool call in the conversation.")))}
	}
	panel.page.Refresh()
	panel.body.Refresh()
	panel.place()
	panel.syncRows()
}

// redraw paints the panel again once it is back on screen. Texts that were
// written while it was hidden (a call finishing behind Settings) were never
// queued for painting, so their commands stayed blank until the surface was
// redrawn by something else (#492).
func (panel *toolPanel) redraw() {
	panel.place()
	for _, well := range panel.texts {
		well.Refresh()
	}
	panel.view.Refresh()
}

// place tells each code well which of its rows the panel shows.
func (panel *toolPanel) place() {
	for _, text := range panel.texts {
		if offset, ok := offsetIn(panel.body.Content, text); ok {
			top := panel.body.Offset.Y - offset.Y
			text.show(top, top+panel.body.Size().Height)
		}
	}
}

// holds reports whether target is root or somewhere inside it, in what
// scrolls and in a browser's view too.
func holds(root, target fyne.CanvasObject) bool {
	if root == target {
		return true
	}
	switch root := root.(type) {
	case *fyne.Container:
		return slices.ContainsFunc(root.Objects, func(object fyne.CanvasObject) bool { return holds(object, target) })
	case *browserView:
		return holds(root.content, target)
	case *container.Scroll:
		return holds(root.Content, target)
	case *kineticScroll:
		return holds(root.Content, target)
	}
	return false
}

// offsetIn is where target sits inside root, through nested containers.
func offsetIn(root, target fyne.CanvasObject) (fyne.Position, bool) {
	if root == target {
		return fyne.Position{}, true
	}
	if c, ok := root.(*fyne.Container); ok {
		for _, object := range c.Objects {
			if pos, found := offsetIn(object, target); found {
				return object.Position().Add(pos), true
			}
		}
	}
	return fyne.Position{}, false
}

// placedLayout lays out like the layout it wraps, then reports it: the
// wells below a section that changed height have moved.
type placedLayout struct {
	inner fyne.Layout
	after func()
}

func (layoutSpec placedLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return layoutSpec.inner.MinSize(objects)
}

func (layoutSpec placedLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	layoutSpec.inner.Layout(objects, size)
	layoutSpec.after()
}

// syncRows highlights the transcript row of the call on display.
func (panel *toolPanel) syncRows() {
	for _, object := range panel.ui.transcript.Objects {
		if row, ok := object.(*toolRow); ok {
			if selected := panel.showing(row.chat, row.index); selected != row.selected {
				row.selected = selected
				row.Refresh()
			}
		}
	}
}

// details lays out one call: a heading with its outcome, then the call and
// what it returned.
func toolDetailHeading(item agent.ChatItem, state string) fyne.CanvasObject {
	running := state == "pending" || state == "running"
	verb, target, _ := agent.DescribeTool(item, running)
	icon := canvas.NewImageFromResource(tinted(itemGlyph(item), colText))
	icon.SetMinSize(fyne.NewSquareSize(20))
	heading := verb + " " + target
	if item.Tool == "shell" {
		heading = verb + " a command"
	}
	title := plainFlow(heading, theme.TextSize(), colText)
	title.bold = true

	// Outcome line: status, size of the change, timing.
	var facts []fyne.CanvasObject
	fact := func(text string, ink color.NRGBA) { facts = append(facts, textLine(text, 12.5, ink)) }
	switch {
	case state == "pending":
		fact("Awaiting your approval", colAmber)
	case running:
		fact("Running…", colAmber)
	case item.Failed == stoppedCall:
		fact("Stopped before it finished", colMuted)
	case item.Failed != "":
		fact(shortError(item.Failed), colDanger)
	case item.Tool == "shell":
		fact("Exit 0", colAdded)
	default:
		fact("Done", colAdded)
	}
	if item.Diff != "" {
		added, removed := diffStat(item.Diff)
		fact(fmt.Sprintf("+%d", added), colAdded)
		fact(fmt.Sprintf("−%d", removed), colDanger)
	}
	if item.Millis > 0 {
		fact(elapsed(item.Millis), colMuted)
	}
	line := container.New(layout.NewCustomPaddedHBoxLayout(10), facts...)
	return container.NewBorder(nil, nil, container.NewVBox(padded(9, 0, 0, 0, icon)), nil,
		container.NewVBox(padded(8, 8, 8, 8, title), padded(0, 0, 8, 0, line)))
}

func (panel *toolPanel) details(item agent.ChatItem, state string) fyne.CanvasObject {
	running := state == "pending" || state == "running"
	_, command, _ := agent.ToolArgs(item.Args)
	sections := container.New(placedLayout{layout.NewVBoxLayout(), panel.place}, panel.ui.selectable(toolDetailHeading(item, state)))
	add := func(name, text, empty string) {
		sections.Add(spacer(0, 10))
		sections.Add(panel.section(name, text, empty))
	}
	switch item.Tool {
	case "shell":
		add("Command", command, "")
		add("Output", item.Text, outputPlaceholder(running, "No output"))
	case "edit_file", "apply_patch":
		add("Changes", item.Diff, outputPlaceholder(running, "No diff recorded"))
	case "read_file":
		if agent.ReadsImage(item) && (strings.TrimSpace(item.Text) == "" || (len(agent.ToolImages(item)) > 0 && agent.IsImagePlaceholderText(item.Text))) {
			break // a picture: shown below, there is no text to show (#815)
		}
		add("Content", item.Text, outputPlaceholder(running, "Empty file"))
	case "list_directory":
		add("Entries", item.Text, outputPlaceholder(running, "Empty directory"))
	case "memory": // a change shows as its diff (render)
		add("Memory", item.Text, outputPlaceholder(running, "Nothing saved"))
	case "request_user_input", "AskUserQuestion": // the questions as asked, and what was answered
		if asked, ok := agent.AskedQuestions(item); ok {
			sections.Add(spacer(0, 10))
			sections.Add(questionsPreview(asked, running))
			break
		}
		if item.Args != "" {
			add("Arguments", item.Args, "")
		}
		add("Output", agent.ToolText(item), outputPlaceholder(running, "No output"))
	default:
		if item.Args != "" {
			add("Arguments", item.Args, "")
		}
		add("Output", agent.ToolText(item), outputPlaceholder(running, "No output"))
	}
	for _, part := range agent.ToolImages(item) {
		sections.Add(spacer(0, 10))
		sections.Add(panel.picture(item.Tool, part))
	}
	if item.Failed != "" && item.Failed != stoppedCall {
		add("Error", item.Failed, "")
	}
	return sections
}

// toolPictureSide bounds the picture a detail view keeps decoded; the full
// one is decoded again only while it is open.
const toolPictureSide = 960

// picture is a captioned picture a tool returned, what the model saw, or a
// note when it can no longer be shown. A click opens it at full size.
func (panel *toolPanel) picture(tool string, part core.ImagePart) fyne.CanvasObject {
	name := "Image"
	if tool == "phone_use" || tool == "computer_use" || strings.HasPrefix(tool, "browser_") || strings.HasPrefix(tool, "terminal_") {
		name = "Screenshot"
	}
	caption := textLine(strings.ToUpper(name), 11.5, colFaint)
	caption.TextStyle = fyne.TextStyle{Bold: true}
	img := decodePicture(part)
	if img == nil {
		missing := textLine("This "+strings.ToLower(name)+" is no longer available: its file was deleted.", 13, colMuted)
		return container.NewVBox(padded(0, 4, 2, 0, caption), surface(padded(14, 14, 12, 12, missing), colCode, colBorderSoft, 10, 0))
	}
	bounds := img.Bounds()
	view := canvas.NewImageFromImage(thumbnail(img, toolPictureSide))
	view.FillMode = canvas.ImageFillContain
	view.SetMinSize(fyne.NewSize(320, min(480, max(160, 320*float32(bounds.Dy())/float32(bounds.Dx())))))
	open := newTapArea(func() { panel.ui.openPicture(name, part) })
	return container.NewVBox(padded(0, 4, 2, 0, caption), container.NewStack(surface(view, colCode, colBorderSoft, 10, 0), open))
}

func decodePicture(part core.ImagePart) image.Image {
	raw, err := base64.StdEncoding.DecodeString(part.Data)
	if err != nil || len(raw) == 0 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Empty() {
		return nil
	}
	return img
}

func outputPlaceholder(running bool, empty string) string {
	if running {
		return "Waiting for the result…"
	}
	return empty
}

// section is a captioned code well with its own copy button.
func (panel *toolPanel) section(name, text, empty string) fyne.CanvasObject {
	caption := textLine(strings.ToUpper(name), 11.5, colFaint)
	caption.TextStyle = fyne.TextStyle{Bold: true}
	if text == "" {
		return container.NewVBox(padded(0, 4, 2, 0, caption), padded(0, 0, 2, 0, textLine(empty, 13, colFaint)))
	}
	var copyButton *tapRow
	copyButton = newRow("Copy", iconCopy, styleChip, func() {
		fyne.CurrentApp().Clipboard().SetContent(text)
		copyButton.SetText("Copied")
		time.AfterFunc(1400*time.Millisecond, func() { fyne.Do(func() { copyButton.SetText("Copy") }) })
	})
	actions := container.NewHBox(copyButton)
	if strings.Count(text, "\n") >= 8 || len(text) > 600 { // a few lines read well enough where they are
		actions.Objects = []fyne.CanvasObject{newRow("Expand", iconMaximize, styleChip, func() { panel.ui.showOutput(name, text) }), copyButton}
	}
	header := container.NewBorder(nil, nil, container.NewCenter(caption), actions)
	well := newOutputView(strings.TrimRight(text, "\n"))
	panel.texts = append(panel.texts, well)
	return container.NewVBox(padded(0, 2, 2, 0, header), surface(panel.ui.selectable(well), colCode, colBorderSoft, 10, 12))
}

// showOutput shows a call's command or output as large as the window
// allows: the side panel is often too narrow to read a log in.
func (ui *desktopUI) showOutput(name, text string) {
	area := ui.window.Canvas().Size()
	well := newOutputView(strings.TrimRight(text, "\n"))
	scroll := newKineticVScroll(padded(12, 12, 12, 12, ui.selectable(well)))
	scroll.SetMinSize(fyne.NewSize(area.Width-160, area.Height-220))
	scroll.OnScrolled = func(offset fyne.Position) {
		well.show(offset.Y-12, offset.Y-12+scroll.Size().Height)
	}
	var copyButton *tapRow
	copyButton = newRow("Copy", iconCopy, styleOutline, func() {
		fyne.CurrentApp().Clipboard().SetContent(text)
		copyButton.SetText("Copied")
		time.AfterFunc(1400*time.Millisecond, func() { fyne.Do(func() { copyButton.SetText("Copy") }) })
	})
	var dialog *sheet
	closeButton := newRow("Close", nil, styleOutline, func() { dialog.dismiss() })
	dialog = ui.modal(name, surface(scroll, colCode, colBorderSoft, 10, 0), area.Width-80, nil, copyButton, closeButton)
}

// outputView shows a command, a diff or an output of any length at the cost
// of one screenful. The font is monospace, so lines wrap by column count,
// and only the rows inside the panel's viewport exist as canvas objects.
// (A Label laid every row of a long log out again on each refresh: a 30 000
// character output froze the window while the panel slid in.)
type outputView struct {
	widget.BaseWidget
	lines       []string
	diff        bool
	cols        int
	rows        []outputRow // lines wrapped to cols
	top, bottom float32     // the part of the view on screen
	render      *outputRenderer
}

type outputRow struct {
	text string
	ink  color.Color
	cut  bool // the line goes on in the next row: no line break between them
}

const outputTextSize = 12.5

var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func newOutputView(text string) *outputView {
	text = ansiCodes.ReplaceAllString(strings.ReplaceAll(text, "\r", ""), "")
	view := &outputView{lines: strings.Split(text, "\n"), bottom: 2000,
		diff: strings.HasPrefix(text, "--- ") || strings.HasPrefix(text, "diff --git ")}
	view.wrap(52) // about the panel's width, until the first layout says
	view.ExtendBaseWidget(view)
	return view
}

func outputCell() fyne.Size {
	return textSize("M", outputTextSize, fyne.TextStyle{Monospace: true})
}

func outputRowHeight() float32 { return outputCell().Height + 3 }

// wrap cuts the lines into rows of at most cols characters.
func (view *outputView) wrap(cols int) {
	view.cols = cols
	view.rows = view.rows[:0]
	for _, line := range view.lines {
		var ink color.Color = colText
		if view.diff {
			switch {
			case strings.HasPrefix(line, "+"):
				ink = colAdded
			case strings.HasPrefix(line, "-"):
				ink = colDanger
			case strings.HasPrefix(line, "@@"):
				ink = colFaint
			}
		}
		runes := []rune(expandTabs(line))
		for len(runes) > cols {
			view.rows = append(view.rows, outputRow{string(runes[:cols]), ink, true})
			runes = runes[cols:]
		}
		view.rows = append(view.rows, outputRow{string(runes), ink, false})
	}
}

func expandTabs(line string) string {
	if !strings.ContainsRune(line, '\t') {
		return line
	}
	var builder strings.Builder
	column := 0
	for _, r := range line {
		if r != '\t' {
			builder.WriteRune(r)
			column++
			continue
		}
		for n := 4 - column%4; n > 0; n-- {
			builder.WriteByte(' ')
			column++
		}
	}
	return builder.String()
}

// selPieces are its rows, all of them, those off screen too: a selection
// layer over it selects and copies the text (selection.go), the lines
// whole however they wrap.
func (view *outputView) selPieces() []selPiece {
	cell, height := outputCell(), outputRowHeight()
	style := fyne.TextStyle{Monospace: true}
	pieces := make([]selPiece, len(view.rows))
	for i, row := range view.rows {
		runes := []rune(row.text)
		after := "\n"
		if row.cut {
			after = ""
		}
		pieces[i] = selPiece{runes: runes, at: fyne.NewPos(0, float32(i)*height),
			size: fyne.NewSize(float32(len(runes))*cell.Width, height), textSize: outputTextSize, style: style, after: after}
	}
	return pieces
}

// show sets which part of the view is on screen (in its own coordinates).
func (view *outputView) show(top, bottom float32) {
	view.top, view.bottom = top, bottom
	if view.render != nil {
		view.render.place()
	}
}

func (view *outputView) CreateRenderer() fyne.WidgetRenderer {
	view.render = &outputRenderer{view: view}
	return view.render
}

type outputRenderer struct {
	view  *outputView
	texts []*canvas.Text
	owner []int // the row each text shows, -1 when hidden
}

func (renderer *outputRenderer) MinSize() fyne.Size {
	return fyne.NewSize(outputCell().Width*12, float32(len(renderer.view.rows))*outputRowHeight())
}

func (renderer *outputRenderer) Layout(size fyne.Size) {
	if cols := max(12, int(size.Width/outputCell().Width)); cols != renderer.view.cols {
		renderer.view.wrap(cols)
		renderer.clear()
	}
	renderer.place()
}

// clear takes every row off its text: they are all written again.
func (renderer *outputRenderer) clear() {
	for slot := range renderer.owner {
		renderer.owner[slot] = -1
		renderer.texts[slot].Hide()
	}
}

// place gives the rows on screen (and a few around) a text each. A text
// keeps its row while that row stays in range, so scrolling only writes
// the rows that come in.
func (renderer *outputRenderer) place() {
	view, height := renderer.view, outputRowHeight()
	first := max(0, int(view.top/height)-6)
	last := min(len(view.rows)-1, int(view.bottom/height)+6)
	if need := last - first + 1; need > len(renderer.texts) {
		for len(renderer.texts) < need+12 {
			text := canvas.NewText("", colText)
			text.TextSize, text.TextStyle = outputTextSize, fyne.TextStyle{Monospace: true}
			text.Hide()
			renderer.texts = append(renderer.texts, text)
		}
		renderer.owner = make([]int, len(renderer.texts))
		renderer.clear()
	}
	for slot, row := range renderer.owner {
		if row >= 0 && (row < first || row > last) {
			renderer.owner[slot] = -1
			renderer.texts[slot].Hide()
		}
	}
	for row := first; row <= last; row++ {
		slot := row % len(renderer.texts)
		if renderer.owner[slot] == row {
			continue
		}
		renderer.owner[slot] = row
		text := renderer.texts[slot]
		text.Text, text.Color = view.rows[row].text, view.rows[row].ink
		text.Move(fyne.NewPos(0, float32(row)*height))
		text.Resize(fyne.NewSize(view.Size().Width, height))
		text.Show()
		text.Refresh()
	}
}

func (renderer *outputRenderer) Refresh() {
	renderer.clear()
	renderer.place()
}

func (renderer *outputRenderer) Objects() []fyne.CanvasObject {
	objects := make([]fyne.CanvasObject, len(renderer.texts))
	for i, text := range renderer.texts {
		objects[i] = text
	}
	return objects
}

func (renderer *outputRenderer) Destroy() {}
