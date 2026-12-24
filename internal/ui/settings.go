// SPDX-License-Identifier: MPL-2.0

package ui

// Settings are a page, not a window: opening them replaces the sidebar with
// their sections and the conversation with the section chosen, the whole
// window being theirs. Each section is a column of cards whose rows carry a
// title, an explanation and a control. Going deeper (a connection, then one
// of its models) opens another page in the same place, with a way back,
// instead of a window over a window.
//
// Most settings apply as they are changed. A connection is edited as a
// draft, checked and saved with the buttons pinned under its page.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/computeruse"
	"1loop/internal/core"
	"1loop/internal/gitforge"
	"1loop/internal/githubconnector"
	"1loop/internal/gitrepo"
	"1loop/internal/platform"
	registry "1loop/internal/settings"
)

func note(text string) *widget.Label {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	label.Importance = widget.LowImportance
	return label
}

func cloneConnection(conn agent.Connection) agent.Connection {
	b, _ := json.Marshal(conn)
	var copy agent.Connection
	_ = json.Unmarshal(b, &copy)
	return copy
}

func jsonEntry(value map[string]any) *widget.Entry {
	entry := widget.NewMultiLineEntry()
	entry.TextStyle = fyne.TextStyle{Monospace: true}
	entry.SetMinRowsVisible(5)
	entry.SetText(agent.JSONText(value))
	return entry
}

// ---------------------------------------------------------------------------
// The page and its navigation.

// The sections are the shared list's (internal/settings), with an icon each.
var sectionIcons = map[string]fyne.Resource{
	registry.Appearance: iconSliders,
	registry.Window:     iconBell,
	registry.Keyboard:   iconKeyboard,
	registry.Updates:    iconArrowTurn,
	registry.Models:     iconPlug,
	registry.Agent:      iconShield,
	registry.Projects:   iconFolder,
	registry.Chats:      iconChat,
	registry.Tools:      iconPuzzle,
	registry.Remote:     iconGlobe,
}

var (
	iconBell     = lineIcon("bell", `<path d="M8 2.2a3.8 3.8 0 0 0-3.8 3.8v2.6L3 11h10l-1.2-2.4V6A3.8 3.8 0 0 0 8 2.2z"/><path d="M6.6 13.2a1.6 1.6 0 0 0 2.8 0"/>`)
	iconKeyboard = lineIcon("keyboard", `<rect x="1.8" y="4" width="12.4" height="8" rx="1.4"/><path d="M4.4 6.7h.01M6.8 6.7h.01M9.2 6.7h.01M11.6 6.7h.01M5.5 9.5h5"/>`)
)

// The sections' pages, by the title that names them.
var (
	pageAppearance = registry.SectionTitle(registry.Appearance)
	pageWindow     = registry.SectionTitle(registry.Window)
	pageUpdates    = registry.SectionTitle(registry.Updates)
	pageModels     = registry.SectionTitle(registry.Models)
	pageAgent      = registry.SectionTitle(registry.Agent)
	pageProjects   = registry.SectionTitle(registry.Projects)
	pageChats      = registry.SectionTitle(registry.Chats)
	pageTools      = registry.SectionTitle(registry.Tools)
	pageRemote     = registry.SectionTitle(registry.Remote)
)

// subPages are pages of their own, opened from a row of their section.
var subPages = map[string]string{
	"Extensions":  registry.Tools,
	"GitHub":      registry.Tools,
	"Git servers": registry.Tools,
}

// pageAliases are pages of earlier versions, still named by links and
// messages: they open where their settings went.
var pageAliases = map[string]string{
	"SSH machines":       pageRemote, // #443: everything remote is on one page
	"Remote server":      pageRemote,
	"Phone":              pageRemote,
	"Phone remote":       pageRemote,
	"Remote":             pageRemote,
	"Connections":        pageModels,
	"Instructions":       pageAgent,
	"Agent & approvals":  pageAgent,
	"Tools & extensions": pageTools,
	"Connectors":         "GitHub",
	"General":            pageAppearance,
	"Updates":            pageUpdates,
	"Advanced":           pageUpdates,
}

// pageSection is the title of the section a page belongs to.
func pageSection(page string) string {
	if section, ok := subPages[page]; ok {
		return registry.SectionTitle(section)
	}
	return page
}

// settingsFrame is one page of the settings: a section, or what was opened
// from it.
type settingsFrame struct {
	content     fyne.CanvasObject
	actions     []fyne.CanvasObject // pinned under the page: Cancel, Save
	leave       func()              // called when the page is left without saving
	beforeLeave func(func())        // asks what to do with an unsaved draft
}

type settingsView struct {
	ui      *desktopUI
	open    bool
	toLoopy bool    // closing goes back to Loopy's space
	leave   *tapRow // what closes it
	section string  // the section selected in the sidebar
	page    string  // the page shown: the section, or one of its sub-pages
	rows    map[string]*tapRow
	side    fyne.CanvasObject // what the sidebar shows
	view    *fyne.Container   // what the main area shows
	column  *fyne.Container
	scroll  *kineticScroll
	bar     *fyne.Container
	barRow  *fyne.Container
	frames  []settingsFrame // the page, then what was opened from it
	panelOn bool            // the tool panel's button was showing

	search    *widget.Entry
	searching bool                      // the results are on screen
	anchors   map[string]*settingAnchor // the rows of the page shown, by setting

	// Servers (settings_servers.go).
	serverNav  *fyne.Container            // the Servers group of the sidebar
	sideScroll *settingsScroll            // the sidebar's sections and servers, scrolled
	server     string                     // the server whose page is shown, "" for this computer's
	folded     bool                       // that server's row folded its pages
	serverRow  *tapRow                    // and its row
	servers    map[string]*settingsServer // the settings' own connections, by address
	waiting    bool                       // the server's page shows only that it connects or does not answer

	oneloopPage string // the 1loop section shown last, for the logo's menu (settings_spaces.go)
}

func (ui *desktopUI) buildSettings() {
	view := &settingsView{ui: ui, rows: map[string]*tapRow{}, section: firstPage(), page: firstPage(), anchors: map[string]*settingAnchor{}, servers: map[string]*settingsServer{}}
	back := newRow("Back to 1loop", iconChevronLeft, styleNav, view.close)
	view.leave = back
	nav := container.New(layout.NewCustomPaddedVBoxLayout(1))
	// 1loop's sections under their headings, then Loopy's pages.
	head := ""
	for _, section := range registry.Sections() {
		name := section.Title
		if section.Head == registry.HeadLoopy || !settingsSectionShown(name) {
			continue
		}
		if section.Head != head {
			head = section.Head
			nav.Add(settingsHead(head))
		}
		row := newRow(name, sectionIcons[section.ID], styleNav, func() { view.show(name) })
		view.rows[name] = row
		nav.Add(row)
	}
	// The browser has no Loopy pages.
	if !browserClient {
		nav.Add(settingsHead(registry.HeadLoopy))
		for _, p := range loopyPages {
			page := p.page
			row := newRow(p.label, p.icon, styleNav, func() {
				ui.loopyLink = "" // AutoLinks opens on their list, not on the one open last
				view.show(page)
			})
			view.rows[page] = row
			nav.Add(row)
		}
	}
	view.search = widget.NewEntry()
	view.search.SetPlaceHolder("Search settings")
	view.search.OnChanged = view.find
	view.search.OnSubmitted = func(query string) {
		if matches := view.findSettings(query); len(matches) > 0 {
			view.openMatch(matches[0])
		}
	}
	view.serverNav = container.New(layout.NewCustomPaddedVBoxLayout(1))
	// The sections and servers scroll, under what stays at the top: with a
	// server's pages listed, they run below a small window's bottom.
	view.sideScroll = newSettingsScroll(container.NewVBox(nav, view.serverNav))
	view.side = newSideColumn(container.NewBorder(container.NewVBox(back, padded(14, 6, 12, 0, textLine("Settings", 13, colFaint)), padded(0, 8, 6, 6, view.search)),
		nil, nil, nil, view.sideScroll), view.sideScroll)
	view.side.Hide()

	view.column = container.NewStack()
	view.scroll = newKineticVScroll(container.New(columnLayout{width: 760, inset: 28}, view.column))
	rule := canvas.NewRectangle(colBorderSoft)
	rule.SetMinSize(fyne.NewSize(0, 1))
	view.barRow = container.New(layout.NewCustomPaddedHBoxLayout(8))
	view.bar = container.NewVBox(rule, container.New(columnLayout{width: 760, inset: 12}, container.NewHBox(layout.NewSpacer(), view.barRow)))
	view.bar.Hide()
	view.view = container.NewBorder(nil, view.bar, nil, nil, container.NewThemeOverride(view.scroll, flatScrollTheme{loopTheme{theme.DefaultTheme()}}))
	view.view.Hide()
	ui.prefs = view
}

// settings opens the page (the sidebar's Settings row).
func (ui *desktopUI) settings() { ui.prefs.openOn("") }

// openOn opens the settings on a page: a section's title or a sub-page's.
func (view *settingsView) openOn(page string) {
	ui := view.ui
	if page == "" {
		page = view.page
	}
	if !view.open {
		platform.Devf("ui", "settings opened")
		view.open = true
		ui.clearSelection()
		view.panelOn = ui.panelToggle.Visible()
		ui.panelToggle.Hide()
		ui.sideApp.Hide()
		view.side.Show()
		view.sideScroll.fit()
		ui.paneArea().Hide()
		view.view.Show()
		ui.header.SetText(view.headerText())
	}
	view.show(page)
}

// close goes back to the conversation.
func (view *settingsView) close() {
	if !view.open {
		return
	}
	view.confirmLeave(0, view.closeNow)
}

func (view *settingsView) closeNow() {
	ui := view.ui
	for len(view.frames) > 0 {
		view.drop()
	}
	view.open = false
	view.release("")
	view.clearSearch()
	view.side.Hide()
	ui.sideApp.Show()
	view.view.Hide()
	ui.paneArea().Show()
	if view.panelOn {
		ui.panelToggle.Show()
	}
	ui.showBrand(false) // 1loop's sidebar's own logo again
	ui.windowOf().panel.redraw()
	ui = ui.focused() // the pane with the focus, in a split window (panes.go)
	ui.updateHeader()
	ui.relayoutColumn()
	ui.curtain.reveal()
	ui.window.Canvas().Focus(ui.prompt)
	if view.toLoopy { // opened from there
		view.toLoopy = false
		view.leave.SetText("Back to 1loop")
		ui.openLoopy()
	}
}

// show opens a page, leaving whatever was open.
func (view *settingsView) show(page string) {
	view.confirmLeave(0, func() { view.showNow(page) })
}

// base is how many frames the page shown has of its own: a sub-page is
// opened over its section. A server's page is its own section.
func (view *settingsView) base() int {
	if _, ok := subPages[view.page]; ok {
		return 2
	}
	return 1
}

// at tells whether a page is on screen, with nothing opened over it.
func (view *settingsView) at(page string) bool {
	return view.open && view.page == page && len(view.frames) == view.base()
}

// on tells whether a page is the one shown, or under what is.
func (view *settingsView) on(page string) bool { return view.open && view.page == page }

func (view *settingsView) showNow(page string) {
	for len(view.frames) > 0 {
		view.drop()
	}
	view.clearSearch()
	if alias, ok := pageAliases[page]; ok {
		page = alias
	}
	section := pageSection(page)
	view.server = ""
	if address, name, ok := serverPageOf(page); ok {
		if _, known := serverPageNamed(name); known {
			view.server, section = address, page
		}
	}
	view.release(view.server)
	view.page, view.folded = page, false // the group's pages are listed under its server
	view.renderServers()
	// Usage has no row here: the sidebar has one, just above Settings.
	if _, ok := view.rows[section]; !ok && section != UsagePage {
		section, page, view.server = firstPage(), firstPage(), ""
		view.renderServers()
	}
	view.section, view.page = section, page
	view.waiting = false
	for name, row := range view.rows {
		row.SetSelected(name == section)
	}
	view.anchors = map[string]*settingAnchor{}
	view.frames = []settingsFrame{{content: view.build(section)}}
	if page != section {
		view.frames = append(view.frames, settingsFrame{content: view.build(page)})
	}
	if !loopyPage(page) && page != UsagePage && view.server == "" {
		view.oneloopPage = page
	}
	view.present()
	view.keepInView()
	view.syncSpace()
}

// build makes a page from what is stored now.
func (view *settingsView) build(page string) fyne.CanvasObject {
	ui := view.ui
	if address, name, ok := serverPageOf(page); ok {
		return view.buildServer(address, name)
	}
	if content := ui.browserSettings(page); content != nil {
		return content
	}
	switch page {
	case pageWindow:
		return ui.windowSettings()
	case pageUpdates:
		return ui.updateSettings()
	case pageModels:
		return ui.modelSettings()
	case pageAgent:
		return ui.agentSettings()
	case pageProjects:
		return ui.projectSettings()
	case pageChats:
		return ui.chatSettings()
	case pageTools:
		return ui.toolSettings()
	case pageRemote:
		return ui.remoteSettings()
	case registry.ShortcutsPage:
		return ui.shortcutSettings()
	case loopySettingsPage, loopyLinksPage, loopyVaultPage:
		return ui.loopySettings(page)
	case "Extensions":
		return ui.extensionSettings(localExtensions{ui}, container.NewVBox(view.pageTitle("Extensions", pageTools, nil), view.scope()))
	case "GitHub":
		return ui.connectorSettings(localGitHub{}, container.NewVBox(view.pageTitle("GitHub", pageTools, nil), view.scope()))
	case "Git servers":
		return ui.gitServersSettings(localGitForge{}, container.NewVBox(view.pageTitle("Git servers", pageTools, nil), view.scope()))
	case UsagePage:
		return ui.usageSettings()
	}
	return ui.appearanceSettings()
}

// link shows a sub-page over its section, from one of the section's rows.
func (view *settingsView) link(page string) func() {
	return func() { view.show(page) }
}

// push opens a page over the current one.
func (view *settingsView) push(frame settingsFrame) {
	view.frames = append(view.frames, frame)
	view.present()
}

// drop leaves the page on top.
func (view *settingsView) drop() {
	if n := len(view.frames); n > 0 {
		if leave := view.frames[n-1].leave; leave != nil {
			leave()
		}
		view.frames = view.frames[:n-1]
	}
}

// back returns to the page below, or to the conversation from a section.
func (view *settingsView) back() {
	if len(view.frames) <= 1 {
		view.close()
		return
	}
	if len(view.frames) == view.base() { // from a sub-page to its section, built again
		view.show(view.section)
		return
	}
	view.confirmLeave(len(view.frames)-1, func() {
		view.drop()
		view.present()
	})
}

func (view *settingsView) confirmLeave(keep int, next func()) {
	for i := len(view.frames) - 1; i >= keep; i-- {
		if ask := view.frames[i].beforeLeave; ask != nil {
			ask(next)
			return
		}
	}
	next()
}

// done leaves the page on top after it saved: the one below is built again
// from what is now stored.
func (view *settingsView) done() {
	if n := len(view.frames); n > 1 {
		view.frames[n-1].leave = nil
		view.frames[n-1].beforeLeave = nil
	}
	if len(view.frames) == view.base()+1 {
		view.show(view.page)
		return
	}
	view.back()
}

func (view *settingsView) present() {
	view.searching = false
	frame := view.frames[len(view.frames)-1]
	view.column.Objects = []fyne.CanvasObject{frame.content}
	view.column.Refresh()
	view.barRow.Objects = frame.actions
	if len(frame.actions) > 0 {
		view.bar.Show()
	} else {
		view.bar.Hide()
	}
	view.view.Refresh()
	view.scroll.ScrollToTop()
	view.ui.curtain.reveal()
}

// ---------------------------------------------------------------------------
// What the pages are made of.

func plainFlow(text string, size float32, ink color.Color) *flowText {
	return newFlowText([]span{{text: text}}, size, ink)
}

// pageTitle heads a page; back, when given, names where the page was opened
// from and returns there.
func (settings *settingsView) pageTitle(title, back string, trailing fyne.CanvasObject) fyne.CanvasObject {
	heading := container.NewBorder(nil, nil, nil, trailing, textLine(title, 26, colText))
	if back == "" {
		return padded(8, 14, 0, 0, heading)
	}
	link := newRow(back, iconChevronLeft, styleChip, settings.back)
	return container.NewVBox(container.NewHBox(link), padded(4, 14, 0, 0, heading))
}

func sectionTitle(text string) fyne.CanvasObject {
	title := textLine(text, 14, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	return padded(18, 8, 2, 0, title)
}

// card frames rows, with a rule between two of them.
func card(rows ...fyne.CanvasObject) fyne.CanvasObject {
	box := container.New(layout.NewCustomPaddedVBoxLayout(0))
	for i, row := range rows {
		if i > 0 {
			rule := canvas.NewRectangle(colBorderSoft)
			rule.SetMinSize(fyne.NewSize(0, 1))
			box.Add(padded(0, 0, 16, 16, rule))
		}
		box.Add(row)
	}
	return surface(box, colSurface, colBorder, 12, 0)
}

// openRow is the "Open ›" at the end of a setting that has a page.
func openRow(onTap func()) *tapRow {
	row := newRow("Open", iconChevronRight, styleChip, onTap)
	row.iconAfter = true
	return row
}

// settingRow is a title and its explanation, with a control at the end.
func settingRow(title, detail string, control fyne.CanvasObject) fyne.CanvasObject {
	return settingRowTitled(plainFlow(title, 14, colText), detail, control)
}

// detailBeside is a row's detail, or "" when it only repeats the title.
func detailBeside(title, detail string) string {
	if detail == title {
		return ""
	}
	return detail
}

// settingRowTitled is settingRow with a title of its own, such as titleInfo's.
func settingRowTitled(title fyne.CanvasObject, detail string, control fyne.CanvasObject) fyne.CanvasObject {
	text := container.New(layout.NewCustomPaddedVBoxLayout(3), title)
	if detail != "" {
		text.Add(plainFlow(detail, 12.5, colMuted))
	}
	var end fyne.CanvasObject
	if control != nil {
		end = padded(0, 0, 20, 0, container.NewCenter(control))
	}
	// The text keeps the row's width and sits at mid-height beside a taller control.
	return padded(13, 13, 16, 16, container.NewBorder(nil, nil, nil, end, container.NewVBox(layout.NewSpacer(), text, layout.NewSpacer())))
}

// settingStack is a title and its explanation above a wide control.
func settingStack(title, detail string, below fyne.CanvasObject) fyne.CanvasObject {
	return settingStackTitled(plainFlow(title, 14, colText), detail, below)
}

// settingStackTitled is settingStack with a title of its own.
func settingStackTitled(title fyne.CanvasObject, detail string, below fyne.CanvasObject) fyne.CanvasObject {
	text := container.New(layout.NewCustomPaddedVBoxLayout(3), title)
	if detail != "" {
		text.Add(plainFlow(detail, 12.5, colMuted))
	}
	return padded(13, 14, 16, 16, container.New(layout.NewCustomPaddedVBoxLayout(9), text, below))
}

// iconInfo is the (i) after a title that has a longer explanation.
var iconInfo = lineIcon("info", `<circle cx="8" cy="8" r="5.5"/><path d="M8 7.2v3.8M8 4.8h.01" stroke-width="1.8"/>`)

// titleInfo is a title with an (i) after it: the explanation shows in a
// tooltip while the (i) is hovered, so the row's own text can stay short.
func titleInfo(tips *tipLayer, title, explanation string) fyne.CanvasObject {
	mark := newRow("", iconInfo, styleIcon, nil)
	mark.onHover = func(in bool) {
		if in {
			tips.show(mark, explanation)
		} else {
			tips.hide()
		}
	}
	// One line: in a box a wrapping text gets its narrowest width and
	// breaks after every word.
	return container.NewHBox(container.NewCenter(textLine(title, 14, colText)), padded(2, 0, 6, 0, mark))
}

// widthLayout gives its content a width of its own and the height it
// needs at that width, as it changes: a message that wraps.
type widthLayout struct{ width float32 }

func (wide *widthLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	height := float32(0)
	for _, object := range objects {
		height = fyne.Max(height, object.MinSize().Height)
	}
	return fyne.NewSize(wide.width, height)
}

func (wide *widthLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, object := range objects {
		object.Move(fyne.NewPos(0, 0))
		object.Resize(size)
	}
}

// sized gives a control (an entry, a picker) a width of its own.
func sized(width float32, object fyne.CanvasObject) fyne.CanvasObject {
	return container.NewGridWrap(fyne.NewSize(width, object.MinSize().Height), object)
}

// toggle is an on/off switch.
type toggle struct {
	widget.BaseWidget
	on       bool
	at       float32 // 0 off .. 1 on, eased
	anim     *fyne.Animation
	onChange func(bool)
}

func newToggle(on bool, onChange func(bool)) *toggle {
	switchControl := &toggle{on: on, onChange: onChange}
	if on {
		switchControl.at = 1
	}
	switchControl.ExtendBaseWidget(switchControl)
	return switchControl
}

func (switchControl *toggle) Cursor() desktop.Cursor { return desktop.PointerCursor }

// set changes the switch without telling onChange.
func (switchControl *toggle) set(on bool) {
	if switchControl.on == on {
		return
	}
	switchControl.on = on
	if switchControl.anim != nil {
		switchControl.anim.Stop()
	}
	from, to := switchControl.at, float32(0)
	if on {
		to = 1
	}
	switchControl.anim = motion(130*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		switchControl.at = from + (to-from)*p
		switchControl.Refresh()
	})
}

func (switchControl *toggle) Tapped(*fyne.PointEvent) {
	switchControl.set(!switchControl.on)
	if switchControl.onChange != nil {
		switchControl.onChange(switchControl.on)
	}
}

func (switchControl *toggle) CreateRenderer() fyne.WidgetRenderer {
	renderer := &toggleRenderer{toggle: switchControl, track: canvas.NewRectangle(colBorder), knob: canvas.NewCircle(colMuted)}
	renderer.track.CornerRadius = rounded(10)
	renderer.Refresh()
	return renderer
}

type toggleRenderer struct {
	toggle *toggle
	track  *canvas.Rectangle
	knob   *canvas.Circle
}

func (renderer *toggleRenderer) MinSize() fyne.Size { return fyne.NewSize(36, 20) }
func (renderer *toggleRenderer) Layout(fyne.Size) {
	renderer.track.Resize(fyne.NewSize(36, 20))
	renderer.knob.Resize(fyne.NewSquareSize(14))
	renderer.knob.Move(fyne.NewPos(3+16*renderer.toggle.at, 3))
}

func (renderer *toggleRenderer) Refresh() {
	renderer.track.FillColor = mix(colBorder, colAmber, renderer.toggle.at)
	renderer.knob.FillColor = mix(colMuted, colInk, renderer.toggle.at)
	renderer.Layout(renderer.toggle.Size())
	renderer.track.Refresh()
	renderer.knob.Refresh()
}

func (renderer *toggleRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{renderer.track, renderer.knob}
}

func (renderer *toggleRenderer) Destroy() {}

// row is a setting's row: its title and explanation are the shared list's,
// the same on this page, on a server's, in the search and on the phone.
func (view *settingsView) row(key string, control fyne.CanvasObject) fyne.CanvasObject {
	return view.rowSaying(key, registryText(key), control)
}

// rowSaying is row with an explanation of its own: what is chosen now.
func (view *settingsView) rowSaying(key, detail string, control fyne.CanvasObject) fyne.CanvasObject {
	return view.mark(key, settingOf(key, detail, control))
}

// settingOf is a setting's row that the search does not lead to: a server's.
func settingOf(key, detail string, control fyne.CanvasObject) fyne.CanvasObject {
	setting, _ := registry.Lookup(key)
	return settingRow(setting.Title, detail, control)
}

// registryText is a setting's explanation in the shared list.
func registryText(key string) string {
	setting, _ := registry.Lookup(key)
	return setting.Description
}

// gap separates two cards that need no heading between them.
func gap() fyne.CanvasObject {
	space := canvas.NewRectangle(color.Transparent)
	space.SetMinSize(fyne.NewSize(0, 8))
	return space
}

// ---------------------------------------------------------------------------
// Appearance, Notifications & window.

// firstPage is the page the settings open on: the first one shown, though
// not the version's, which is the browser client's only page of its own.
func firstPage() string {
	for _, section := range registry.Sections() {
		if section.Title != pageUpdates && settingsSectionShown(section.Title) {
			return section.Title
		}
	}
	return pageModels
}

func (ui *desktopUI) appearanceSettings() fyne.CanvasObject {
	view := ui.prefs
	sortPicker := newPicker(ui.window, "Sort worktrees by", styleField, nil)
	order, _ := registry.Lookup(registry.KeyWorktreeSort)
	for _, value := range order.Values {
		sortPicker.Options = append(sortPicker.Options, value.Label)
	}
	current := ui.worktreeSort
	if sortLabels[current] == "" {
		current = gitrepo.SortRecent
	}
	sortPicker.SetSelected(order.Label(current))
	sortPicker.onChanged = func(label string) {
		for _, value := range order.Values {
			if value.Label == label {
				ui.setWorktreeSort(value.ID)
			}
		}
	}
	look, custom := ui.appearanceRows(view)
	return container.NewVBox(view.pageTitle(pageAppearance, "", nil),
		card(append(look, view.row(registry.KeyAnimations, newToggle(!animationsOff, ui.setAnimations)))...),
		sectionTitle(registry.GroupThemes),
		card(custom...),
		sectionTitle(registry.GroupSidebar),
		card(view.row(registry.KeyWorktreeSort, sized(200, sortPicker.row))))
}

// windowSettings is Notifications & window: what 1loop shows of itself
// outside its window.
func (ui *desktopUI) windowSettings() fyne.CanvasObject {
	view := ui.prefs
	return container.NewVBox(view.pageTitle(pageWindow, "", nil),
		card(view.row(registry.KeyNotifications, newToggle(!ui.notificationsOff, ui.setNotifications)),
			view.row("general.close_to_tray", newToggle(!ui.closeQuits, func(on bool) {
				ui.closeQuits = !on
				platform.Devf("ui", "close to tray %v", on)
				ui.save()
			}))),
		sectionTitle(registry.GroupDiscord),
		card(view.row(registry.KeyDiscordPresence, newToggle(ui.discordPresence, func(on bool) { ui.setDiscordPresence(on, ui.discordDetails) })),
			view.row(registry.KeyDiscordDetails, newToggle(ui.discordDetails, func(on bool) { ui.setDiscordPresence(ui.discordPresence, on) }))))
}

// setDiscordPresence turns the Discord status on or off, with or without
// the chat's details.
func (ui *desktopUI) setDiscordPresence(on, details bool) {
	ui.discordPresence, ui.discordDetails = on, details
	platform.Devf("ui", "discord status %v, details %v", on, details)
	ui.syncPresence()
	ui.save()
}

// setAnimations turns the interface's animations on or off.
func (ui *desktopUI) setAnimations(on bool) {
	animationsOff = !on
	platform.Devf("ui", "animations %v", on)
	ui.save()
}

// setWorktreeSort orders the worktrees, in the sidebar and the Repository
// window.
func (ui *desktopUI) setWorktreeSort(id string) {
	if id == ui.worktreeSort {
		return
	}
	ui.worktreeSort = id
	ui.save()
	ui.renderChats()
	if ui.repoWindow != nil {
		ui.repoWindow.render()
	}
}

// pageButton opens a sub-page of the section.
func (view *settingsView) pageButton(page string) fyne.CanvasObject {
	return openRow(view.link(page))
}

// emptyRow is a zero-size hidden placeholder for optional items in a VBox.
// Unlike layout.NewSpacer(), it never expands to push content downward (#803).
func emptyRow() fyne.CanvasObject {
	empty := container.NewWithoutLayout()
	empty.Hide()
	return empty
}

// modelSettings is Models & accounts: the connections, and what happens at
// a usage limit.
func (ui *desktopUI) modelSettings() fyne.CanvasObject {
	view := ui.prefs
	add := newRow("Add connection", iconPlus, stylePrimary, func() {
		id := core.Identifier()
		ui.connectionEditor(agent.Connection{ID: id, AuthProfile: id, Name: "New connection", Provider: "compatible", Enabled: true, AllModels: true})
	})
	resume := ui.autoResume != nil && ui.autoResume.Enabled
	resumeToggle := newToggle(resume, nil)
	resumeToggle.onChange = func(on bool) {
		if err := ui.setAutoResume(on); err != nil {
			resumeToggle.set(!on)
			ui.configureAutoResume() // no steps yet: they are chosen there
		}
	}
	return container.NewVBox(
		view.pageTitle(pageModels, "", container.NewCenter(add)),
		view.scope(),
		view.mark("models.connections", ui.connectionRows()),
		padded(6, 4, 2, 0, plainFlow(registryText("models.connections"), 12.5, colMuted)),
		gap(),
		card(view.row(registry.KeyAutoResume,
			container.New(layout.NewCustomPaddedHBoxLayout(14), container.NewCenter(resumeToggle), newRow("Set up…", nil, styleOutline, ui.configureAutoResume)))),
	)
}

// chatSettings is Chats: what 1loop does in a chat and around it.
func (ui *desktopUI) chatSettings() fyne.CanvasObject {
	view := ui.prefs
	return container.NewVBox(
		view.pageTitle(pageChats, "", nil),
		view.scope(),
		card(view.row(registry.KeyWrapUp, newToggle(!ui.wrapUpOff, func(on bool) { ui.setWrapUp(on) })),
			view.row(registry.KeyDynamicCompaction, newToggle(!ui.classicCompaction, func(on bool) { ui.setDynamicCompaction(on) })),
			view.mark(registry.KeyNamingModel, ui.namingSetting()),
			view.row("general.import", newRow("Import…", nil, styleOutline, ui.importChats))),
	)
}

// setAutoResume turns automatic resumption on or off; on needs steps.
func (ui *desktopUI) setAutoResume(on bool) error {
	if on && (ui.autoResume == nil || len(ui.autoResume.Steps) == 0) {
		return errors.New("nothing to do at a usage limit yet: choose it in Settings first")
	}
	if ui.autoResume == nil {
		ui.autoResume = &agent.AutoResume{}
	}
	ui.autoResume.Enabled = on
	ui.save()
	ui.remote.settingsChanged()
	return nil
}

// permissionText says what a choice of Tool permissions does.
func permissionText(mode string) string {
	switch mode {
	case "yolo":
		return "The agent runs commands and edits files without asking you."
	case "auto":
		return "Commands that only read run at once, the others in a sandbox."
	}
	return "The agent asks you before each command and each file edit."
}

// agentSettings is Permissions & instructions: what the agent may do, what
// it is told, what it remembers, and the commands run around its work.
func (ui *desktopUI) agentSettings() fyne.CanvasObject {
	view := ui.prefs
	mode := newPicker(ui.window, "Tool permissions", styleField, nil)
	mode.Options = []string{"Approval required", "YOLO mode"}
	modes := []string{"approval", "yolo"}
	if agent.AutoModeOffered(ui.computerConfig()) { // ChatGPT and Claude Code only
		mode.Options, modes = append(mode.Options, "Auto mode"), append(modes, "auto")
	}
	selected := mode.Options[0]
	for i, name := range modes {
		if ui.approvalMode == name {
			selected = mode.Options[i]
		}
	}
	mode.SetSelected(selected)
	mode.onChanged = func(label string) {
		for i, option := range mode.Options {
			if label == option {
				ui.approvalMode = modes[i]
			}
		}
		platform.Devf("ui", "approval mode %s", ui.approvalMode)
		ui.updateApprovalControl()
		ui.save()
		view.redraw() // the row says what the choice does
	}
	entry := widget.NewMultiLineEntry()
	entry.Wrapping = fyne.TextWrapWord
	entry.SetMinRowsVisible(10)
	entry.SetText(ui.userInstructions)
	entry.SetPlaceHolder("Language, tone, coding conventions, level of detail…")
	entry.OnChanged = func(text string) {
		ui.userInstructions = strings.TrimSpace(text)
		ui.save()
	}
	ui.preferencesEntry = entry
	instructions, _ := registry.Lookup("agent.preferences")
	told := []fyne.CanvasObject{
		view.mark("agent.preferences", settingStack(instructions.Title, instructions.Description, entry)),
		view.row(registry.KeyMemory, newToggle(!ui.memoryOff, func(on bool) { ui.setMemory(on) })),
	}
	about := registryText("agent.project_memory")
	open := ui.computerConfig()
	edit := newRow("Edit", nil, styleOutline, func() { ui.editProjectMemory(localTarget, open.Workspace) })
	if open.Workspace == "" || open.InScratch() {
		about = "Open a project first."
		edit.Disable()
	}
	told = append(told, view.rowSaying("agent.project_memory", about, edit))
	return container.NewVBox(
		view.pageTitle(pageAgent, "", nil),
		view.scope(),
		card(view.rowSaying(registry.KeyApprovalMode, permissionText(ui.approvalMode), sized(200, mode.row))),
		sectionTitle(registry.GroupInstructions),
		card(told...),
		sectionTitle(registry.GroupAutomation),
		card(view.mark("advanced.hooks", ui.hooksRow())),
	)
}

func (ui *desktopUI) setMemory(on bool) {
	ui.memoryOff = !on
	ui.save()
	ui.remote.settingsChanged()
}

func (ui *desktopUI) setWrapUp(on bool) {
	ui.wrapUpOff = !on
	ui.save()
	ui.remote.settingsChanged()
}

func (ui *desktopUI) setDynamicCompaction(on bool) {
	ui.classicCompaction = !on
	platform.Devf("ui", "dynamic compaction %v", on)
	ui.save()
}

// toolSettings is Tools: what extends the agent, and its
// browser and screen.
func (ui *desktopUI) toolSettings() fyne.CanvasObject {
	view := ui.prefs
	github := registryText("tools.github") // what it is for, until it is connected
	if state := githubconnector.Default.Status(); state.Connected {
		github = "Connected as @" + state.Login + "."
	}
	gitServersText := registryText("tools.git_servers")
	if gs := gitforge.Default.Status(); gs.Enabled {
		active := 0
		for _, s := range gs.Servers {
			if s.Enabled {
				active++
			}
		}
		if active > 0 {
			gitServersText = fmt.Sprintf("%d connected.", active)
		}
	}
	return container.NewVBox(
		view.pageTitle(pageTools, "", nil),
		view.scope(),
		card(view.row("tools.extensions", view.pageButton("Extensions")),
			view.rowSaying("tools.github", github, view.pageButton("GitHub")),
			view.rowSaying("tools.git_servers", gitServersText, view.pageButton("Git servers"))),
		sectionTitle(registry.GroupBrowser),
		card(view.row("tools.browser_data", ui.clearBrowserButton()),
			view.row("tools.import_cookies", newRow("Import…", nil, styleOutline, ui.importCookies)),
			view.mark("tools.computer_screen", ui.computerScreenRow())),
	)
}

func (ui *desktopUI) setNotifications(on bool) {
	ui.notificationsOff = !on
	platform.Devf("ui", "notifications %v", on)
	ui.save()
}

// setCrashReports turns the offer after a crash on or off.
func (ui *desktopUI) setCrashReports(on bool) {
	ui.crashReportsOff = !on
	platform.Devf("ui", "crash reports %v", on)
	ui.save()
}

// hooksRow edits the user's hooks file in 1loop, or opens it (made with an
// empty list the first time) in the system's editor.
func (ui *desktopUI) hooksRow() fyne.CanvasObject {
	path := agent.HooksPath()
	count := agent.HookCount()
	detail := registryText("advanced.hooks")
	if count > 0 {
		detail = fmt.Sprintf("%d in use, from %s.", count, path)
	}
	edit := newRow("Edit", nil, styleOutline, ui.editHooks)
	return settingOf("advanced.hooks", detail, container.NewHBox(edit, newRow("Open file", nil, styleChip, func() {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			_ = os.MkdirAll(filepath.Dir(path), 0700)
			_ = os.WriteFile(path, []byte("{\n  \"hooks\": {\n    \"PreToolUse\": [],\n    \"PostToolUse\": [],\n    \"UserPromptSubmit\": [],\n    \"Stop\": []\n  }\n}\n"), 0600)
		}
		if err := fyne.CurrentApp().OpenURL(&url.URL{Scheme: "file", Path: path}); err != nil {
			ui.notice("Hooks", "The file could not be opened: "+err.Error()+"\n\n"+path)
		}
	})))
}

// editHooks is the hooks file in an editor in the window: saved only when
// it is valid, with the reason when it is not.
func (ui *desktopUI) editHooks() {
	content, err := agent.ReadHooks()
	if err != nil {
		ui.notice("Hooks", err.Error())
		return
	}
	editor := widget.NewMultiLineEntry()
	editor.TextStyle = fyne.TextStyle{Monospace: true}
	editor.Wrapping = fyne.TextWrapOff
	editor.SetText(content)
	problem := note("")
	scroll := container.NewScroll(editor)
	scroll.SetMinSize(fyne.NewSize(0, 360))
	body := container.NewBorder(note("Example: {\"hooks\": {\"PostToolUse\": [{\"matcher\": \"edit_file|apply_patch\", \"hooks\": [{\"type\": \"command\", \"command\": \"gofmt -w .\"}]}]}}"), problem, nil, nil, scroll)
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	save := newRow("Save", nil, stylePrimary, func() {
		if err := agent.SaveHooks(editor.Text); err != nil {
			problem.SetText(err.Error())
			return
		}
		dialog.dismiss()
		if ui.prefs.on(pageAgent) {
			ui.prefs.show(pageAgent) // the count follows
		}
	})
	dialog = ui.modal("Hooks", body, 640, nil, cancel, save)
}

func (ui *desktopUI) clearBrowserButton() fyne.CanvasObject {
	var button *tapRow
	button = newRow("Clear…", iconTrash, styleOutline, func() {
		ui.confirm("Clear browsing data?", "Cookies, logins and history of the agents' browser will be erased.", "Clear", func() {
			button.Disable()
			ui.clearBrowserData(func(err error) {
				button.Enable()
				if err != nil {
					ui.notice("Browsing data", "Some data could not be cleared: "+err.Error())
					return
				}
				ui.notice("Browsing data", "The browser's data is cleared.")
			})
		})
	})
	return button
}

// computerScreenRow shows the screen Computer Use shares, with buttons to
// pick another one in the desktop's dialog or to forget the permission.
func (ui *desktopUI) computerScreenRow() fyne.CanvasObject {
	grant := computeruse.LoadComputerGrant()
	detail := "Your system asks which screen to share each time."
	if grant.Token != "" {
		detail = fmt.Sprintf("Shared without asking: %d \u00d7 %d.", grant.Width, grant.Height)
	}
	refresh := func() { // the page, if it is still the one on screen
		if ui.prefs.on(pageTools) {
			ui.prefs.show(pageTools)
		}
	}
	var change *tapRow
	change = newRow("Change…", nil, styleOutline, func() {
		change.Disable()
		ui.chooseComputerScreen(func(err error) {
			change.Enable()
			if err != nil {
				ui.notice("Computer Use", "The screen did not change: "+err.Error())
			}
			refresh()
		})
	})
	forget := newRow("Forget", iconTrash, styleOutline, func() {
		if err := ui.forgetComputerScreen(); err != nil {
			ui.notice("Computer Use", "The permission could not be forgotten: "+err.Error())
		}
		refresh()
	})
	if grant.Token == "" {
		forget.Disable()
	}
	return settingOf("tools.computer_screen", detail, container.NewHBox(change, forget))
}

// ---------------------------------------------------------------------------
// Connections.

// connectionRows is the card of the connections, each with its switch.
func (ui *desktopUI) connectionRows() fyne.CanvasObject {
	var rows []fyne.CanvasObject
	for _, conn := range ui.connectionsList {
		connectionValue := conn
		enabled := newToggle(connectionValue.Enabled, func(on bool) {
			for i := range ui.connectionsList {
				if ui.connectionsList[i].ID == connectionValue.ID {
					ui.connectionsList[i].Enabled = on
				}
			}
			platform.Devf("ui", "connection %q enabled %v", connectionValue.Name, on)
			ui.save()
			ui.refreshModels()
		})
		edit := newRow("Edit", iconChevronRight, styleChip, func() { ui.connectionEditor(connectionValue) })
		edit.iconAfter = true
		detail := agent.ProviderName(connectionValue.Provider)
		if connectionValue.Provider == "claudecode" {
			detail += " · " + claudeAccountText(connectionValue)
		}
		if ui.keyMissing(connectionValue.ID) && !ui.keysLoading {
			detail += " · " + keyNeeded
		}
		rows = append(rows, settingRow(connectionValue.Name, detailBeside(connectionValue.Name, detail), container.New(layout.NewCustomPaddedHBoxLayout(14), container.NewCenter(enabled), edit)))
	}
	if len(rows) == 0 {
		rows = append(rows, settingRow("No connection yet", "Add one to get started.", nil))
	}
	return card(rows...)
}

// removeConnection forgets a connection (and signs a ChatGPT account out).
func (ui *desktopUI) removeConnection(conn agent.Connection, done func()) {
	ui.confirm("Remove connection?", "Remove “"+conn.Name+"” from 1loop? Chats are kept. ChatGPT sessions end.", "Remove", func() {
		finish := func() {
			kept := []agent.Connection{}
			for _, entry := range ui.connectionsList {
				if entry.ID != conn.ID {
					kept = append(kept, entry)
				}
			}
			ui.connectionsList = kept
			ui.setKey(conn.ID, "") // out of the secret store too
			ui.save()
			ui.refreshModels()
			done()
		}
		if conn.Provider == "claudecode" && conn.ClaudeHome() != "" {
			go func() {
				ctx, cancel := context.WithTimeout(ui.ctx, 25*time.Second)
				defer cancel()
				err := agent.SignOutClaude(ctx, conn)
				fyne.Do(func() {
					finish()
					if err != nil {
						ui.notice("Claude Code account not signed out", err.Error())
					}
				})
			}()
			return
		}
		if conn.Provider != "openai" {
			finish()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(ui.ctx, 25*time.Second)
			defer cancel()
			warning, err := ui.backend.DisconnectOpenAI(ctx, conn.AuthProfile)
			fyne.Do(func() {
				if err != nil {
					ui.notice("Unable to disconnect", err.Error())
					return
				}
				finish()
				if warning != "" {
					ui.notice("Account disconnected", warning)
				}
			})
		}()
	})
}

// connectionEditor opens a connection's page: a draft, saved as a whole.
func (ui *desktopUI) connectionEditor(original agent.Connection) {
	settings := ui.prefs
	draft := cloneConnection(original)
	existing := false
	for _, conn := range ui.connectionsList {
		existing = existing || conn.ID == original.ID
	}
	name := widget.NewEntry()
	name.SetText(draft.Name)
	base := widget.NewEntry()
	base.SetText(draft.BaseURL)
	key := widget.NewPasswordEntry()
	key.SetText(ui.keys[draft.ID])
	key.SetPlaceHolder("Kept in memory until 1loop closes")
	typedKey := key.Text // a key the field leaves as it was is not saved over one loaded meanwhile
	keyNote := noKeyStore
	if ui.vault.kept() {
		key.SetPlaceHolder("Kept in the system's secret store")
		keyNote = ""
		if ui.keyMissing(draft.ID) && !ui.keysLoading {
			keyNote = keyNeeded + "."
		}
	}
	enabled := newToggle(draft.Enabled, func(on bool) { draft.Enabled = on })
	typePicker := newPicker(ui.window, "Connection type", styleField, nil)
	typePicker.Options = []string{"Local vLLM", "OpenRouter", "ChatGPT account", "OpenAI-compatible API", "Claude Code", "Antigravity CLI"}
	ids := map[string]string{
		"Local vLLM":            "vllm",
		"OpenRouter":            "openrouter",
		"ChatGPT account":       "openai",
		"OpenAI-compatible API": "compatible",
		"Claude Code":           "claudecode",
		"Antigravity CLI":       "antigravity",
	}
	status := plainFlow("", 13, colMuted)
	statusWidth := &widthLayout{}
	say := func(text string) {
		status.spans, status.cut = []span{{text: text}}, nil
		// As wide as the message, on one line while it fits beside the
		// buttons; longer ones wrap.
		natural, _ := status.extent()
		statusWidth.width = fyne.Min(natural+2, 440)
		status.flow(statusWidth.width)
		status.Refresh()
		// The bar under the page takes the text's new height: two lines
		// would otherwise run out of the window.
		settings.view.Refresh()
	}
	var loadModels func() // set once its button is built

	// Access: an address and a key, a ChatGPT sign-in, or nothing (Claude Code).
	apiFields := card(
		settingRow("API base URL", "", sized(340, base)),
		settingRow("API key", keyNote, sized(340, key)))
	loginLink := widget.NewHyperlink("Open sign-in in your browser", nil)
	loginLink.Hide()
	account := plainFlow("Not signed in.", 12.5, colMuted)
	showAccount := func(email string) {
		if email == "" {
			email = "Not signed in."
		}
		account.spans, account.cut = []span{{text: email}}, nil
		account.flow(account.Size().Width)
		account.Refresh()
	}
	if draft.Provider == "openai" {
		if auth, err := ui.backend.GetOpenAI(draft.AuthProfile); err == nil {
			auth.Mu.Lock()
			showAccount(auth.Account.Email)
			auth.Mu.Unlock()
		}
	}
	var cancelLogin context.CancelFunc
	login := newRow("Continue with ChatGPT", nil, styleOutline, nil)
	login.onTap = func() {
		if cancelLogin != nil {
			cancelLogin()
		}
		ctx, cancel := context.WithTimeout(ui.ctx, 5*time.Minute)
		cancelLogin = cancel
		profile := draft.AuthProfile
		login.Disable()
		say("Preparing sign-in…")
		go func() {
			defer cancel()
			raw, done, err := ui.backend.BeginOpenAI(ctx, profile)
			fyne.Do(func() {
				if err != nil {
					login.Enable()
					say(err.Error())
					return
				}
				parsed, _ := url.Parse(raw)
				loginLink.SetURL(parsed)
				loginLink.Show()
				say("Open the link, authorize 1loop, then return here.")
			})
			if err != nil {
				return
			}
			err = <-done
			fyne.Do(func() {
				login.Enable()
				loginLink.Hide()
				if err != nil {
					say(err.Error())
					return
				}
				say("Account connected.")
				email := ""
				if auth, errorValue := ui.backend.GetOpenAI(profile); errorValue == nil {
					auth.Mu.Lock()
					email = auth.Account.Email
					auth.Mu.Unlock()
					showAccount(email)
				}
				ui.chatGPTConnected(email, loadModels)
			})
		}()
	}
	oauthFields := card(settingStack("ChatGPT account", "Uses your ChatGPT subscription. Sign in with your browser.",
		container.NewVBox(account, container.NewHBox(login), loginLink)))
	claudeState := plainFlow("", 12.5, colMuted)
	claudeAccount := plainFlow("", 12.5, colMuted)
	installClaude := newRow("Install Claude Code", nil, styleOutline, nil)
	showClaudeAccount := func() { setFlow(claudeAccount, claudeAccountText(draft)) }
	signInClaude := newRow("Sign in", nil, styleOutline, func() { ui.signInClaude(draft, showClaudeAccount) })
	// The login: the system Claude Code one, or this connection's own, so
	// that two connections can be two accounts (claude_accounts.go).
	claudeLogins := map[string]string{"System Claude Code login": "", "Own login for this connection": agent.ClaudeOwnLogin}
	claudeLogin := newPicker(ui.window, "Login", styleField, func(label string) {
		draft.ClaudeLogin = claudeLogins[label]
		showClaudeAccount()
	})
	claudeLogin.Options = []string{"System Claude Code login", "Own login for this connection"}
	claudeLoginLabel := func() string {
		if draft.ClaudeLogin == agent.ClaudeOwnLogin {
			return "Own login for this connection"
		}
		return "System Claude Code login"
	}
	claudeLogin.SetSelected(claudeLoginLabel())
	showClaude := func() {
		path, err := agent.ClaudeExecutable()
		problem := agent.ClaudeInstallProblem()
		showClaudeAccount()
		switch {
		case err == nil:
			setFlow(claudeState, "Installed: "+path)
			installClaude.Hide()
			signInClaude.Show()
		case problem != "":
			signInClaude.Hide()
			setFlow(claudeState, "Not installed on this computer. "+problem)
			installClaude.Hide()
		default:
			signInClaude.Hide()
			setFlow(claudeState, "Not installed on this computer.")
			installClaude.Show()
		}
	}
	installClaude.onTap = func() { ui.installClaudeCode(showClaude) }
	claudeFields := card(settingStackTitled(titleInfo(ui.tips, "Claude Code on this computer", "Runs in Claude Code's own harness on your subscription. A run billed outside it is stopped."), "Runs the Claude Code installed here, with its own sign-in.",
		container.NewVBox(claudeState, container.NewHBox(installClaude))),
		settingRow("Login", "The system login, or this connection's own account.", sized(340, claudeLogin.row)),
		settingStack("Account", "", container.NewVBox(claudeAccount, container.NewHBox(signInClaude))))
	agyState := plainFlow("", 12.5, colMuted)
	showAgy := func() {
		if path, err := agent.AgyExecutable(); err == nil {
			setFlow(agyState, "Installed: "+path+". Sign in by running agy once in a terminal.")
		} else {
			setFlow(agyState, "Not installed. Install the Antigravity CLI, then run agy once.")
		}
	}
	agyFields := card(settingStack("Antigravity CLI on this computer", "Runs the agy command here, with its own Google sign-in.",
		container.NewVBox(agyState, plainFlow(agent.AgyTerms, 12, colMuted))))
	access := container.NewStack(apiFields, oauthFields, claudeFields, agyFields)

	routing := jsonEntry(draft.Routing)
	parameters := jsonEntry(draft.Parameters)
	routingRow := settingStack("OpenRouter routing (JSON)", "Provider order and fallbacks, for every model here.", routing)
	advanced := container.NewVBox()
	showAdvanced := func() {
		rows := []fyne.CanvasObject{}
		if draft.Provider == "openrouter" {
			rows = append(rows, routingRow)
		}
		rows = append(rows, settingStack("Request parameters (JSON)",
			"Such as temperature or seed. Model and tools stay 1loop's.", parameters))
		advanced.Objects = []fyne.CanvasObject{card(rows...)}
		advanced.Refresh()
	}

	// Models: which ones of the catalog appear in the composer.
	var models []agent.ModelChoice
	defaultRows := container.NewVBox()
	showDefaults := func() {
		defaultRows.Objects = []fyne.CanvasObject{ui.defaultModelFields(&draft, models)}
		defaultRows.Refresh()
	}
	search := widget.NewEntry()
	search.SetPlaceHolder("Search the models…")
	modelRows := container.New(layout.NewCustomPaddedVBoxLayout(0))
	allModels := newToggle(draft.AllModels, nil)
	var listModels func()
	listModels = func() {
		const shown = 150 // more rows than anyone reads: the search narrows them
		modelRows.Objects = nil
		query := strings.ToLower(strings.TrimSpace(search.Text))
		count, matching := 0, 0
		for _, model := range models {
			if !strings.Contains(strings.ToLower(model.Name+" "+model.ID), query) {
				continue
			}
			if matching++; count >= shown {
				continue
			}
			count++
			model := model
			include := newToggle(draft.Includes(model.ID), func(on bool) {
				if draft.AllModels { // choosing one model ends "all of them"
					draft.Models = nil
					for _, choice := range models {
						draft.Models = append(draft.Models, choice.ID)
					}
					draft.AllModels = false
					allModels.set(false)
				}
				chosen := []string{}
				for _, id := range draft.Models {
					if id != model.ID {
						chosen = append(chosen, id)
					}
				}
				if on {
					chosen = append(chosen, model.ID)
				}
				draft.Models = chosen
			})
			configure := newRow("Configure", iconChevronRight, styleChip, func() { ui.modelPreferencesEditor(&draft, model, key.Text) })
			configure.iconAfter = true
			if count > 1 {
				rule := canvas.NewRectangle(colBorderSoft)
				rule.SetMinSize(fyne.NewSize(0, 1))
				modelRows.Add(padded(0, 0, 16, 16, rule))
			}
			modelRows.Add(padded(8, 8, 16, 12, container.NewBorder(nil, nil, container.NewCenter(include), configure,
				padded(0, 0, 12, 8, newFitLabel(model.Name, 13.5, colText)))))
		}
		switch {
		case len(models) == 0:
			modelRows.Add(settingRow("No catalog loaded", "Load the models to choose which ones to show.", nil))
		case matching == 0:
			modelRows.Add(settingRow("No model matches", "", nil))
		case matching > count:
			modelRows.Add(settingRow(fmt.Sprintf("%d more", matching-count), "Search to narrow the list.", nil))
		}
		modelRows.Refresh()
	}
	search.OnChanged = func(string) { listModels() }
	allModels.onChange = func(on bool) {
		draft.AllModels = on
		listModels()
	}
	var loadGeneration int
	load := newRow("Load models", nil, styleOutline, nil)
	load.onTap = func() {
		loadGeneration++
		generation := loadGeneration
		snapshot := draft
		snapshot.BaseURL = strings.TrimSpace(base.Text)
		apiKey := key.Text
		say("Loading the model catalog…")
		go func() {
			choices, err := ui.backend.ConnectionModels(ui.ctx, snapshot, apiKey)
			fyne.Do(func() {
				if generation != loadGeneration {
					return
				}
				if err != nil {
					say(err.Error())
					return
				}
				models = nil
				for _, choice := range choices {
					if !choice.IsDefaultPreset() {
						models = append(models, choice)
					}
				}
				showDefaults()
				listModels()
				say(fmt.Sprintf("%d models loaded.", len(models)))
			})
		}()
	}
	loadModels = load.onTap

	typePicker.onChanged = func(label string) {
		previous := draft.Provider
		draft.Provider = ids[label]
		apiFields.Hide()
		oauthFields.Hide()
		claudeFields.Hide()
		agyFields.Hide()
		switch draft.Provider {
		case "openai":
			oauthFields.Show()
		case "claudecode":
			if !existing && previous != draft.Provider {
				draft.ClaudeLogin = agent.NewClaudeLogin(ui.connectionsList, draft.ID)
				claudeLogin.SetSelected(claudeLoginLabel())
			}
			claudeFields.Show()
			showClaude()
			// Choosing Claude Code without it installed offers to install it.
			if _, err := agent.ClaudeExecutable(); err != nil && previous != draft.Provider && agent.ClaudeInstallProblem() == "" {
				ui.installClaudeCode(showClaude)
			}
		case "antigravity":
			agyFields.Show()
			showAgy()
		default:
			apiFields.Show()
		}
		if draft.Provider == "openrouter" {
			base.SetText("https://openrouter.ai/api/v1")
			base.Disable()
		} else {
			base.Enable()
		}
		if draft.Provider == "vllm" && previous != draft.Provider {
			base.SetText(agent.DefaultVLLMURL)
		}
		if previous != draft.Provider { // another service: another catalog
			loadGeneration++
			models = nil
			draft.Models, draft.AllModels, draft.ModelOptions = nil, true, nil
			draft.DefaultModels = nil
			showDefaults()
			allModels.set(true)
			listModels()
		}
		showAdvanced()
		access.Refresh()
	}
	typePicker.SetSelected(agent.ProviderName(draft.Provider))
	typePicker.onChanged(agent.ProviderName(draft.Provider))
	listModels()
	showDefaults()

	title := draft.Name
	if !existing {
		title = "New connection"
	}
	page := container.NewVBox(
		settings.pageTitle(title, pageModels, nil),
		card(
			settingRow("Name", "", sized(340, name)),
			settingRow("Type", "", sized(340, typePicker.row)),
			settingRow("Enabled", "Its models are offered in the composer.", enabled)),
		sectionTitle("Access"),
		access,
		sectionTitle("Models"),
		card(
			settingRow("Show every model", "Turn off to choose them one by one below.", allModels),
			settingRow("Catalog", "Ask the service which models it offers.", load),
			padded(10, 10, 16, 16, search),
			modelRows),
		sectionTitle("Default preset"),
		defaultRows,
		sectionTitle("Advanced"),
		advanced,
	)
	if existing {
		remove := newRow("Remove", iconTrash, styleOutline, func() {
			ui.removeConnection(original, func() { settings.done() })
		})
		remove.danger = true
		page.Add(sectionTitle("Remove"))
		page.Add(card(settingRow("Remove this connection", "Chats are kept; any account here is signed out.", remove)))
	}
	page.Add(spacer(0, 16))

	saveDraft := func() bool {
		if strings.TrimSpace(name.Text) == "" {
			say("Enter a connection name.")
			return false
		}
		params, err := requestParameters(parameters.Text)
		if err != nil {
			say(err.Error())
			return false
		}
		var route map[string]any
		if draft.Provider == "openrouter" {
			if err = json.Unmarshal([]byte(routing.Text), &route); err != nil || route == nil {
				say("Routing must be a JSON object.")
				return false
			}
		}
		draft.Name = strings.TrimSpace(name.Text)
		draft.BaseURL = strings.TrimSpace(base.Text)
		if draft.Provider != "claudecode" {
			draft.ClaudeLogin = ""
		}
		draft.Routing = route
		draft.Parameters = params
		if draft.Provider != "openai" && !agent.CLIHarness(draft.Provider) {
			cfg := draft.Config("")
			cfg.APIKey = key.Text
			if _, _, err = agent.Endpoint(cfg); err != nil {
				say(err.Error())
				return false
			}
		}
		found := false
		for i, connectionValue := range ui.connectionsList {
			if connectionValue.ID == draft.ID {
				ui.connectionsList[i] = cloneConnection(draft)
				found = true
				break
			}
		}
		if !found {
			ui.connectionsList = append(ui.connectionsList, cloneConnection(draft))
		}
		if key.Text != typedKey {
			ui.setKey(draft.ID, key.Text)
		}
		platform.Devf("ui", "connection %q saved", draft.Name)
		ui.save()
		ui.refreshModels()
		return true
	}
	save := newRow("Save connection", nil, stylePrimary, func() {
		if saveDraft() {
			settings.done()
		}
	})
	initial := cloneConnection(draft)
	fields := func() [5]string { return [5]string{name.Text, base.Text, key.Text, routing.Text, parameters.Text} }
	initialFields := fields()
	beforeLeave := func(next func()) {
		if reflect.DeepEqual(draft, initial) && fields() == initialFields {
			next()
			return
		}
		var warning *sheet
		stay := newRow("Go back", nil, styleOutline, func() { warning.dismiss() })
		discard := newRow("Discard", nil, styleOutline, func() { warning.Hide(); next() })
		discard.danger = true
		keep := newRow("Save", nil, stylePrimary, func() {
			warning.Hide()
			if saveDraft() {
				next()
			}
		})
		warning = ui.modal("Unsaved changes", note("Save your choices to keep them. Do you want to discard your changes?"), 520, nil, stay, discard, keep)
	}
	cancel := newRow("Cancel", nil, styleOutline, settings.back)
	settings.push(settingsFrame{content: page, actions: []fyne.CanvasObject{
		container.NewCenter(container.New(statusWidth, status)),
		cancel,
		save,
	}, beforeLeave: beforeLeave, leave: func() {
		loadGeneration++
		if cancelLogin != nil {
			cancelLogin()
		}
	}})
}

// modelPreferencesEditor opens one model's page, over its connection's.
func (ui *desktopUI) modelPreferencesEditor(conn *agent.Connection, model agent.ModelChoice, key string) {
	settings := ui.prefs
	preferences := conn.ModelOptions[model.ID]
	routing := jsonEntry(preferences.Provider)
	parameters := jsonEntry(preferences.Parameters)
	compactAt := widget.NewEntry()
	compactConfig := conn.Config("")
	compactConfig.Model = model.ID
	if target, _ := agent.CompactDefault(compactConfig); target > 0 {
		compactAt.SetPlaceHolder("Default · " + agent.Thousands(target))
	} else {
		compactAt.SetPlaceHolder("Default · the model's window")
	}
	if preferences.CompactAt > 0 {
		compactAt.SetText(strconv.Itoa(preferences.CompactAt))
	}
	status := plainFlow("", 13, colMuted)
	say := func(text string) {
		status.spans, status.cut = []span{{text: text}}, nil
		status.flow(status.Size().Width)
		status.Refresh()
	}
	reasoning := "Not advertised by this model."
	if len(model.Efforts) > 0 {
		labels := make([]string, len(model.Efforts))
		for i, effort := range model.Efforts {
			labels[i] = agent.EffortLabel(effort)
		}
		reasoning = strings.Join(labels, ", ") + " (" + model.Source + ")"
	}
	page := container.NewVBox(
		settings.pageTitle(model.Name, conn.Name, nil),
		card(settingRow("Identifier", model.ID, nil), settingRow("Reasoning effort", reasoning, nil)),
	)
	if conn.Provider == "openrouter" {
		upstream := newPicker(ui.window, "Automatic provider routing", styleField, nil)
		upstream.Options = []string{"Automatic"}
		upstream.SetSelected("Automatic")
		if order := agent.StringsFrom(preferences.Provider["order"]); len(order) > 0 {
			upstream.Options = append(upstream.Options, order[0])
			upstream.SetSelected(order[0])
		}
		value, ok := preferences.Provider["allow_fallbacks"].(bool)
		var fallbacks *toggle
		// The JSON stays the source of truth for every routing option.
		update := func() {
			var route map[string]any
			if json.Unmarshal([]byte(routing.Text), &route) != nil || route == nil {
				route = map[string]any{}
			}
			route["order"] = []string{}
			if upstream.Selected != "Automatic" {
				route["order"] = []string{upstream.Selected}
			}
			route["allow_fallbacks"] = fallbacks.on
			routing.SetText(agent.JSONText(route))
		}
		fallbacks = newToggle(!ok || value, func(bool) { update() })
		upstream.onChanged = func(string) { update() }
		fetch := newRow("Fetch providers", nil, styleOutline, func() {
			snapshot := *conn
			go func() {
				providers, err := ui.backend.UpstreamProviders(ui.ctx, snapshot, key, model.ID)
				fyne.Do(func() {
					if err != nil {
						say(err.Error())
						return
					}
					upstream.Options = append([]string{"Automatic"}, providers...)
					say(fmt.Sprintf("%d providers available.", len(providers)))
				})
			}()
		})
		page.Add(sectionTitle("Routing"))
		page.Add(card(
			settingRow("Upstream provider", "", container.New(layout.NewCustomPaddedHBoxLayout(8), fetch, sized(220, upstream.row))),
			settingRow("Allow fallback providers", "", fallbacks),
			settingStack("Routing overrides (JSON)", "", routing)))
	}
	page.Add(sectionTitle("Context"))
	page.Add(card(settingStack("Compact at (tokens)", agent.CompactHelp(compactConfig), compactAt)))
	page.Add(sectionTitle("Parameters"))
	page.Add(card(settingStack("Request parameter overrides (JSON)",
		"Replace this connection's defaults. Save to apply them.", parameters)))
	page.Add(spacer(0, 16))
	save := newRow("Save model settings", nil, stylePrimary, func() {
		compact := 0
		if value := strings.TrimSpace(compactAt.Text); value != "" {
			var err error
			compact, err = strconv.Atoi(value)
			if err != nil || compact < 1 || compact > 1000000 || conn.Provider == "claudecode" && compact < 100000 {
				say("Enter 1 to 1,000,000 tokens (100,000 for Claude Code), or empty.")
				return
			}
		}
		params, err := requestParameters(parameters.Text)
		if err != nil {
			say(err.Error())
			return
		}
		var route map[string]any
		if conn.Provider == "openrouter" {
			if err = json.Unmarshal([]byte(routing.Text), &route); err != nil || route == nil {
				say("Routing must be a JSON object.")
				return
			}
		}
		if conn.ModelOptions == nil {
			conn.ModelOptions = map[string]agent.ModelPreferences{}
		}
		conn.ModelOptions[model.ID] = agent.ModelPreferences{Provider: route, Parameters: params, CompactAt: compact}
		settings.back()
	})
	settings.push(settingsFrame{content: page, actions: []fyne.CanvasObject{
		container.NewCenter(sized(360, status)),
		newRow("Cancel", nil, styleOutline, settings.back),
		save,
	}})
}

func requestParameters(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return nil, fmt.Errorf("Invalid JSON object: %w", err)
	}
	if params == nil {
		return nil, fmt.Errorf("Expected a JSON object")
	}
	for _, key := range []string{
		"model",
		"messages",
		"input",
		"instructions",
		"tools",
		"tool_choice",
		"stream",
		"store",
		"reasoning",
		"reasoning_effort",
		"provider",
	} {
		if _, ok := params[key]; ok {
			return nil, fmt.Errorf("%s is managed by 1loop; use its dedicated setting", key)
		}
	}
	return params, nil
}

// chatGPTConnected says the sign-in worked, and what is left to do: the
// connection is not saved yet, and its models are not loaded.
func (ui *desktopUI) chatGPTConnected(email string, loadModels func()) {
	who := "Your ChatGPT account is connected."
	if email != "" {
		who = "Your ChatGPT account " + email + " is connected."
	}
	next := textLine("What's next", 13.5, colText)
	next.TextStyle = fyne.TextStyle{Bold: true}
	step := func(number, text string) fyne.CanvasObject {
		digit := textLine(number, 13, colAmber)
		digit.TextStyle = fyne.TextStyle{Bold: true}
		return padded(6, 0, 0, 0, container.NewBorder(nil, nil, container.NewVBox(sized(18, digit)), nil, plainFlow(text, 13, colMuted)))
	}
	body := container.NewVBox(
		plainFlow(who, 13.5, colText),
		padded(16, 2, 0, 0, next),
		step("1", "Load models: 1loop asks this account which models it can use."),
		step("2", "Choose the models to show and, if you like, one for each level."),
		step("3", "Save at the bottom. Its models then show in the model menu."),
	)
	var dialog *sheet
	later := newRow("Later", nil, styleOutline, func() { dialog.dismiss() })
	load := newRow("Load models", nil, stylePrimary, func() {
		dialog.dismiss()
		if loadModels != nil {
			loadModels()
		}
	})
	dialog = ui.modal("ChatGPT account connected", body, 480, nil, later, load)
}
