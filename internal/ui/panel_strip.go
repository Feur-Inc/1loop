// SPDX-License-Identifier: MPL-2.0

package ui

// The side panel's tab strip, after what browsers and editors settled on.
// Tabs stay on one line that never scrolls. They keep their whole title while
// there is room, then share what there is, down to a width a title can still
// be read at: none is reduced to an icon, which would read as a button. Past
// that, the tabs used longest ago wait in a list, opened by "N more" after
// the last tab. The tab shown is always in the strip, and tabs keep their
// order.
//
// Tabs are grouped by family (tasks, review, tool calls, terminals, browser,
// Git and files), and by pane in a split window.

import (
	"fmt"
	"image/color"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	registry "1loop/internal/settings"
)

// tabFamily is the rank in the strip of a tab's family: tasks, review, tool
// calls, terminals, browser, then Git and files.
func tabFamily(tab panelTab) int {
	switch strings.TrimPrefix(tab.kind, "server:") {
	case "todo", "commands":
		return 0
	case "review":
		return 1
	case "tool":
		return 2
	case "terminal":
		return 3
	case "browser":
		return 4
	case "changes", "files", "github":
		return 5
	}
	return 6
}

// stripOrder is the order the strip shows tabs in: by family, then as
// they were opened.
func stripOrder(tabs []panelTab) []int {
	order := make([]int, len(tabs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return tabFamily(tabs[a]) - tabFamily(tabs[b])
	})
	return order
}

// nextTitle tells apart the tabs of a kind opened several times: the
// second terminal is "Terminal 2". The number follows the highest one
// open, so it never repeats while its tabs are.
func (panel *toolPanel) nextTitle(kind, title string) string {
	highest := 0
	for _, tab := range panel.tabs {
		if tab.kind != kind {
			continue
		}
		n := 1
		if rest, ok := strings.CutPrefix(tab.title, title+" "); ok {
			if _, err := fmt.Sscan(rest, &n); err != nil {
				n = 1
			}
		}
		highest = max(highest, n)
	}
	if highest == 0 {
		return title
	}
	return fmt.Sprintf("%s %d", title, highest+1)
}

// The strip's measures, in points.
const (
	stripHeight      = 30
	stripGap         = 2
	stripRuleWidth   = 9   // the rule before another pane's tabs
	tabPad           = 8   // before the icon, and after the title
	tabIconSize      = 14  // the glyph
	tabIconGap       = 6   // between the glyph and the title
	tabCloseWidth    = 24  // the ✕'s part of the tab, its whole height
	tabTitleMost     = 170 // a title's widest, tabs all fitting
	tabLeast         = 84  // a tab is not cut under this
	tabShownLeast    = 124 // nor the tab shown, which has its ✕, under this
	stripMoreSpacing = 4
)

// stripKey says which tab a view of the strip draws, across renderings.
type stripKey struct {
	chat    *conversation // whose panel it is in
	kind    string
	index   int
	content fyne.CanvasObject
	ref     string
}

// stripTab is one tab as the strip shows it, or the title of a pane before
// its tabs (heading).
type stripTab struct {
	key     stripKey
	icon    fyne.Resource
	label   string
	tip     string // the whole of it, for the pointer
	group   string // in a split window, its pane's chat: the list says it beside the tab
	pane    int    // 0: the pane the panel follows
	heading bool
	active  bool
	pinned  bool  // it stays in the strip as long as it can: the task list
	used    int64 // when it was last shown
	open    func()
	close   func()                  // nil: another pane's tab, closed from there
	menu    func(fyne.CanvasObject) // its right click
}

func keyOfTab(owner *conversation, tab panelTab) stripKey {
	key := stripKey{chat: owner, kind: tab.kind, index: tab.index, content: tab.content, ref: tab.ref}
	return key
}

// callPrelude is what a command starts with before the part that says what
// it does: where it runs, variables, options of the shell, a time limit.
var callPrelude = regexp.MustCompile(`^(?:` +
	`#[^\n]*\n` +
	`|cd\s+(?:"[^"\n]*"|'[^'\n]*'|[^\s;&|]+)\s*(?:&&|;|\n)` +
	`|set\s+[-+][^;&\n]*(?:&&|;|\n)` +
	`|(?:export\s+)?[A-Za-z_]\w*=(?:"[^"\n]*"|'[^'\n]*'|[^\s;&|"'$(` + "`" + `]*)(?:\s*(?:&&|;|\n)|\s)` +
	`|(?:sudo|time|nohup|env)\s+` +
	`|timeout\s+(?:-\S+\s+)*\d\S*\s+` +
	`)\s*`)

// commandTitle is a command as a tab names it. Agents start nearly all of
// them with the same "cd ~/project &&", which is all a tab had room for.
func commandTitle(command string) string {
	rest := strings.TrimSpace(command)
	for {
		cut := strings.TrimSpace(rest[len(callPrelude.FindString(rest)):])
		if cut == rest || cut == "" {
			break
		}
		rest = cut
	}
	first, _, more := strings.Cut(rest, "\n")
	first = strings.Join(strings.Fields(first), " ")
	if more {
		first += " …"
	}
	return first
}

// tabTip is what the pointer over a tab reads: its whole title, or the
// first lines of its command.
func tabTip(tab panelTab) string {
	text := tab.title
	if item, ok := tab.call(); ok {
		verb, target, _ := agent.DescribeTool(item, false)
		text = verb + " " + target
		if _, command, _ := agent.ToolArgs(item.Args); item.Tool == "shell" && command != "" {
			text = strings.TrimSpace(command)
		}
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 5 {
		lines = append(lines[:5], "…")
	}
	for i, line := range lines {
		if runes := []rune(line); len(runes) > 160 {
			lines[i] = string(runes[:160]) + "…"
		}
	}
	return strings.Join(lines, "\n")
}

// call is the tool call a tab shows, if it shows one.
func (tab panelTab) call() (agent.ChatItem, bool) {
	if tab.chat == nil || tab.index < 0 || tab.index >= len(tab.chat.Items) {
		return agent.ChatItem{}, false
	}
	return tab.chat.Items[tab.index], true
}

// tabLabel is what a tab says: a call's target, else its title.
func tabLabel(tab panelTab) string {
	item, ok := tab.call()
	if !ok {
		return tab.title
	}
	verb, target, _ := agent.DescribeTool(item, false)
	switch item.Tool {
	case "shell":
		_, command, _ := agent.ToolArgs(item.Args)
		target = commandTitle(command)
	case "read_file", "list_directory", "edit_file", "apply_patch": // a path: its file's name
		target = filepath.Base(target)
	}
	if target == "" {
		return verb
	}
	return target
}

// tabIcon is a tab's glyph: its tool's for a call.
func tabIcon(tab panelTab) fyne.Resource {
	if item, ok := tab.call(); ok {
		return itemGlyph(item)
	}
	return tab.icon
}

// stripTabs are the tabs the strip lists: the panel's own, by family, then
// in a split window those of the other panes' chats, each after its title.
func (panel *toolPanel) stripTabs() []stripTab {
	var out []stripTab
	add := func(tabs []panelTab, owner *conversation, pane int, group string) {
		for _, i := range stripOrder(tabs) {
			tab := tabs[i]
			shown := stripTab{key: keyOfTab(owner, tab), icon: tabIcon(tab), label: tabLabel(tab), tip: tabTip(tab), group: group, pane: pane, pinned: tabFamily(tab) == 0, used: tab.used}
			out = append(out, shown)
			last := &out[len(out)-1]
			key := last.key
			if pane == 0 {
				last.active = i == panel.active
				last.open = func() { panel.withTab(key, panel.choose) }
				last.close = func() { panel.withTab(key, panel.close) }
				last.menu = func(at fyne.CanvasObject) { panel.tabMenu(at, key) }
			}
		}
	}
	others := panel.otherPanes() // a split window's panel lists every pane's tabs (panes.go)
	elsewhere := 0
	for _, pane := range others {
		if pane != nil {
			elsewhere += len(panel.paneTabs(pane))
		}
	}
	own := ""
	if elsewhere > 0 && len(panel.tabs) > 0 {
		own = paneTitle(panel.ui)
		out = append(out, stripTab{heading: true, label: own})
	}
	add(panel.tabs, panel.owner, 0, own)
	listed := map[*conversation]bool{panel.owner: true}
	for i, pane := range others {
		if pane == nil || listed[pane.current] {
			continue
		}
		listed[pane.current] = true
		tabs := panel.paneTabs(pane)
		if len(tabs) == 0 {
			continue
		}
		out = append(out, stripTab{heading: true, pane: i + 1, label: paneTitle(pane)})
		from := len(out)
		add(tabs, pane.current, i+1, paneTitle(pane))
		for n, at := range stripOrder(tabs) {
			tab := tabs[at]
			out[from+n].open = func() { panel.choosePaneTab(pane, tab) }
		}
	}
	return out
}

// withTab does something with one of the panel's tabs, by its place now:
// other tabs may have closed since the strip or a menu was drawn.
func (panel *toolPanel) withTab(key stripKey, do func(int)) {
	for i, tab := range panel.tabs {
		if keyOfTab(panel.owner, tab) == key {
			do(i)
			return
		}
	}
}

// stripItem is what fitStrip needs to know of a tab.
type stripItem struct {
	natural        float32 // with its whole title
	pane           int
	heading        bool
	active, pinned bool
	used           int64
}

// fitStrip shares room between tabs and gives each its width, 0 for those
// that wait in the list; the list's button then takes more of the room.
func fitStrip(items []stripItem, room, more float32) (widths []float32, hidden int) {
	widths = make([]float32, len(items))
	total, tabs := float32(0), 0
	for i, item := range items {
		widths[i] = item.natural
		total += item.natural + stripGap
		if !item.heading {
			tabs++
		}
	}
	if total-stripGap <= room {
		return widths, 0
	}

	least := func(i int) float32 {
		if items[i].active {
			return min(items[i].natural, tabShownLeast)
		}
		return min(items[i].natural, tabLeast)
	}
	// Who stays: the tab shown, then this pane's before the others', the
	// task list, and the last used.
	order := make([]int, 0, tabs)
	for i, item := range items {
		if !item.heading {
			order = append(order, i)
		}
	}
	rank := func(yes bool) int {
		if yes {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(order, func(a, b int) int {
		x, y := items[a], items[b]
		for _, by := range []int{rank(x.active) - rank(y.active), rank(x.pane == 0) - rank(y.pane == 0), rank(x.pinned) - rank(y.pinned)} {
			if by != 0 {
				return by
			}
		}
		if x.used != y.used {
			if x.used > y.used {
				return -1
			}
			return 1
		}
		return b - a
	})
	pick := func(room float32) (kept map[int]bool, rules float32) {
		kept = map[int]bool{}
		panes := map[int]bool{}
		used := float32(-stripGap)
		for _, i := range order {
			need := least(i) + stripGap
			rule := items[i].pane != 0 && !panes[items[i].pane]
			if rule {
				need += stripRuleWidth + stripGap
			}
			if len(kept) > 0 && used+need > room {
				continue
			}
			used += need
			kept[i] = true
			if rule {
				panes[items[i].pane] = true
				rules += stripRuleWidth + stripGap
			}
		}
		return kept, rules
	}
	kept, rules := pick(room)
	if len(kept) < tabs {
		room = max(0, room-more-stripMoreSpacing)
		kept, rules = pick(room)
	}
	room -= rules + stripGap*float32(len(kept)-1)

	// The widest share at which they all fit: a tab takes no more than its
	// title needs, and what it leaves goes to the others.
	at := func(i int, share float32) float32 {
		return min(items[i].natural, max(share, least(i)))
	}
	low, high := float32(0), room
	for range 24 {
		share, sum := (low+high)/2, float32(0)
		for i := range kept {
			sum += at(i, share)
		}
		if sum <= room {
			low = share
		} else {
			high = share
		}
	}
	panes := map[int]bool{}
	for i := range items {
		widths[i] = 0
		if kept[i] {
			widths[i] = min(room, float32(int(at(i, low))))
			panes[items[i].pane] = true
		}
	}
	for i, item := range items { // crowded, a pane's title is a rule
		if item.heading && item.pane != 0 && panes[item.pane] {
			widths[i] = stripRuleWidth
		}
	}
	return widths, tabs - len(kept)
}

// tabStrip draws the panel's tabs and lays them out in its width.
type tabStrip struct {
	widget.BaseWidget
	panel    *toolPanel
	tabs     []stripTab
	views    map[stripKey]*panelTabFrame
	headings []*stripHeading
	pill     *canvas.Rectangle // behind the tab shown: it glides from tab to tab
	more     *tapRow           // opens the list of all tabs, when some do not fit
	objects  []fyne.CanvasObject
	hidden   int
	width    float32 // it was laid out in
	anim     *fyne.Animation

	wheel   float32
	wheelAt time.Time
}

// stripHeading is a pane's title before its tabs, or the rule that stands
// for it.
type stripHeading struct {
	rule *canvas.Rectangle
	text *canvas.Text
}

func newTabStrip(panel *toolPanel) *tabStrip {
	strip := &tabStrip{panel: panel, views: map[stripKey]*panelTabFrame{}, pill: canvas.NewRectangle(colRaised)}
	strip.pill.CornerRadius = rounded(8)
	strip.pill.StrokeColor, strip.pill.StrokeWidth = colBorder, 1
	strip.pill.Hide()
	strip.more = newRow("", iconChevron, styleChip, strip.list)
	strip.more.iconAfter = true
	strip.more.onHover = func(in bool) {
		if tips := panel.ui.tips; tips != nil && in {
			tips.show(strip.more, "List all tabs")
		} else if tips != nil {
			tips.hide()
		}
	}
	strip.more.Hide()
	strip.ExtendBaseWidget(strip)
	return strip
}

// set shows tabs in place of those there: a tab that stays keeps its view
// and glides to its new place.
func (strip *tabStrip) set(tabs []stripTab) {
	views := make(map[stripKey]*panelTabFrame, len(tabs))
	kept := false
	strip.headings = strip.headings[:0]
	objects := []fyne.CanvasObject{strip.pill}
	for i := range tabs {
		tab := tabs[i]
		if tab.heading {
			heading := &stripHeading{rule: canvas.NewRectangle(colBorder), text: textLine(fitText(tab.label, 12, fyne.TextStyle{}, 110), 12, colFaint)}
			if tab.pane == 0 {
				heading.text.Color = colMuted
			}
			strip.headings = append(strip.headings, heading)
			objects = append(objects, heading.rule, heading.text)
			continue
		}
		view, old := strip.views[tab.key]
		if !old {
			view = newPanelTabFrame(strip.panel)
		}
		kept = kept || old
		view.show(tab)
		views[tab.key] = view
		objects = append(objects, view)
	}
	for key, view := range strip.views {
		if views[key] == nil {
			view.leave()
		}
	}
	strip.tabs, strip.views, strip.objects = tabs, views, append(objects, strip.more)
	strip.arrange(kept)
	strip.Refresh()
}

// moreWidth is the room the list's button takes, whatever its count.
func (strip *tabStrip) moreWidth() float32 {
	count := strip.more.text
	strip.more.text = "00 more"
	width := strip.more.MinSize().Width
	strip.more.text = count
	return width
}

// arrange gives every tab its place in the strip's width; with glide, from
// where it is now.
func (strip *tabStrip) arrange(glide bool) {
	size := strip.Size()
	stopMotion(&strip.anim)
	if size.Width <= 0 {
		return
	}
	items := make([]stripItem, len(strip.tabs))
	for i, tab := range strip.tabs {
		items[i] = stripItem{pane: tab.pane, heading: tab.heading, active: tab.active, pinned: tab.pinned, used: tab.used}
	}
	heading := 0
	for i, tab := range strip.tabs {
		if tab.heading {
			items[i].natural = strip.headings[heading].text.MinSize().Width + 12
			heading++
		} else {
			items[i].natural = strip.views[tab.key].natural()
		}
	}
	more := strip.moreWidth()
	widths, hidden := fitStrip(items, size.Width, more)
	strip.hidden = hidden
	strip.width = size.Width

	x := float32(0)
	heading = 0
	var before *panelTabFrame // the tab drawn just before, in the same pane
	strip.pill.Hidden = true
	var moves []func(float32)
	for i, tab := range strip.tabs {
		width := widths[i]
		if tab.heading {
			before = nil
			strip.headings[heading].place(x, width, size.Height, items[i].natural)
			heading++
			if width > 0 {
				x += width + stripGap
			}
			continue
		}
		view := strip.views[tab.key]
		if width <= 0 {
			view.Hide()
			view.placed = false
			continue
		}
		from := rect{fyne.NewPos(x, 0), fyne.NewPos(0, stripHeight)} // a new tab opens from nothing
		if view.placed {
			from = rect{view.Position(), fyne.NewPos(view.Size().Width, stripHeight)}
		}
		to := x
		top := (size.Height - stripHeight) / 2
		move := func(p float32) {
			view.Resize(fyne.NewSize(from.size.X+(width-from.size.X)*p, stripHeight))
			view.Move(fyne.NewPos(from.pos.X+(to-from.pos.X)*p, top))
		}
		if tab.active {
			strip.pill.Hidden = false
			pill := rect{strip.pill.Position(), fyne.NewPos(strip.pill.Size().Width, 0)}
			if pill.size.X <= 0 {
				pill = rect{fyne.NewPos(to, 0), fyne.NewPos(width, 0)}
			}
			tabMove := move
			move = func(p float32) {
				tabMove(p)
				strip.pill.Resize(fyne.NewSize(pill.size.X+(width-pill.size.X)*p, stripHeight))
				strip.pill.Move(fyne.NewPos(pill.pos.X+(to-pill.pos.X)*p, top))
			}
		}
		view.placed = true
		if ruled := before != nil && !before.tab.active && !tab.active; ruled != view.ruled {
			view.ruled = ruled
			view.Refresh()
		}
		before = view
		view.Show()
		moves = append(moves, move)
		x += width + stripGap
	}
	if strip.pill.Hidden {
		strip.pill.Resize(fyne.Size{})
	}
	if hidden > 0 {
		strip.more.text = fmt.Sprintf("%d more", hidden)
		strip.more.Resize(fyne.NewSize(more, stripHeight))
		strip.more.Move(fyne.NewPos(min(x-stripGap+stripMoreSpacing, size.Width-more), (size.Height-stripHeight)/2)) // after the last tab
		strip.more.Show()
		strip.more.Refresh()
	} else {
		strip.more.Hide()
	}
	tick := func(p float32) {
		for _, move := range moves {
			move(p)
		}
		canvas.Refresh(strip.pill)
	}
	if !glide {
		tick(1)
		return
	}
	tick(0)
	strip.anim = motion(180*time.Millisecond, easeOutCubic, tick)
}

func (heading *stripHeading) place(x, width, height, natural float32) {
	heading.text.Hidden = width < natural || width <= 0
	heading.rule.Hidden = width <= 0 || !heading.text.Hidden
	size := heading.text.MinSize()
	heading.text.Resize(size)
	heading.text.Move(fyne.NewPos(x+6, (height-size.Height)/2))
	heading.rule.Resize(fyne.NewSize(1, 16))
	heading.rule.Move(fyne.NewPos(x+(stripRuleWidth-1)/2, (height-16)/2))
}

// list shows every tab, the hidden ones included: a click opens one, its ✕
// closes it and leaves the list open. The menu is opaque: it opens over the
// terminal's text, which the glass blurred into a smudge.
func (strip *tabStrip) list() {
	var actions []menuAction
	for _, tab := range strip.tabs {
		if tab.heading {
			continue
		}
		open := tab.open
		actions = append(actions, menuAction{label: fitText(tab.label, 14, fyne.TextStyle{}, 260), trailing: fitText(tab.group, 13, fyne.TextStyle{}, 110), icon: tab.icon,
			checked: tab.active, run: func() { open(); strip.panel.unfold() }, remove: tab.close})
	}
	showMenuOf(strip.panel.ui.window, strip.more, actions, true)
}

// Scrolled goes from tab to tab: the wheel over the strip shows the next
// one or the one before, a notch at a time.
func (strip *tabStrip) Scrolled(e *fyne.ScrollEvent) {
	moved := e.Scrolled.DY
	if moved == 0 {
		moved = e.Scrolled.DX
	}
	now := time.Now()
	if now.Sub(strip.wheelAt) > 300*time.Millisecond || moved*strip.wheel < 0 {
		strip.wheel = 0 // another gesture
	}
	strip.wheelAt = now
	strip.wheel += moved
	const notch = 10 // a wheel's smallest on any system; a touchpad gets there in a few steps
	if strip.wheel >= notch {
		strip.panel.stepTab(-1, false)
	} else if strip.wheel <= -notch {
		strip.panel.stepTab(1, false)
	} else {
		return
	}
	strip.wheel = 0
}

func (strip *tabStrip) CreateRenderer() fyne.WidgetRenderer { return &tabStripRenderer{strip} }

type tabStripRenderer struct{ strip *tabStrip }

func (renderer *tabStripRenderer) MinSize() fyne.Size           { return fyne.NewSize(tabLeast, stripHeight) }
func (renderer *tabStripRenderer) Objects() []fyne.CanvasObject { return renderer.strip.objects }
func (renderer *tabStripRenderer) Destroy()                     {}
func (renderer *tabStripRenderer) Refresh()                     { canvas.Refresh(renderer.strip) }
func (renderer *tabStripRenderer) Layout(size fyne.Size) {
	if size.Width != renderer.strip.width {
		renderer.strip.arrange(false)
	}
}

// stepTab shows the tab step places further in the strip, round its ends.
// With focus, what the tab holds takes the keyboard (a terminal).
func (panel *toolPanel) stepTab(step int, focus bool) {
	if panel.target <= 0 || len(panel.tabs) < 2 {
		return
	}
	order := stripOrder(panel.tabs)
	at := slices.Index(order, panel.active)
	next := order[(at+step+len(order))%len(order)]
	if focus {
		panel.choose(next)
		return
	}
	panel.display(next)
}

// stepKey goes to the next or previous tab when their shortcut is pressed in
// a terminal, which keeps the other keys for its programs (Ctrl+W deletes a
// word in a shell).
func (panel *toolPanel) stepKey(s fyne.Shortcut) bool {
	chord := chordOf(s)
	for key, step := range map[string]int{registry.ShortcutPreviousTab: -1, registry.ShortcutNextTab: 1} {
		if chord != "" && chord == panel.ui.shortcutFor(key) {
			panel.stepTab(step, true)
			return true
		}
	}
	return false
}

// tabKey is stepKey, and closes the tab too: for a browser's page.
func (panel *toolPanel) tabKey(s fyne.Shortcut) {
	if !panel.stepKey(s) && chordOf(s) == panel.ui.shortcutFor(registry.ShortcutCloseTab) {
		panel.closeShown()
	}
}

// closeShown closes the tab shown.
func (panel *toolPanel) closeShown() {
	if panel.target > 0 && panel.active >= 0 && panel.active < len(panel.tabs) {
		panel.close(panel.active)
	}
}

// tabMenu is a tab's right click.
func (panel *toolPanel) tabMenu(at fyne.CanvasObject, key stripKey) {
	ui := panel.ui
	actions := []menuAction{{label: "Close", icon: iconClose, run: func() { panel.withTab(key, panel.close) }}}
	calls := 0
	for _, tab := range panel.tabs {
		if tab.kind == "tool" {
			calls++
		}
	}
	if calls > 1 {
		actions = append(actions, menuAction{label: fmt.Sprintf("Close the %d tool calls", calls), icon: iconClose, run: panel.closeCalls})
	}
	showMenu(ui.window, at, actions)
}

// closeCalls closes every tool call's tab: they come back with a click in
// the conversation, unlike a terminal.
func (panel *toolPanel) closeCalls() {
	var kept []panelTab
	active := -1
	for i, tab := range panel.tabs {
		if tab.kind == "tool" {
			continue
		}
		if i <= panel.active {
			active = len(kept)
		}
		kept = append(kept, tab)
	}
	panel.tabs, panel.active = kept, active
	if len(kept) > 0 && active < 0 {
		panel.active = 0
	}
	panel.render()
	if len(kept) == 0 {
		panel.fold()
	}
	panel.ui.save()
}

// panelTabFrame draws one tab: the pointer over any part of it lights it
// up, a click opens it, its ✕ or a middle click closes it. The ✕ shows on
// the tab shown and on the one under the pointer, over the title's end.
type panelTabFrame struct {
	widget.BaseWidget
	panel     *toolPanel
	tab       stripTab
	placed    bool // it has a place in the strip
	hovered   bool
	onClose   bool              // the pointer is on the ✕
	rule      *canvas.Rectangle // between it and the tab before, both at rest
	ruled     bool              // there is such a tab
	back      *canvas.Rectangle
	closeBack *canvas.Rectangle
	icon      *canvas.Image
	cross     *canvas.Image
	label     *canvas.Text
}

func newPanelTabFrame(panel *toolPanel) *panelTabFrame {
	tab := &panelTabFrame{panel: panel, back: canvas.NewRectangle(color.Transparent), closeBack: canvas.NewRectangle(color.Transparent), rule: canvas.NewRectangle(colBorder),
		icon: canvas.NewImageFromResource(nil), cross: canvas.NewImageFromResource(nil), label: textLine("", 13, colMuted)}
	tab.back.CornerRadius, tab.closeBack.CornerRadius = rounded(8), rounded(5)
	tab.icon.FillMode, tab.cross.FillMode = canvas.ImageFillContain, canvas.ImageFillContain
	tab.ExtendBaseWidget(tab)
	return tab
}

func (tab *panelTabFrame) show(shown stripTab) {
	changed := tab.tab.label != shown.label || tab.tab.active != shown.active || tab.tab.icon != shown.icon
	tab.tab = shown
	if changed {
		tab.Refresh()
	}
}

// leave is the end of a tab that closed under the pointer.
func (tab *panelTabFrame) leave() {
	if tab.hovered {
		tab.hideTip()
	}
}

func (tab *panelTabFrame) hideTip() {
	if tips := tab.panel.ui.tips; tips != nil {
		tips.hide()
	}
}

// natural is the width the whole title takes, up to tabTitleMost.
func (tab *panelTabFrame) natural() float32 {
	width := 2*tabPad + tabIconSize + tabIconGap + min(tabTitleMost, textSize(tab.tab.label, 13, fyne.TextStyle{}).Width+1)
	if tab.tab.active {
		width += tabCloseWidth - tabPad + 2
	}
	return width
}

// closable says the ✕ shows.
func (tab *panelTabFrame) closable() bool {
	return tab.tab.close != nil && (tab.hovered || tab.tab.active)
}

func (tab *panelTabFrame) overClose(at fyne.Position) bool {
	return tab.closable() && at.X >= tab.Size().Width-tabCloseWidth
}

func (tab *panelTabFrame) Tapped(e *fyne.PointEvent) {
	tab.hideTip()
	if e != nil && tab.overClose(e.Position) {
		tab.tab.close()
		return
	}
	if tab.tab.open != nil {
		tab.tab.open()
	}
}

func (tab *panelTabFrame) TappedSecondary(*fyne.PointEvent) {
	tab.hideTip()
	if tab.tab.menu != nil {
		tab.tab.menu(tab)
	}
}

func (tab *panelTabFrame) MouseDown(e *desktop.MouseEvent) {
	if e.Button == desktop.MouseButtonTertiary && tab.tab.close != nil {
		tab.hideTip()
		tab.tab.close()
	}
}
func (tab *panelTabFrame) MouseUp(*desktop.MouseEvent) {}

func (tab *panelTabFrame) Cursor() desktop.Cursor { return desktop.PointerCursor }

func (tab *panelTabFrame) MouseIn(e *desktop.MouseEvent) {
	tab.hovered = true
	tab.onClose = tab.overClose(e.Position)
	tab.Refresh()
	if tips := tab.panel.ui.tips; tips != nil && tab.tab.tip != "" && tab.label.Text != tab.tab.tip {
		tips.show(tab, tab.tab.tip)
	}
}

func (tab *panelTabFrame) MouseMoved(e *desktop.MouseEvent) {
	if over := tab.overClose(e.Position); over != tab.onClose {
		tab.onClose = over
		tab.Refresh()
	}
}

func (tab *panelTabFrame) MouseOut() {
	tab.hovered, tab.onClose = false, false
	tab.hideTip()
	tab.Refresh()
}

func (tab *panelTabFrame) CreateRenderer() fyne.WidgetRenderer {
	renderer := &panelTabRenderer{tab: tab, objects: []fyne.CanvasObject{tab.rule, tab.back, tab.icon, tab.label, tab.closeBack, tab.cross}}
	renderer.paint()
	return renderer
}

type panelTabRenderer struct {
	tab     *panelTabFrame
	objects []fyne.CanvasObject
}

func (renderer *panelTabRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, stripHeight) }
func (renderer *panelTabRenderer) Objects() []fyne.CanvasObject { return renderer.objects }
func (renderer *panelTabRenderer) Destroy()                     {}

func (renderer *panelTabRenderer) Refresh() {
	renderer.paint()
	renderer.Layout(renderer.tab.Size())
	for _, object := range renderer.objects {
		object.Refresh()
	}
}

func (renderer *panelTabRenderer) paint() {
	tab := renderer.tab
	tab.back.FillColor = color.Transparent // the tab shown has the strip's pill behind it
	ink, title := colMuted, colTextSoft
	if tab.hovered && !tab.tab.active {
		tab.back.FillColor = colHover
	}
	if tab.hovered || tab.tab.active {
		ink, title = colText, colText
	}
	if tab.tab.active {
		ink = colAmber
	}
	tab.label.Color = title
	if tab.tab.icon != nil {
		tab.icon.Resource = tinted(tab.tab.icon, ink)
	}
	tab.closeBack.FillColor = color.Transparent
	cross := colMuted
	if tab.onClose {
		tab.closeBack.FillColor = colHover
		cross = colText
	}
	tab.cross.Resource = tinted(iconClose, cross)
}

func (renderer *panelTabRenderer) Layout(size fyne.Size) {
	tab := renderer.tab
	tab.back.Resize(size)
	middle := func(object fyne.CanvasObject, x, width, height float32) {
		object.Resize(fyne.NewSize(width, height))
		object.Move(fyne.NewPos(x, (size.Height-height)/2))
	}
	tab.rule.Hidden = !tab.ruled || tab.hovered
	middle(tab.rule, -1.5, 1, 14)
	tab.icon.Hidden = tab.tab.icon == nil || size.Width < tabIconSize
	middle(tab.icon, min(tabPad, max(0, (size.Width-tabIconSize)/2)), tabIconSize, tabIconSize)
	x, end := float32(tabPad+tabIconSize+tabIconGap), size.Width-tabPad+1
	if tab.tab.icon == nil {
		x = tabPad
	}
	closable := tab.closable()
	tab.cross.Hidden, tab.closeBack.Hidden = !closable, !closable
	if closable {
		end = size.Width - tabCloseWidth
		middle(tab.closeBack, size.Width-tabCloseWidth, 20, 20)
		middle(tab.cross, size.Width-tabCloseWidth+4, 12, 12)
	}
	tab.label.Hidden = end-x < 8 // opening
	if !tab.label.Hidden {
		text := fitText(tab.tab.label, 13, fyne.TextStyle{}, end-x)
		if closable && !tab.tab.active && text != tab.tab.label {
			// The ✕ comes over the title's end: the letters before it stay
			// as they were, none gives its place to an ellipsis.
			text = strings.TrimRight(cutText(tab.tab.label, 13, end-x), " ")
		}
		if text != tab.label.Text {
			tab.label.Text = text
			tab.label.Refresh()
		}
		middle(tab.label, x, end-x, tab.label.MinSize().Height)
	}
}

// cutText is as much of text as width holds.
func cutText(text string, size, width float32) string {
	runes := []rune(text)
	for i := range runes {
		if textSize(string(runes[:i+1]), size, fyne.TextStyle{}).Width > width {
			return string(runes[:i])
		}
	}
	return text
}
