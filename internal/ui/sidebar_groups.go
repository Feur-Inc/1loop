// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"image/color"
	"path"
	"slices"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"

	"1loop/internal/agent"
	"1loop/internal/platform"
	registry "1loop/internal/settings"
)

// A project shows this many chats until "Show more" is pressed.
const groupChatLimit = 5

// sideChat is a chat as the sidebar lists it: this computer's, a machine's
// or a server's.
type sideChat struct {
	target   string // the server it is on, "" here: a moved chat has its ID on both
	id       string
	parent   string // a subchat's parent, "" for another chat
	ended    string // how a subchat's last turn ended: done, stopped or failed
	seen     bool   // the user opened it since that end: its dot is gone, as an unread marker
	title    string
	folder   string // its project, or a worktree of it
	scratch  bool   // in a folder 1loop made for it: listed under No folder
	running  bool
	waiting  bool   // its run waits on the user: an approval or a question
	queued   bool   // a subchat waiting in the server's memory queue (#649)
	status   string // its last wrap-up's recap, first sentence
	blocked  bool   // that wrap-up waits on the user
	selected bool
	open     func()
	window   func() // opens it in a new window (middle click), nil when it cannot have one
	menu     []menuAction
	text     func() []string // its messages, for search; nil when they are not at hand
	subchats []sideChat      // listed under it, whatever their folder, each with its own (nestSubchats)
	group    string          // the key of the group it is listed in (groupKey), once listed
}

// nestSubchats puts each subchat under its parent, wherever its folder is
// (its worktree, or a parent's scratch folder), as a tree: a subchat's own
// subchats go under it, down to agent.MaxSubchatDepth. One whose parent is
// not listed stays a chat of its own, and so does one of a loop of links.
func nestSubchats(chats []sideChat) []sideChat {
	listed := make(map[string]bool, len(chats))
	for _, chat := range chats {
		listed[chat.id] = true
	}
	children := map[string][]sideChat{}
	top := make([]sideChat, 0, len(chats))
	for _, chat := range chats {
		if chat.parent != "" && chat.parent != chat.id && listed[chat.parent] {
			children[chat.parent] = append(children[chat.parent], chat)
			continue
		}
		top = append(top, chat)
	}
	placed := make(map[string]bool, len(chats))
	var grow func(chat sideChat, depth int) sideChat
	grow = func(chat sideChat, depth int) sideChat {
		placed[chat.id] = true
		chat.subchats = nil
		for _, sub := range children[chat.id] {
			if !placed[sub.id] && depth < agent.MaxSubchatDepth {
				chat.subchats = append(chat.subchats, grow(sub, depth+1))
			}
		}
		return chat
	}
	for i := range top {
		top[i] = grow(top[i], 0)
	}
	for _, chat := range chats { // in no tree from the top: listed on its own
		if !placed[chat.id] {
			top = append(top, grow(chat, 0))
		}
	}
	return top
}

// openHere says whether the chat or a subchat under it is open.
func (chat sideChat) openHere() bool {
	return chat.selected || slices.ContainsFunc(chat.subchats, sideChat.openHere)
}

// workingHere says whether the chat or a subchat under it is at work.
func (chat sideChat) workingHere() bool {
	return chat.running || slices.ContainsFunc(chat.subchats, sideChat.workingHere)
}

// waitingHere says whether the chat or a subchat under it waits on the user.
func (chat sideChat) waitingHere() bool {
	return chat.waiting || slices.ContainsFunc(chat.subchats, sideChat.waitingHere)
}

// subchatState is a subchat's state as its dot in the sidebar shows it.
func (chat sideChat) subchatState() string {
	switch {
	case chat.waiting || chat.blocked && chat.running:
		return agent.SubchatWaiting
	case chat.running:
		return agent.SubchatWorking
	case chat.queued:
		return agent.SubchatQueued
	case chat.seen:
		return "" // read since it ended: no dot
	case chat.ended == agent.SubchatDone || chat.ended == agent.SubchatFailed:
		return chat.ended
	}
	return "" // idle: not started yet, or stopped
}

// projectGroup is a project of the sidebar and the chats under it. The
// group of no project ("") holds chats whose folder no project lists.
type projectGroup[T any] struct {
	project string
	chats   []T
}

// groupByProject puts each chat under its project, in the projects' order,
// keeping the chats' order. projectOf maps a worktree to its project.
func groupByProject[T any](projects []string, chats []T, folder func(T) string, projectOf func(string) string) []projectGroup[T] {
	groups := make([]projectGroup[T], len(projects))
	index := map[string]int{}
	for i, project := range projects {
		groups[i].project = project
		index[project] = i
	}
	var other []T
	for _, chat := range chats {
		if i, ok := index[projectOf(folder(chat))]; ok {
			groups[i].chats = append(groups[i].chats, chat)
		} else {
			other = append(other, chat)
		}
	}
	if len(other) > 0 {
		groups = append(groups, projectGroup[T]{chats: other})
	}
	return groups
}

// renderSidebar lists every target's projects as groups that fold, each
// with its own chats (#359): this computer's chats with no folder first,
// then this computer's projects, each SSH machine's and the server's.
func (ui *desktopUI) renderSidebar(groups []targetGroup) {
	ui.projectList.Objects = ui.projectList.Objects[:0]
	ui.sideGlide.begin()
	ui.sideRowsNext = make(map[string]*sideRow, len(ui.sideRows))
	var all, scratch, pinned []sideChat
	for i := range groups {
		target := groups[i].target
		groups[i].projects = slices.Clone(groups[i].projects) // ui.projects keeps its own order
		sortByRank(groups[i].projects, func(project string) string { return projectKey(target, project) }, ui.sideRank)
		listed := groups[i].listed()
		for j := range groups[i].chats {
			groups[i].chats[j].group = groups[i].keyOf(listed, groups[i].chats[j])
		}
		all = append(all, groups[i].chats...)
		groups[i].chats = nestSubchats(groups[i].chats)
		sortByRank(groups[i].chats, func(chat sideChat) string { return chatKey(chat.target, chat.id) }, ui.sideRank)
		groups[i].chats = slices.DeleteFunc(groups[i].chats, func(chat sideChat) bool {
			switch {
			case ui.isPinned(chatKey(chat.target, chat.id)):
				pinned = append(pinned, chat)
			case chat.scratch:
				scratch = append(scratch, chat)
			default:
				return false
			}
			return true
		})
	}
	ui.sideChats = all
	ui.sideOrder = ui.sideOrder[:0]
	pinnedShown := ui.addPinned(groups, pinned)
	showScratch := len(scratch) > 0 || ui.server == nil && ui.cfg.MachineID == "" && ui.cfg.InScratch()
	hasUnpinned := showScratch
	if !hasUnpinned {
		for _, group := range groups {
			for _, chats := range groupByProject(group.listed(), group.chats, func(chat sideChat) string { return chat.folder }, group.projectOf) {
				if !ui.isPinned("project:" + groupKey(group.target, chats.project)) {
					hasUnpinned = true
					break
				}
			}
			if hasUnpinned {
				break
			}
		}
	}
	if !pinnedShown || hasUnpinned {
		ui.addSide("projects:header", ui.reuseObject("projects:header", func() fyne.CanvasObject { return sectionHeader("Projects", nil) }))
	}
	if showScratch {
		ui.addScratchGroup(scratch)
	}
	ui.sideOrder = append(ui.sideOrder, scratch...)
	for _, group := range groups {
		ui.addTargetGroup(group, func(rowKey string) bool { return !ui.isPinned(rowKey) })
	}
	ui.sideRows, ui.sideRowsNext = ui.sideRowsNext, nil
	var waiting []*tapRow
	for _, kept := range ui.sideRows {
		if kept.row != nil && kept.row.waiting {
			waiting = append(waiting, kept.row)
		}
	}
	ui.sideGlide.waiting.shown = ui.sidebarShown
	ui.sideGlide.waiting.follow(waiting)
	ui.sideGlide.end(ui.projectList)
	if ui.sideLists != nil {
		// The groups changed height: the column is laid out again, and its
		// scroll learns its new height. Not Refresh, which refreshed every
		// row of the sidebar, changed or not (#475).
		if scroll := ui.sideGlide.scroll; scroll != nil {
			refit(scroll, ui.sideLists)
		} else {
			ui.sideLists.Refresh()
		}
	}
}

// sidebarShown says whether the sidebar is unfolded, with the chats in it.
func (ui *desktopUI) sidebarShown() bool {
	if ui.root != nil && (!ui.root.Visible() || !ui.root.Objects[0].Visible()) {
		return false
	}
	return ui.sideApp == nil || ui.sideApp.Visible()
}

// refit lays out a scroll's content again and has the scroll take its new
// height, without refreshing every object in it as Scroll.Refresh does:
// the scroll's renderer sizes the content and the bars again, and the
// offset is kept within the content.
func refit(scroll *kineticScroll, content *fyne.Container) {
	relayout(content) // at the same height Resize would not
	scroll.Base.Refresh()
	if end := fyne.Max(0, content.MinSize().Height-scroll.Size().Height); scroll.Offset.Y > end {
		scroll.ScrollToOffset(fyne.NewPos(scroll.Offset.X, end))
	}
}

// addPinned lists the pinned section above the projects (#283): the pinned
// projects with their chats, and the pinned chats out of their projects, in
// the order the user gave them. Reports whether any pinned item was shown.
func (ui *desktopUI) addPinned(groups []targetGroup, chats []sideChat) bool {
	if len(ui.pinned) == 0 {
		return false
	}
	start := len(ui.projectList.Objects)
	for _, key := range ui.pinned {
		if isProjectKey(key) {
			for _, group := range groups {
				ui.addTargetGroup(group, func(rowKey string) bool { return rowKey == key })
			}
			continue
		}
		for _, chat := range chats {
			if chatKey(chat.target, chat.id) == key {
				ui.sideOrder = append(ui.sideOrder, chat)
				ui.addChatRow(chat, "", false, slices.Clone(ui.pinned))
			}
		}
	}
	if len(ui.projectList.Objects) == start {
		return false
	}
	header := ui.reuseObject("pinned:header", func() fyne.CanvasObject { return sectionHeader("Pinned", nil) })
	ui.sideGlide.key(header, "pinned:header")
	ui.projectList.Objects = append(ui.projectList.Objects[:start], append([]fyne.CanvasObject{header}, ui.projectList.Objects[start:]...)...)
	return true
}

// offlineMark is what a project shows, in place of its branch, while
// its target cannot be reached: down, out of the network or refusing the
// sign-in. Short, for a narrow sidebar.
const offlineMark = "offline"

// addTargetGroup lists a target's projects, each with its chats, then its
// chats of no listed project. shown picks the projects by row key, so the
// pinned section can list its own (#283). A project of another target than this
// computer shows the target's icon after its name, and offlineMark
// while the target does not answer.
func (ui *desktopUI) addTargetGroup(group targetGroup, shown func(rowKey string) bool) {
	target := group.target
	open := func(folder string) { ui.openProjectOn(target, folder) }
	opened := ""
	if group.active {
		opened = ui.projectOf(ui.cfg.Workspace)
	}
	for _, chats := range groupByProject(group.listed(), group.chats, func(chat sideChat) string { return chat.folder }, group.projectOf) {
		p := chats.project
		key := groupKey(target, p)
		if !shown("project:" + key) {
			continue
		}
		ui.sideOrder = append(ui.sideOrder, chats.chats...)
		folded := ui.foldedProjects[key]
		name := "Other chats"
		if p != "" {
			name = targetProjectName(target, p)
		}
		icon := iconChevron
		if folded {
			icon = iconChevronRight
		}
		header := newRow(name, icon, styleNav, func() { ui.foldProject(key, !folded) })
		header.accent = true
		header.truncate = true
		header.mark = target.mark(ui.home)
		if p != "" {
			ui.dragRow(header, "project:"+key, ui.projectSiblings(group, "project:"+key))
		}
		header.selected = group.active && p != "" && p == ui.cfg.Workspace && ui.current == nil
		if group.reach.state == reachOffline {
			header.trailing = offlineMark
		} else if state := ui.repoStateOn(target, p); p != "" && state != nil && state.repo != nil {
			header.trailing = state.repo.Current // the branch of the project's folder
		}
		if folded && groupRunning(chats.chats) {
			header.working = true // a hidden chat is at work
			header.waiting = slices.ContainsFunc(chats.chats, sideChat.waitingHere)
		}
		if p == "" {
			ui.addSide("project:"+key, ui.reuseRow("project:"+key, header, nil, nil))
		} else {
			ui.addSide("project:"+key, ui.reuseRow("project:"+key, header, nil, func(anchor fyne.CanvasObject) *sheet {
				actions := []menuAction{{label: "New chat in " + name, icon: iconPlus, run: func() {
					open(p)
					if group.active {
						ui.startNew() // the project may be open already, with a chat on screen
					}
				}}}
				actions = append(actions, ui.orderActions("project:"+key, ui.siblingProjects(group))...)
				return showMenu(ui.window, anchor, append(actions, ui.projectActionsOn(group, p)...))
			}))
		}
		if folded {
			continue
		}
		if !group.known { // a server that has not answered: its chats are not at hand
			placeholder := "Connecting…"
			if group.reach.state == reachOffline {
				placeholder = "Chats show once it's back"
			}
			// Cut short rather than widen the sidebar when it is narrow.
			ui.addSide("empty:"+key, ui.reuseObject("empty:"+key+":"+placeholder, func() fyne.CanvasObject {
				return padded(4, 4, 38, 0, newFitLabel(placeholder, 13, colFaint))
			}))
			continue
		}
		ui.addGroupChats(key, p, chats.chats)
		if p != "" && p == opened { // its worktrees, after its chats
			rows, keys := ui.worktreeRows(p, open)
			for i, object := range rows {
				ui.addSide("worktree:"+key+":"+keys[i], object)
			}
			ui.loadRepo(p, true, 20*time.Second)
		}
	}
}

// addSide adds a sidebar entry under its key: the same chat or project
// keeps its key from one rendering to the next, so it glides to its new
// place instead of jumping there.
// sideRow is a sidebar row kept from one rendering to the next: the
// widget, its renderer and its icons are made once, and a rendering only
// changes what changed (#475).
type sideRow struct {
	row    *tapRow                               // nil for an entry that is not a row (reuseObject)
	object fyne.CanvasObject                     // the row as listed (withMore, padded)
	menu   func(anchor fyne.CanvasObject) *sheet // the ⋯ menu of the latest rendering
	inks   rowInks                               // the colours it was last drawn in
}

// rowInks are the theme's colours a sidebar row is drawn in. A change of
// theme redraws the rows on screen; a kept row that was not (another
// pane's sidebar) is refreshed when it is listed again.
type rowInks [7]color.NRGBA

func currentRowInks() rowInks {
	return rowInks{colText, colTextSoft, colMuted, colFaint, colHover, colSelected, colAmber}
}

// reuseRow lists fresh, a row just described, as key: the row of that key
// from the last rendering takes fresh's content and is listed in its stead,
// refreshed only when something shows differently. menu, when given, is the
// row's ⋯ (withMore); wrap places the row in the list.
func (ui *desktopUI) reuseRow(key string, fresh *tapRow, wrap func(fyne.CanvasObject) fyne.CanvasObject, menu func(anchor fyne.CanvasObject) *sheet) fyne.CanvasObject {
	if menu != nil { // what withMore gives a row: kept rows take it from the fresh one (#726)
		fresh.endInset, fresh.tips = moreButtonInset(), ui.tips
	}
	if kept := ui.sideRows[key]; kept != nil && kept.row != nil && (kept.menu == nil) == (menu == nil) && kept.row.style == fresh.style {
		row := kept.row
		changed := row.text != fresh.text || row.icon != fresh.icon || row.selected != fresh.selected ||
			row.accent != fresh.accent || row.truncate != fresh.truncate || row.trailing != fresh.trailing ||
			row.detail != fresh.detail || row.badge != fresh.badge || row.mark != fresh.mark || row.markText != fresh.markText ||
			row.working != fresh.working || row.waiting != fresh.waiting ||
			row.ink != fresh.ink || row.size != fresh.size || row.endInset != fresh.endInset ||
			kept.inks != currentRowInks()
		row.text, row.icon, row.selected, row.accent, row.truncate = fresh.text, fresh.icon, fresh.selected, fresh.accent, fresh.truncate
		row.trailing, row.detail, row.badge, row.mark, row.markText = fresh.trailing, fresh.detail, fresh.badge, fresh.mark, fresh.markText
		row.working, row.waiting = fresh.working, fresh.waiting
		row.ink, row.size, row.endInset, row.tips = fresh.ink, fresh.size, fresh.endInset, fresh.tips
		row.onTap, row.onMiddle = fresh.onTap, fresh.onMiddle
		row.onDrag, row.onDrop = fresh.onDrag, fresh.onDrop
		kept.menu, kept.inks = menu, currentRowInks()
		ui.sideRowsNext[key] = kept
		if changed {
			row.Refresh()
		}
		return kept.object
	}
	kept := &sideRow{row: fresh, menu: menu, inks: currentRowInks()}
	var object fyne.CanvasObject = fresh
	if menu != nil {
		object = ui.withMore(fresh, func(anchor fyne.CanvasObject) *sheet { return kept.menu(anchor) })
	}
	if wrap != nil {
		object = wrap(object)
	}
	kept.object = object
	if ui.sideRowsNext != nil {
		ui.sideRowsNext[key] = kept
	}
	return object
}

// reuseObject lists the entry of that key from the last rendering, or the
// one make builds: for entries that only show what their key says (a
// placeholder's text).
func (ui *desktopUI) reuseObject(key string, make func() fyne.CanvasObject) fyne.CanvasObject {
	kept := ui.sideRows[key]
	if kept == nil || kept.row != nil {
		kept = &sideRow{object: make()}
	}
	if ui.sideRowsNext != nil {
		ui.sideRowsNext[key] = kept
	}
	return kept.object
}

func (ui *desktopUI) addSide(key string, object fyne.CanvasObject) {
	if !ui.sideGlide.key(object, key) {
		platform.Devf("ui", "sidebar: %s is listed twice, one of its rows is not drawn (#600)", key)
	}
	ui.projectList.Objects = append(ui.projectList.Objects, object)
}

// scratchGroup is the No folder group's key in foldedProjects and
// allChatsShown, which no folder path can be.
const scratchGroup = ":scratch"

// addScratchGroup lists the chats with no folder of the user's first:
// selecting the group starts one.
func (ui *desktopUI) addScratchGroup(chats []sideChat) {
	folded := ui.foldedProjects[scratchGroup]
	icon := iconChevron
	if folded {
		icon = iconChevronRight
	}
	header := newRow(thisComputerLabel, icon, styleNav, func() { ui.foldProject(scratchGroup, !folded) })
	header.mark = theme.ComputerIcon()
	header.accent = true
	header.selected = ui.cfg.InScratch() && ui.current == nil
	if folded && groupRunning(chats) {
		header.working = true
		header.waiting = slices.ContainsFunc(chats, sideChat.waitingHere)
	}
	ui.addSide("project:"+scratchGroup, ui.reuseRow("project:"+scratchGroup, header, nil, func(anchor fyne.CanvasObject) *sheet {
		return showMenu(ui.window, anchor, []menuAction{{label: "New chat with no folder", icon: iconPlus, run: ui.chooseNoFolder}})
	}))
	if !folded {
		ui.addGroupChats(scratchGroup, scratchGroup, chats)
	}
}

// addGroupChats lists a project's chats under it, the first few unless it
// was unfolded in full or the open chat is further down. key is the
// group's (groupKey).
func (ui *desktopUI) addGroupChats(key, project string, chats []sideChat) {
	if len(chats) == 0 {
		ui.addSide("empty:"+key, ui.reuseObject("empty:"+key, func() fyne.CanvasObject {
			return padded(4, 4, 38, 0, textLine("No chats yet", 13, colFaint))
		}))
		return
	}
	siblings := ui.unpinnedChatKeys(chats)
	shown := chats
	if !ui.allChatsShown[key] && len(chats) > groupChatLimit {
		shown = chats[:groupChatLimit]
		for _, chat := range chats[groupChatLimit:] {
			if chat.openHere() {
				shown = chats
			}
		}
	}
	for _, chat := range shown {
		ui.addChatRow(chat, project, true, siblings)
	}
	if len(chats) > groupChatLimit {
		label := fmt.Sprintf("Show %d more", len(chats)-len(shown))
		if len(shown) == len(chats) {
			label = "Show less"
		}
		more := newRow(label, nil, styleNav, func() {
			ui.allChatsShown[key] = len(shown) < len(chats)
			ui.renderChats()
		})
		more.ink = colFaint
		more.size = 13
		ui.addSide("more:"+key, ui.reuseRow("more:"+key, more, sidebarIndent, nil))
	}
}

// addChatRow lists a chat as a row: under its project when indent is set,
// or out of one in the pinned section. siblings are the keys of its
// project's unpinned chats, which its move actions go among (orderActions).
func (ui *desktopUI) addChatRow(chat sideChat, project string, indent bool, siblings []string) {
	row := newRow(chat.title, nil, styleNav, chat.open)
	row.accent = true
	row.truncate = true
	row.selected = chat.selected
	row.onMiddle = chat.window
	if chat.folder != project && project != "" && !chat.scratch {
		row.trailing = path.Base(ui.worktreeLabel(chat.folder)) // a worktree's chat: its branch's last part, short
	}
	row.working, row.waiting = chat.running, chat.waiting
	if !chat.running {
		row.detail = chat.status
		if chat.blocked {
			row.badge = iconWaiting // its wrap-up waits on the user
		}
	}
	if nested, _ := nestedCount(chat.subchats); nested > 0 {
		row.mark, row.markText = iconBranch, strconv.Itoa(nested)
	}
	ui.dragRow(row, chatKey(chat.target, chat.id), siblings)
	var wrap func(fyne.CanvasObject) fyne.CanvasObject
	if indent {
		wrap = sidebarIndent
	}
	ui.addSide(chatKey(chat.target, chat.id), ui.reuseRow(chatKey(chat.target, chat.id), row, wrap, func(anchor fyne.CanvasObject) *sheet {
		return showMenu(ui.window, anchor, append(slices.Clip(chat.menu), ui.orderActions(chatKey(chat.target, chat.id), siblings)...))
	}))
	ui.addSubchatTree(chat)
}

// A chat with more than this many subchats, all levels counted, lists one
// summary row under it in place of its tree until that row is clicked
// (#426), as Claude Code does.
const subchatsFolded = 3

// nestedCount counts subchats at every level, and how many of them failed.
func nestedCount(subs []sideChat) (total, failed int) {
	for _, sub := range subs {
		total++
		if sub.subchatState() == agent.SubchatFailed {
			failed++
		}
		deeper, deeperFailed := nestedCount(sub.subchats)
		total += deeper
		failed += deeperFailed
	}
	return total, failed
}

// nestedSummary is the text of the row that stands for a chat's subchats.
func nestedSummary(total, failed int) string {
	text := fmt.Sprintf("%d nested sessions", total)
	if failed > 0 {
		text += fmt.Sprintf(" · %d failed", failed)
	}
	return text
}

// addSubchatTree lists a chat's subchats under its row: the tree when they
// are few; when they are many, a muted summary row the line bends into,
// which unfolds the tree under it when clicked and folds it again. Until
// the user clicks it, the tree is unfolded only while one of them is open.
func (ui *desktopUI) addSubchatTree(chat sideChat) {
	total, failed := nestedCount(chat.subchats)
	if total <= subchatsFolded {
		ui.addSubchatRows(chat.subchats, 1, trunkNone)
		return
	}
	shown, chosen := ui.subchatsShown[chat.id]
	if !chosen {
		shown = slices.ContainsFunc(chat.subchats, sideChat.openHere)
	}
	trunk := trunkLast // folded: the line ends on the summary
	if shown {
		trunk = trunkThrough
	}
	summary := newRow(nestedSummary(total, failed), nil, styleNav, func() {
		if ui.subchatsShown == nil {
			ui.subchatsShown = map[string]bool{}
		}
		ui.subchatsShown[chat.id] = !shown
		ui.renderChats()
	})
	summary.ink, summary.size, summary.truncate = colMuted, 13, true
	summary.tips = ui.tips               // the whole text while hovered, when cut short
	summary.endInset = moreButtonInset() // its warning in line with the dots of the rows with a ⋯
	if failed > 0 {
		summary.badge = iconWarning
	}
	summary.waiting = !shown && slices.ContainsFunc(chat.subchats, sideChat.waitingHere)
	ui.addSide("nested:"+chat.id, ui.reuseRow(fmt.Sprintf("nested:%s/%d", chat.id, trunk), summary, subchatPlace(1, trunk), nil))
	if shown {
		ui.addSubchatRows(chat.subchats, 1, trunkNone)
	}
}

// addSubchatRows lists subchats under their parent's row as a tree, as
// Claude Code does: plain text, each level one step further in, a line down
// the left of the first level that bends into its last subchat, the outline
// of a chat at work and the other states' dot at the right. trunk is what that line does beside rows under
// the first level.
func (ui *desktopUI) addSubchatRows(subs []sideChat, depth int, trunk treeTrunk) {
	for i, sub := range subs {
		sub := sub
		own := trunk // a deeper row: the line of its first-level ancestor
		if depth == 1 {
			own = trunkThrough
			if i == len(subs)-1 {
				own = trunkLast
			}
		}
		subRow := newRow(sub.title, nil, styleNav, sub.open)
		subRow.accent, subRow.truncate, subRow.selected = true, true, sub.selected
		subRow.onMiddle = sub.window
		subRow.size = 13
		subRow.badge = subchatBadge(sub.subchatState())
		subRow.working, subRow.waiting = sub.subchatState() == agent.SubchatWorking, sub.waiting
		// Its own key for reuse, its guide's depth and line in it: a row
		// moved in the tree is made again with the guide of its new place.
		ui.addSide(chatKey(sub.target, sub.id), ui.reuseRow(fmt.Sprintf("sub:%s/%d/%d", chatKey(sub.target, sub.id), depth, own), subRow, subchatPlace(depth, own), func(anchor fyne.CanvasObject) *sheet {
			return showMenu(ui.window, anchor, sub.menu)
		}))
		below := own // under it, the line runs on only if more subchats follow
		if own == trunkLast {
			below = trunkNone
		}
		ui.addSubchatRows(sub.subchats, depth+1, below)
	}
}

// sidebarIndent places a chat's entry under its project's name.
func sidebarIndent(object fyne.CanvasObject) fyne.CanvasObject { return padded(0, 0, 28, 0, object) }

// subchatPlace places a subchat's entry under its parent, after the tree's
// guide of its depth and line.
func subchatPlace(depth int, trunk treeTrunk) func(fyne.CanvasObject) fyne.CanvasObject {
	return func(object fyne.CanvasObject) fyne.CanvasObject {
		return sidebarIndent(container.NewBorder(nil, nil, newSubchatGuide(depth, trunk), nil, object))
	}
}

func groupRunning(chats []sideChat) bool {
	return slices.ContainsFunc(chats, sideChat.workingHere)
}

// foldProject folds or unfolds a project's group, kept for the next start.
func (ui *desktopUI) foldProject(project string, folded bool) {
	if folded {
		ui.foldedProjects[project] = true
	} else {
		delete(ui.foldedProjects, project)
	}
	ui.save()
	ui.renderChats()
}

// sideActions is the labelled block at the top of the sidebar.
func (ui *desktopUI) sideActions() fyne.CanvasObject {
	// They act on the pane with the focus, in a split window (panes.go).
	ui.newChat = newRow("New chat", iconPlus, styleNav, func() { ui.focused().startNew() })
	ui.newChat.trailing = ui.shortcutLabel(registry.ShortcutNewChat)
	ui.searchRow = newRow("Search", iconSearch, styleNav, func() { ui.focused().search() })
	ui.searchRow.trailing = ui.shortcutLabel(registry.ShortcutSearch)
	add := newRow("Add project", iconFolderAdd, styleNav, func() { ui.focused().addProject() })
	add.trailing = ui.shortcutLabel(registry.ShortcutNewProject)
	return container.New(layout.NewCustomPaddedVBoxLayout(1), ui.newChat, ui.searchRow, add)
}
