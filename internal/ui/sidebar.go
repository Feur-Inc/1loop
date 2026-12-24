// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"slices"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
)

// The sidebar's width: the default, and the bounds its edge can be dragged
// within. The conversation always keeps sidebarRoom beside it.
const (
	sidebarWidth    = 280
	sidebarMinWidth = 200
	sidebarMaxWidth = 560
	sidebarRoom     = 480
)

func sidebarWidthWithin(width, total float32) float32 {
	return fyne.Max(sidebarMinWidth, fyne.Min(width, fyne.Min(sidebarMaxWidth, total-sidebarRoom)))
}

// paneLayout places the sidebar and the main area edge to edge (Fyne's
// Border inserts a padding gap between them), the shadow over the main
// area's left edge and the handle that resizes the sidebar. shown (0..1)
// slides the sidebar out when it is folded.
type paneLayout struct {
	shown  float32
	shade  float32
	chosen *float32 // the width dragged to, 0: the default
}

func (layoutSpec *paneLayout) width(total float32) float32 {
	width := *layoutSpec.chosen
	if width <= 0 {
		width = sidebarWidth
	}
	return sidebarWidthWithin(width, total)
}

func (layoutSpec *paneLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	main := objects[1].MinSize()
	return fyne.NewSize(sidebarMinWidth*layoutSpec.shown+main.Width, main.Height)
}

func (layoutSpec *paneLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	full := layoutSpec.width(size.Width)
	width := full * layoutSpec.shown
	objects[0].Move(fyne.NewPos(width-full, 0))
	objects[0].Resize(fyne.NewSize(full, size.Height))
	objects[1].Move(fyne.NewPos(width, 0))
	objects[1].Resize(fyne.NewSize(size.Width-width, size.Height))
	objects[2].Move(fyne.NewPos(width, 0))
	objects[2].Resize(fyne.NewSize(layoutSpec.shade, size.Height))
	objects[3].Move(fyne.NewPos(width-4, 0))
	objects[3].Resize(fyne.NewSize(8, size.Height))
	if layoutSpec.shown >= 1 { // not while it slides or is folded
		objects[3].Show()
	} else {
		objects[3].Hide()
	}
}

// sidebarHandle is the sidebar's right edge: dragging it sets the sidebar's
// width, which is kept for the next start. Like the side panel's handle, its
// grip lights up while the pointer is on it; at rest the edge stays bare.
type sidebarHandle struct {
	widget.BaseWidget
	ui       *desktopUI
	grip     *canvas.Rectangle
	dragging bool
	raw      float32 // the width the pointer asks for, before the bounds
	pending  bool
}

func newSidebarHandle(ui *desktopUI) *sidebarHandle {
	handle := &sidebarHandle{ui: ui, grip: canvas.NewRectangle(color.NRGBA{})}
	handle.grip.CornerRadius = 1
	handle.grip.SetMinSize(fyne.NewSize(2, 40))
	handle.ExtendBaseWidget(handle)
	return handle
}

func (handle *sidebarHandle) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewCenter(handle.grip))
}

func (handle *sidebarHandle) Cursor() desktop.Cursor { return desktop.HResizeCursor }
func (handle *sidebarHandle) MouseIn(*desktop.MouseEvent) {
	handle.grip.FillColor = colAmber
	handle.grip.Refresh()
}

func (handle *sidebarHandle) MouseMoved(*desktop.MouseEvent) {}
func (handle *sidebarHandle) MouseOut() {
	handle.grip.FillColor = color.NRGBA{}
	handle.grip.Refresh()
}

func (handle *sidebarHandle) Dragged(e *fyne.DragEvent) {
	ui := handle.ui
	total := ui.root.Size().Width
	if !handle.dragging {
		handle.dragging, handle.raw = true, ui.pane.width(total)
	}
	// Past a bound the edge waits for the pointer to come back to it.
	handle.raw += e.Dragged.DX
	ui.sidebarWidth = sidebarWidthWithin(handle.raw, total)
	handle.pending = true // laid out once per frame, as many moves as GLFW sends
}

func (handle *sidebarHandle) DragEnd() {
	handle.dragging = false
	handle.ui.flushSidebarResize()
	handle.ui.save()
}

func (ui *desktopUI) flushSidebarResize() {
	if ui.sideHandle != nil && ui.sideHandle.pending {
		ui.sideHandle.pending = false
		relayout(ui.root)
	}
}

// toggleSidebar folds or unfolds the sidebar with an eased slide (Ctrl+B).
func (ui *desktopUI) toggleSidebar() {
	from := ui.pane.shown
	to := float32(1)
	if from > 0.5 {
		to = 0
	}
	sidebar := ui.root.Objects[0]
	shade := ui.root.Objects[2]
	sidebar.Show()
	shade.Show()
	if ui.paneAnim != nil {
		ui.paneAnim.Stop()
	}
	ui.paneAnim = motion(200*time.Millisecond, easeOutQuint, func(p float32) {
		ui.pane.shown = from + (to-from)*p
		relayout(ui.root) // never Refresh: it would redraw the whole conversation on every frame
		if p >= 1 && to == 0 {
			sidebar.Hide()
			shade.Hide()
		}
	})
	ui.syncExpand(to == 0)
}

// syncExpand shows the buttons that bring the sidebar back while it is
// folded: the 1loop title bar's and Loopy's, whichever space is shown.
func (ui *desktopUI) syncExpand(folded bool) {
	if ui.tips != nil {
		ui.tips.hide() // a button's hint, under the pointer as it hides
	}
	buttons := []*tapRow{ui.expand}
	if ui.loopy != nil {
		buttons = append(buttons, ui.loopy.expand)
	}
	for _, button := range buttons {
		if folded {
			button.Show()
		} else {
			button.Hide()
		}
	}
	ui.headerBar.Refresh()
	if ui.loopy != nil {
		ui.loopy.main.Refresh()
	}
}

func sectionHeader(text string, action fyne.CanvasObject) fyne.CanvasObject {
	label := padded(16, 6, 10, 0, textLine(text, 13, colFaint))
	if action == nil {
		return label
	}
	return container.NewBorder(nil, nil, nil, padded(10, 0, 0, 2, action), label)
}

// moreButtonInset is the room withMore keeps at a row's end for its ⋯:
// a styleWindow row's width (tapRowRenderer.metrics: its icon and padding,
// which no theme changes), and 4. A constant, not a row built and measured
// for each row of the sidebar.
func moreButtonInset() float32 {
	const padX, icon = 8, 18 // styleWindow
	return icon + 2*padX + 4
}

// withMore adds a "⋯" button that appears while the row is hovered; it and a
// right click on the row open the row's context menu. A name cut short by
// the sidebar's width shows in full while the row is hovered.
func (ui *desktopUI) withMore(row *tapRow, open func(anchor fyne.CanvasObject) *sheet) fyne.CanvasObject {
	more := newRow("", iconMore, styleWindow, nil)
	row.tips = ui.tips
	row.endInset = moreButtonInset()
	more.Hide()
	// The ⋯ sits over the row's trailing text (a project's branch): that text
	// hides while the ⋯ shows, also when the pointer has left the row for it.
	var showMore func(on bool)
	var hide *time.Timer // the end of its grace period
	hideNow := func() { showMore(false) }
	showMore = func(on bool) {
		if on {
			// One ⋯ at a time: the row the pointer has just left gives its own
			// up now, not at the end of its grace period.
			if ui.moreRow != row && ui.hideMore != nil {
				ui.hideMore()
			}
			ui.moreRow, ui.hideMore = row, hideNow
			more.Show()
		} else {
			if hide != nil {
				hide.Stop()
			}
			if ui.moreRow == row {
				ui.moreRow, ui.hideMore = nil, nil
			}
			more.Hide()
		}
		if row.covered != on {
			row.covered = on
			row.Refresh()
		}
	}
	var rowIn, moreIn, menuOpen bool
	sync := func() {
		if hide != nil {
			hide.Stop()
		}
		if (rowIn || moreIn || menuOpen) && !row.disabled {
			showMore(true)
			return
		}
		// Small grace period so the pointer can travel from the row to the button.
		hide = time.AfterFunc(90*time.Millisecond, func() {
			fyne.Do(func() {
				if !rowIn && !moreIn && !menuOpen {
					showMore(false)
				}
			})
		})
	}
	row.onHover = func(in bool) { rowIn = in; sync() }
	more.onHover = func(in bool) { moreIn = in; sync() }
	// Anchor to the always-visible row: the hidden button may not have been laid out yet.
	show := func() {
		menuOpen = true
		showMore(true)
		if menu := open(row); menu != nil {
			menu.onClosed = func() { menuOpen = false; sync() }
		} else {
			menuOpen = false
			sync()
		}
	}
	more.onTap = show
	row.onMenu = show
	return container.NewStack(row, container.NewBorder(nil, nil, nil, padded(0, 0, 0, 4, container.NewCenter(more))))
}

// ---------------------------------------------------------------------------
// Projects: the folders 1loop works in. Removing one only forgets it in 1loop.

func (ui *desktopUI) ensureProject(path string) {
	if path == "" || ui.worktrees[path] != "" { // a worktree shows under its project
		return
	}
	for _, p := range ui.projects {
		if p == path {
			return
		}
	}
	ui.projects = append(ui.projects, path)
}

func (ui *desktopUI) selectProject(path string) {
	if ui.server != nil {
		ui.server.selectProject(path)
		return
	}
	if path == ui.cfg.Workspace {
		return
	}
	platform.Devf("ui", "project %s", path)
	ui.cfg.Workspace, ui.cfg.Scratch = path, ""
	if ui.worktreeMap()[path] == "" {
		ui.ensureTargetProject(path)
	}
	ui.current = nil
	ui.save()
	ui.startNew()
}

// chatsIn are the chats of a project of the target.
func (ui *desktopUI) chatsIn(path string) []*conversation {
	if ui.cfg.InScratch() && path == ui.cfg.Workspace {
		return ui.scratchChats()
	}
	var chats []*conversation
	for _, chat := range ui.chats {
		if chat.Config.Workspace == path && chat.Config.MachineID == ui.cfg.MachineID {
			chats = append(chats, chat)
		}
	}
	return chats
}

func (ui *desktopUI) renameProject(path string) {
	entry := widget.NewEntry()
	entry.SetText(filepath.Base(path))
	problem := widget.NewLabel("")
	problem.Wrapping = fyne.TextWrapWord
	var dialog *sheet
	apply := func() {
		if _, err := ui.changeProject("rename", remoteapi.ProjectChange{Path: path, Name: entry.Text}); err != nil {
			problem.SetText(err.Error())
			return
		}
		dialog.Hide()
	}
	entry.OnSubmitted = func(string) { apply() }
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	rename := newRow("Rename", nil, stylePrimary, apply)
	body := container.NewVBox(note("This also renames the project folder. Its files and subfolders are preserved."), entry, problem)
	dialog = ui.modal("Rename project", body, 480, nil, cancel, rename)
	ui.window.Canvas().Focus(entry)
}

// removeProject forgets a project of this computer or of an SSH machine,
// and its chats.
func (ui *desktopUI) removeProject(target projectTarget, path string) {
	machine := target.id // "" for this computer
	chats := 0
	for _, chat := range ui.chats {
		if chat.Config.Workspace == path && chat.Config.MachineID == machine {
			chats++
		}
	}
	text := fmt.Sprintf("“%s” will no longer be listed in 1loop.", targetProjectName(target, path))
	if chats > 0 {
		text += fmt.Sprintf(" Its %d chat(s) will be removed from 1loop.", chats)
	}
	text += " No files in the directory will be changed."
	ui.confirm("Remove project?", text, "Remove", func() {
		var kept []*conversation
		for _, chat := range ui.chats {
			if chat.Config.Workspace != path || chat.Config.MachineID != machine {
				kept = append(kept, chat)
			} else if chat.run != nil {
				chat.run.cancel()
			}
		}
		ui.chats = kept
		var projects []string
		for _, p := range ui.projectsOn(target) {
			if p != path {
				projects = append(projects, p)
			}
		}
		ui.setProjectsOn(target, projects)
		ui.keepProjectEnv(target, path, nil)
		if ui.server == nil && ui.cfg.MachineID == machine && ui.cfg.Workspace == path {
			next := ""
			if len(projects) > 0 {
				next = projects[0]
			}
			ui.cfg.Workspace = next
			ui.current = nil
			ui.startNew()
		}
		ui.save()
		ui.renderChats()
	})
}

func (ui *desktopUI) projectMenu(anchor fyne.CanvasObject) {
	if ui.server != nil {
		ui.server.projectMenu(anchor)
		return
	}
	var actions []menuAction
	for _, p := range ui.targetProjects() {
		p := p
		if ui.worktreeMap()[p] != "" {
			continue
		}
		var icon fyne.Resource = blankIcon
		if p == ui.cfg.Workspace {
			icon = iconCheck
		}
		actions = append(actions, menuAction{label: ui.projectName(p), icon: icon, group: p, run: func() { ui.selectProject(p) }})
		actions = append(actions, ui.worktreeChoices(p, ui.selectProject)...)
	}
	if ui.cfg.MachineID == "" { // a folder 1loop makes for the chat, on this computer
		var icon fyne.Resource = blankIcon
		if ui.cfg.InScratch() {
			icon = iconCheck
		}
		actions = append(actions, menuAction{label: thisComputerLabel, icon: icon, run: ui.chooseNoFolder})
	}
	add := "Add folder…"
	if ui.cfg.MachineID != "" {
		add = "New project…"
	}
	actions = append(actions, menuAction{label: add, icon: iconPlus, run: func() { ui.addProjectOn(ui.activeTarget()) }}) // the chip's target
	showMenu(ui.window, anchor, actions)
}

// ---------------------------------------------------------------------------
// Conversations: open, rename, delete.

func (ui *desktopUI) openChat(chat *conversation) {
	if chat == ui.current {
		return
	}
	if view := ui.viewOf(chat); view != ui { // on screen in another window: that one comes forward
		view.raise()
		return
	}
	ui.loadChat(chat, true)
}

// markRead clears a subchat's unread mark as the user opens it: its dot in
// the sidebar goes, and so does its count in the summary row. Kept for the
// next start.
func (ui *desktopUI) markRead(chat *conversation) {
	if chat.Subchat != nil && chat.Subchat.Unseen {
		chat.Subchat.Unseen = false
		ui.save()
	}
}

func (ui *desktopUI) reloadChat(chat *conversation) {
	ui.loadChat(chat, false)
}

func (ui *desktopUI) loadChat(chat *conversation, reuse bool) {
	prev := ui.current
	if reuse && prev != nil && prev != chat {
		ui.cacheCurrentChatView()
	}
	ui.cancelChatLoad()
	platform.Devf("ui", "open chat %q [%s]: %d items, running %v", chat.Title, chat.ID, len(chat.Items), chat.run != nil)
	defer platform.DevSlow("opening the chat", 30*time.Millisecond, time.Now())
	ui.finishEdit(false)
	ui.prefs.close()
	ui.clearSelection()
	ui.current = chat
	ui.activate()
	if chat.failed { // seen now
		chat.failed = false
		ui.syncTray()
	}
	ui.markRead(chat)
	ui.cfg = chat.Config
	ui.syncProjectTheme()
	ui.prompt.switchDraft(chat.ID)
	ui.scroll.rest() // what the wheel still owed the last chat
	ui.followTail = true
	ui.showPanel(chat)
	if reuse {
		ui.curtain.reveal() // another chat takes the page: not a reload of this one
	}
	// Stop any running imagegen ProgressBarInfinite before detaching views.
	for _, view := range ui.views {
		if preview, ok := view.(*generatedImagePreview); ok && preview.progress != nil {
			preview.progress.Stop()
		}
	}
	ui.transcript.Objects = nil
	ui.items.reset()
	ui.views, ui.copyRows = map[int]any{}, map[int]*fyne.Container{}
	ui.find.reset()
	if reuse && ui.restoreChatView(chat) {
		ui.finishChatLoad()
		return
	}
	if len(chat.Items) > chatLoadThreshold {
		ui.beginChatLoad(chat)
		return
	}
	ui.building = true
	for i := range chat.Items {
		ui.appendItem(chat, i)
	}
	// Measure off-screen rows in lightweight hidden mode first; only rows in
	// the final viewport build drawing objects when relayoutColumn brings them in.
	for _, obj := range ui.transcript.Objects {
		obj.Hide()
	}
	ui.building = false
	ui.finishChatLoad()
}

func (ui *desktopUI) finishChatLoad() {
	ui.transcript.Show()
	ui.showTranscript(true)
	ui.syncRun()
	ui.updateHeader()
	ui.renderChats()
	ui.showChatModel()
	ui.refreshContextUsage()
}

func (ui *desktopUI) renameChat(chat *conversation) {
	entry := widget.NewEntry()
	entry.SetText(chat.Title)
	var dialog *sheet
	apply := func() {
		ui.setChatTitle(chat, entry.Text)
		dialog.Hide()
	}
	entry.OnSubmitted = func(string) { apply() }
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	row := newRow("Rename", nil, stylePrimary, apply)
	dialog = ui.modal("Rename chat", entry, 420, nil, cancel, row)
	ui.window.Canvas().Focus(entry)
}

// setChatTitle gives chat a title (Rename, the phone, the agent's chats
// tool or the naming model), saved and shown in every window and on the
// paired phones. A blank title changes nothing; it returns the title kept.
func (ui *desktopUI) setChatTitle(chat *conversation, title string) string {
	if title = remoteapi.CleanChatTitle(title); title == "" {
		return ""
	}
	chat.Title = title
	ui.save()
	ui.updateHeader()
	ui.renderChats()
	return title
}

func (ui *desktopUI) deleteChat(chat *conversation) {
	text := fmt.Sprintf("“%s” will be permanently deleted from 1loop.", chat.Title)
	if chat.Config.Scratch != "" {
		text = fmt.Sprintf("“%s” and the folder 1loop made for it will be permanently deleted.", chat.Title)
	}
	text += agent.SubtreeNote(len(ui.subtreeOf(chat)))
	if len(ui.treeWorktrees(chat)) > 0 {
		ui.confirmDeleteSubchat(chat, text)
		return
	}
	ui.confirm("Delete chat?", text, "Delete", func() {
		ui.removeTree(chat)
	})
}

// removeTree deletes a chat and its subchats at every level, stopping
// those that run, and returns them all, the chat first.
func (ui *desktopUI) removeTree(chat *conversation) []*conversation {
	gone := append([]*conversation{chat}, ui.subtreeOf(chat)...)
	ui.removeChats(gone...)
	return gone
}

func (ui *desktopUI) removeChat(chat *conversation) {
	ui.removeChats(chat)
}

// removeChats deletes these chats alone: what is under them stays.
func (ui *desktopUI) removeChats(chats ...*conversation) {
	var kept []*conversation
	for _, conversationValue := range ui.chats {
		if !slices.Contains(chats, conversationValue) {
			kept = append(kept, conversationValue)
		}
	}
	ui.chats = kept
	for _, chat := range chats {
		if chat.run != nil {
			chat.run.cancel()
		}
		chat.queue, chat.steer = nil, nil
		chat.tasks.StopAll()
		agent.DropClaudeChat(chat.ID)
		ui.prompt.drafts.set(chat.ID, "")
		for _, view := range ui.allPanes() {
			if view.current == chat {
				view.current = nil
				view.startNew()
			}
		}
		chat.disposePanel()
		ui.removeScratch(chat)
	}
	ui.save()
	ui.renderChats()
}

// confirm asks before a destructive action.
func (ui *desktopUI) confirm(title, text, verb string, run func()) {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	row := newRow(verb, nil, stylePrimary, func() { dialog.Hide(); run() })
	row.danger = true
	dialog = ui.modal(title, label, 440, nil, cancel, row)
}

// renderChats redraws every target's projects and their chats, in every
// window's sidebar.
func (ui *desktopUI) renderChats() {
	ui.remote.chatsChanged()
	ui.syncTray()                        // a chat removed, or its run started or ended
	for _, view := range ui.allPanes() { // every pane of every window (panes.go)
		view.pruneChatViews(ui.chats)
		if view.server == nil && view.worktreeMap()[view.cfg.Workspace] == "" && !view.cfg.InScratch() {
			view.ensureTargetProject(view.cfg.Workspace)
		}
		if view != ui && view.header != nil {
			view.updateHeader() // a rename, from another window or pane
		}
	}
	for _, window := range ui.allWindows() {
		view := window.focused() // the sidebar shows the pane with the focus
		view.renderSidebar(view.sidebarGroups())
	}
}

// chatTexts are a chat's messages, what search reads: not tool output.
func chatTexts(items []agent.ChatItem) []string { return remoteapi.ChatTexts(items) }

// buildSidebar assembles the sidebar column.
func (ui *desktopUI) buildSidebar() fyne.CanvasObject {
	ui.connections = newRow("Settings", theme.SettingsIcon(), styleNav, ui.settings)
	ui.sideGlide = newGlideLayout()
	ui.projectList = container.New(ui.sideGlide)

	ui.brand = newBrandMark(false)
	collapse := newRow("", iconSidebar, styleWindow, ui.toggleSidebar)
	var brand fyne.CanvasObject = padded(10, 12, 0, 0, container.NewBorder(nil, nil, ui.spaceSwitch(ui.brand.object()), container.NewCenter(collapse)))
	if ui.chrome {
		brand = container.NewStack(newDragArea(ui.window), brand)
	}
	ui.sideMarker = canvas.NewRectangle(colAmber)
	ui.sideMarker.Hide()
	ui.sideLists = container.NewVBox(container.NewStack(container.NewWithoutLayout(ui.sideGlide.pill, ui.sideMarker), ui.projectList))
	lists := ui.sideLists
	divider := canvas.NewRectangle(colBorderSoft)
	divider.SetMinSize(fyne.NewSize(0, 1))
	// A new version shows above Settings until it is installed.
	ui.updateRow = newRow("", iconArrowTurn, styleNav, func() { ui.settings(); ui.prefs.show("Updates") })
	ui.updateRow.Hide()
	ui.usageRow = newRow("Usage", iconUsage, styleNav, ui.showUsage)
	bottom := container.NewVBox(divider, padded(6, 0, 0, 0, ui.updateRow), padded(0, 0, 0, 0, ui.usageRow), padded(0, 8, 0, 0, ui.connections))
	// Under the logo: the chats, or the settings' sections while they are open.
	scroll := newKineticVScroll(lists)
	ui.sideGlide.scroll = scroll
	ui.sideApp = container.NewBorder(ui.sideActions(), bottom, nil, nil, scroll)
	content := padded(0, 0, 12, 12, container.NewBorder(brand, nil, nil, nil, container.NewStack(ui.sideApp, ui.prefs.side)))
	return container.NewStack(blurBehind("sidebar", canvas.NewRectangle(colSidebar), &colSidebar), content)
}
