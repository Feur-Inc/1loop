// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"fmt"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/remoteapi"
)

// A project's chats can be put in folders of a name and a colour, listed
// under the project above its other chats, and sorted by their last use,
// their title or their age (remoteapi/chat_folders.go). A chat goes in a
// folder with its menu, or dragged there; the project's menu makes folders
// and chooses the sort. This computer's and the SSH machines' projects have
// theirs here (desktopApp.chatFolders), a server's on the server.

// folderHues are the folder colours, on a dark background and on a light one.
var folderHues = map[string][2]color.NRGBA{
	"blue":   {{0x5f, 0xa8, 0xf5, 0xff}, {0x24, 0x70, 0xc8, 0xff}},
	"green":  {{0x62, 0xbf, 0x7c, 0xff}, {0x2b, 0x86, 0x49, 0xff}},
	"orange": {{0xf0, 0x94, 0x4d, 0xff}, {0xc2, 0x63, 0x15, 0xff}},
	"purple": {{0xa9, 0x8b, 0xf5, 0xff}, {0x78, 0x52, 0xd6, 0xff}},
	"red":    {{0xf0, 0x71, 0x67, 0xff}, {0xcc, 0x43, 0x38, 0xff}},
	"yellow": {{0xe3, 0xbd, 0x4a, 0xff}, {0x9c, 0x75, 0x00, 0xff}},
	"pink":   {{0xee, 0x82, 0xb8, 0xff}, {0xc4, 0x3f, 0x85, 0xff}},
	"gray":   {{0x9a, 0xa0, 0xa8, 0xff}, {0x6b, 0x72, 0x80, 0xff}},
}

// folderHue is a folder's colour in the theme shown; one this version does
// not know is grey.
func folderHue(name string) color.NRGBA {
	hues, ok := folderHues[name]
	if !ok {
		hues = folderHues["gray"]
	}
	if int(colSidebar.R)+int(colSidebar.G)+int(colSidebar.B) > 3*0x80 {
		return hues[1]
	}
	return hues[0]
}

// folderKey is a folder's key in the sidebar's rows and folds. A project
// copied to another device has the same folders there: each is its own.
func folderKey(target projectTarget, id string) string {
	if target.kind == targetServer {
		return "folder:" + target.id + "|" + id
	}
	return "folder:" + id
}

// chatIndent is how far in a project's chats are listed: under its name. A
// folder's are no further in, to leave their titles the room: a line of the
// folder's colour runs down from its icon beside them.
const chatIndent = 28

// rowPlace is where in the sidebar's width an entry is listed.
type rowPlace struct {
	indent float32
	rail   color.NRGBA // the line of the folder it is in, none when clear
}

func (place rowPlace) wrap(object fyne.CanvasObject) fyne.CanvasObject {
	if place.indent == 0 {
		return object
	}
	object = padded(0, 0, place.indent, 0, object)
	if place.rail.A == 0 {
		return object
	}
	return container.NewStack(container.New(railLayout{}, canvas.NewRectangle(place.rail)), object)
}

// railInk is the colour of a folder's line: its own, softened. It is opaque,
// so that the rows' pieces of the line overlap unseen (railLayout).
func railInk(name string) color.NRGBA {
	ink := mix(colSidebar, folderHue(name), 0.6)
	ink.A = 0xff
	return ink
}

// railLayout runs a folder's line under the middle of its icon, over the gap
// to the next row and a little into it: a row need not start on a whole
// pixel, and pieces that only touched left one empty between them.
type railLayout struct{}

func (railLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.Size{} }

func (railLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, line := range objects {
		line.Move(fyne.NewPos(18, 0))
		line.Resize(fyne.NewSize(2, size.Height+2))
	}
}

// chatList is how a list of the sidebar shows its chats.
type chatList struct {
	place  rowPlace
	sorted bool                             // by title or age: the user cannot move them
	more   func(chat sideChat) []menuAction // the chats' menu entries for their folder, nil without folders
}

// bookKey is a project's key where its folders are kept: on a server, the
// server's own key for it.
func (group targetGroup) bookKey(project string) string {
	if group.target.kind == targetServer {
		return remoteapi.ProjectKey(project)
	}
	return projectKey(group.target, project)
}

// folderOf is the folder of a chat of a project, "" for none.
func (group targetGroup) folderOf(project, chat string) string {
	if group.folders == nil {
		return ""
	}
	id := group.folders.Filed[remoteapi.ChatKey(chat)]
	folder, _ := group.folders.In(group.bookKey(project), id)
	return folder.ID
}

// startFolder is the chat folder the start screen's chat goes in, one of the
// project's; none (ID "") while a chat is open.
func (ui *desktopUI) startFolder() remoteapi.ChatFolder {
	if ui.newIn == "" || ui.current != nil {
		return remoteapi.ChatFolder{}
	}
	group := targetGroup{target: ui.activeTarget(), folders: &ui.chatFolders}
	if ui.server != nil {
		group.folders = ui.serverFolders(ui.server)
	}
	if group.folders == nil {
		return remoteapi.ChatFolder{}
	}
	folder, _ := group.folders.In(group.bookKey(ui.projectOf(ui.cfg.Workspace)), ui.newIn)
	return folder
}

// serverFolders are the folders the sidebar shows of the server a window
// works on: until its connection has answered, those its link last read
// (serverGroup), or a chat started in one meanwhile went in none.
func (ui *desktopUI) serverFolders(remote *remoteDesktop) *remoteapi.ChatFolders {
	if !remote.live.answered && remote.folders == nil {
		if link := ui.linkTo(remote.client.address.URL); link != nil && link.answered {
			return link.listing.folders
		}
	}
	return remote.folders
}

// startFolderChanged names the start screen's folder again: it may be
// renamed, or gone.
func (ui *desktopUI) startFolderChanged() {
	if ui.newIn != "" {
		ui.updateHeader()
	}
}

// startInFolder shows the start screen for a chat of a project that goes in
// one of its folders, unfolded to show it there.
func (ui *desktopUI) startInFolder(target projectTarget, project, folder string) {
	if ui.foldedProjects[folderKey(target, folder)] {
		ui.foldProject(folderKey(target, folder), false)
	}
	if target.kind == targetSSH && (ui.server != nil || ui.cfg.MachineID != target.id) {
		ui.useMachineOn(target.id, project, folder) // once connected
		return
	}
	ui.openProjectThen(target, project, func() { ui.startNewIn(folder) })
}

// rootFolder is the folder a chat shows in: its own, or for a subchat, the
// one of the chat at the top of its tree.
func (group targetGroup) rootFolder(byID map[string]sideChat, chat sideChat) string {
	for range len(byID) {
		parent, ok := byID[chat.parent]
		if chat.parent == "" || !ok {
			break
		}
		chat = parent
	}
	return group.folderOf(group.projectOf(chat.folder), chat.id)
}

// folderChats is a folder of a project with its chats.
type folderChats struct {
	remoteapi.ChatFolder
	chats []sideChat
}

// inFolders sorts a project's chats as the user chose and splits them: those
// of each folder, then those in none.
func (group targetGroup) inFolders(project string, chats []sideChat) (filed []folderChats, loose []sideChat, sort string) {
	if group.folders == nil || project == "" {
		return nil, chats, remoteapi.SortRecent
	}
	key := group.bookKey(project)
	sort = group.folders.SortOf(key)
	switch sort {
	case remoteapi.SortName:
		slices.SortStableFunc(chats, func(a, b sideChat) int { return remoteapi.CompareTitles(a.title, b.title) })
	case remoteapi.SortCreated:
		slices.SortStableFunc(chats, func(a, b sideChat) int { return a.age - b.age })
	default:
		sort = remoteapi.SortRecent
	}
	index := map[string]int{}
	for i, folder := range group.folders.Of(key) {
		index[folder.ID] = i
		filed = append(filed, folderChats{ChatFolder: folder})
	}
	for _, chat := range chats {
		if i, ok := index[group.folders.Filed[remoteapi.ChatKey(chat.id)]]; ok {
			filed[i].chats = append(filed[i].chats, chat)
		} else {
			loose = append(loose, chat)
		}
	}
	return filed, loose, sort
}

// addFolders lists a project's folders, each with its chats, then the chats
// in none, and notes where each is for a chat dragged between them. header
// is the project's row.
func (ui *desktopUI) addFolders(group targetGroup, project string, header fyne.CanvasObject, filed []folderChats, loose []sideChat, sort string) {
	key := groupKey(group.target, project)
	list := chatList{place: rowPlace{indent: chatIndent}, sorted: sort != remoteapi.SortRecent}
	if group.folders != nil && project != "" {
		list.more = func(chat sideChat) []menuAction { return ui.fileActions(group, project, chat) }
	}
	if len(filed) == 0 {
		ui.addGroupChats(key, project, loose, list)
		return
	}
	var zones []*folderZone
	var siblings []string
	for _, folder := range filed {
		siblings = append(siblings, folderKey(group.target, folder.ID))
	}
	for _, folder := range filed {
		row := ui.addFolderRow(group, project, folder, siblings)
		if !ui.foldedProjects[folderKey(group.target, folder.ID)] {
			inside := list
			inside.place.rail = railInk(folder.Color)
			ui.addGroupChats(folderKey(group.target, folder.ID), project, folder.chats, inside)
		}
		zones = append(zones, &folderZone{target: group.target, folder: folder.ID, hue: folderHue(folder.Color), row: row,
			last: ui.projectList.Objects[len(ui.projectList.Objects)-1], chats: ui.unpinnedChatKeys(folder.chats), sorted: list.sorted})
	}
	zones = append(zones, &folderZone{target: group.target, hue: colAmber, row: header, last: header, chats: ui.unpinnedChatKeys(loose), sorted: list.sorted})
	if len(loose) > 0 {
		ui.addGroupChats(key, project, loose, list)
	}
	for _, zone := range zones {
		for _, chat := range zone.chats {
			ui.sideZones[chat] = zones
		}
	}
}

// addFolderRow lists a folder's own row: a click folds it.
func (ui *desktopUI) addFolderRow(group targetGroup, project string, folder folderChats, siblings []string) fyne.CanvasObject {
	key := folderKey(group.target, folder.ID)
	folded := ui.foldedProjects[key]
	icon := iconFolderOpen
	if folded {
		icon = iconFolder
	}
	row := newRow(folder.Name, icon, styleNav, func() { ui.foldProject(key, !folded) })
	row.accent, row.truncate, row.iconInk = true, true, folderHue(folder.Color)
	row.selected = group.active && ui.startFolder().ID == folder.ID
	if folded && len(folder.chats) > 0 { // unfolded, they show
		row.trailing, row.steady = strconv.Itoa(len(folder.chats)), true
	}
	if folded && groupRunning(folder.chats) {
		row.badge = iconDot // a hidden chat is at work
	}
	ui.dragRow(row, key, siblings)
	ui.sideFolders[key] = group.target
	object := ui.reuseRow(key, row, nil, func(anchor fyne.CanvasObject) *sheet {
		return showMenu(ui.window, anchor, ui.folderActions(group, project, folder, siblings))
	})
	ui.addSide(key, object)
	return object
}

// folderActions are a folder's menu.
func (ui *desktopUI) folderActions(group targetGroup, project string, folder folderChats, siblings []string) []menuAction {
	change := func(change remoteapi.SidebarChange) func() {
		change.Folder = folder.ID
		return func() { ui.changeFolders(group.target, change) }
	}
	actions := []menuAction{{label: "New chat in " + folder.Name, icon: iconPlus, run: func() {
		ui.startInFolder(group.target, project, folder.ID)
	}}, {label: "Name and colour…", icon: iconRename, run: func() {
		ui.folderDialog("Chat folder", "Save", folder.Name, folder.Color, func(name, colour string) {
			change(remoteapi.SidebarChange{Action: "editFolder", Name: name, Color: colour})()
		})
	}}}
	at := slices.Index(siblings, folderKey(group.target, folder.ID))
	if at > 0 {
		actions = append(actions, menuAction{label: "Move up", icon: iconChevronUp, run: change(remoteapi.SidebarChange{Action: "moveFolder", To: at - 1})})
	}
	if at < len(siblings)-1 {
		actions = append(actions, menuAction{label: "Move down", icon: iconChevron, run: change(remoteapi.SidebarChange{Action: "moveFolder", To: at + 1})})
	}
	remove := change(remoteapi.SidebarChange{Action: "removeFolder"})
	return append(actions, menuAction{label: "Remove folder", icon: iconTrash, danger: true, run: func() {
		if len(folder.chats) == 0 {
			remove()
			return
		}
		ui.confirm("Remove folder?", fmt.Sprintf("“%s” will be removed. Its chats are kept, in the project.", folder.Name), "Remove", remove)
	}})
}

// fileActions are a chat's menu entries for its folder.
func (ui *desktopUI) fileActions(group targetGroup, project string, chat sideChat) []menuAction {
	key, now := remoteapi.ChatKey(chat.id), group.folderOf(project, chat.id)
	file := func(folder string) func() {
		return func() {
			ui.changeFolders(group.target, remoteapi.SidebarChange{Action: "file", Key: key, Folder: folder})
		}
	}
	return []menuAction{{label: "Move to folder…", icon: iconFolder, run: func() {
		var choices []menuAction
		for _, folder := range group.folders.Of(group.bookKey(project)) {
			choices = append(choices, menuAction{label: folder.Name, icon: iconFolder, ink: folderHue(folder.Color), checked: folder.ID == now, run: file(folder.ID)})
		}
		if now != "" {
			choices = append(choices, menuAction{label: "No folder", icon: iconClose, run: file("")})
		}
		choices = append(choices, menuAction{label: "New folder…", icon: iconPlus, run: func() { ui.newFolder(group, project, key) }})
		if kept := ui.sideRows[chatKey(chat.target, chat.id)]; kept != nil {
			showMenu(ui.window, kept.row, choices)
		}
	}}}
}

// folderProjectActions are a project's menu entries for its chats: a new
// folder, and how they sort. None on a server too old to keep folders.
func (ui *desktopUI) folderProjectActions(group targetGroup, project string, anchor fyne.CanvasObject) []menuAction {
	if group.folders == nil {
		return nil
	}
	key := group.bookKey(project)
	return []menuAction{
		{label: "New chat folder…", icon: iconFolder, run: func() { ui.newFolder(group, project, "") }},
		{label: "Sort chats by…", icon: iconSort, run: func() {
			var choices []menuAction
			for _, sort := range []struct{ id, label string }{{remoteapi.SortRecent, "Last used"}, {remoteapi.SortName, "Name"}, {remoteapi.SortCreated, "Date created"}} {
				choices = append(choices, menuAction{label: sort.label, checked: group.folders.SortOf(key) == sort.id, run: func() {
					ui.changeFolders(group.target, remoteapi.SidebarChange{Action: "sort", Key: key, Sort: sort.id})
				}})
			}
			showMenu(ui.window, anchor, choices)
		}},
	}
}

// newFolder asks for a folder's name and colour and makes it in a project,
// with a chat in it when chat is its key.
func (ui *desktopUI) newFolder(group targetGroup, project, chat string) {
	key := group.bookKey(project)
	ui.folderDialog("New chat folder", "Create", "", freeColor(group.folders.Of(key)), func(name, colour string) {
		ui.changeFolders(group.target, remoteapi.SidebarChange{Action: "addFolder", Key: key, Name: name, Color: colour, Chat: chat})
	})
}

// freeColor is the first colour none of the folders has, for the next one.
func freeColor(folders []remoteapi.ChatFolder) string {
	for _, colour := range remoteapi.FolderColors {
		if !slices.ContainsFunc(folders, func(folder remoteapi.ChatFolder) bool { return folder.Color == colour }) {
			return colour
		}
	}
	return remoteapi.FolderColors[0]
}

// folderDialog asks for a folder's name and colour.
func (ui *desktopUI) folderDialog(title, verb, name, colour string, done func(name, colour string)) {
	entry := widget.NewEntry()
	entry.SetPlaceHolder("Name")
	entry.SetText(name)
	var dialog *sheet
	apply := func() {
		if text := remoteapi.CleanChatTitle(entry.Text); text != "" {
			dialog.Hide()
			done(text, colour)
		}
	}
	entry.OnSubmitted = func(string) { apply() }
	swatches := container.NewHBox()
	for _, id := range remoteapi.FolderColors {
		dot := newSwatch(folderHue(id), id == colour, nil)
		dot.onTap = func() {
			colour = id
			for _, object := range swatches.Objects {
				other := object.(*swatch)
				other.selected = other == dot
				other.Refresh()
			}
		}
		swatches.Add(dot)
	}
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	dialog = ui.modal(title, container.NewVBox(entry, padded(6, 0, 0, 0, swatches)), 420, nil, cancel, newRow(verb, nil, stylePrimary, apply))
	ui.window.Canvas().Focus(entry)
}

// changeFolders changes the folders of a target's projects, here or on the
// server that keeps them, and lists them again.
func (ui *desktopUI) changeFolders(target projectTarget, change remoteapi.SidebarChange) {
	if target.kind != targetServer {
		order := remoteapi.SidebarOrder{ChatFolders: ui.chatFolders}
		if err := order.Apply(change, 0); err != nil {
			ui.notice("Chat folders", err.Error())
			return
		}
		ui.chatFolders = order.ChatFolders
		ui.save()
		ui.startFolderChanged()
		ui.renderChats()
		return
	}
	client, err := ui.serverClient(target)
	if err != nil {
		ui.notice("Chat folders", err.Error())
		return
	}
	// Every pane on the server hears of the change in a "chats" event too,
	// maybe with later ones: the reply is older than any event come since.
	asked := map[*remoteDesktop]uint64{}
	for _, remote := range ui.connectionsTo(target.id) {
		asked[remote] = remote.live.seqs["chats"]
	}
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
		defer cancel()
		var reply struct{ Sidebar *remoteapi.SidebarOrder }
		err := client.json(ctx, "POST", "/api/sidebar", change, &reply)
		fyne.Do(func() {
			if err != nil {
				ui.notice("Chat folders", "The server did not keep the change: "+err.Error())
				return
			}
			folders := foldersOf(reply.Sidebar)
			inUse := ui.connectionsTo(target.id)
			for _, remote := range inUse {
				if seq, ok := asked[remote]; ok && seq == remote.live.seqs["chats"] {
					remote.folders = folders
				}
			}
			if link := ui.linkTo(target.id); link != nil && (len(inUse) == 0 || !inUse[0].live.answered) { // else handOver
				link.listing.folders = folders
			}
			ui.startFolderChanged()
			ui.renderChats()
		})
	}()
}

// foldersOf are the folders a server lists, nil from one too old to keep any.
func foldersOf(order *remoteapi.SidebarOrder) *remoteapi.ChatFolders {
	if order == nil || order.Folders == nil {
		return nil
	}
	return &order.ChatFolders
}

func sameFolders(a, b *remoteapi.ChatFolders) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// unfoldTo opens the project and the folder that list a chat.
func (ui *desktopUI) unfoldTo(chat sideChat) {
	delete(ui.foldedProjects, chat.group)
	if chat.inFolder != "" {
		delete(ui.foldedProjects, folderKey(chat.on(), chat.inFolder))
	}
}

// folderZone is a part of a project's list a chat can be dropped in: a
// folder, or the project's chats in none (folder "").
type folderZone struct {
	target projectTarget
	folder string
	hue    color.NRGBA
	row    fyne.CanvasObject // the folder's row, or the project's
	last   fyne.CanvasObject // the last row under it
	chats  []string          // the keys of its chats, in order
	sorted bool              // by title or age: a chat has no place to choose
}

// bookKey is a chat's key where the zone's folders are kept, from its key in
// the sidebar.
func (zone *folderZone) bookKey(chat string) string {
	server := ""
	if zone.target.kind == targetServer {
		server = zone.target.id
	}
	return remoteapi.ChatKey(strings.TrimPrefix(chat, chatKey(server, "")))
}

// sideDrop is where a dragged row would land: at index to among siblings,
// or in a folder without a place among its chats (into).
type sideDrop struct {
	zone     *folderZone // nil when the row's project has no folders
	into     bool
	siblings []string
	to       int
}

// dropOf is where the dragged row lands, by its middle.
func (ui *desktopUI) dropOf(drag *sideDrag) sideDrop {
	drop := sideDrop{siblings: drag.siblings}
	if zones := ui.sideZones[drag.key]; len(zones) > 0 {
		centre := drag.home.Y + drag.dy + drag.height/2
		top := func(object fyne.CanvasObject) float32 {
			if object == drag.object { // it moves with the pointer, its place does not
				return drag.home.Y
			}
			return object.Position().Y
		}
		bottom := func(object fyne.CanvasObject) float32 { return top(object) + object.Size().Height }
		drop.zone = zones[len(zones)-1]
		for _, zone := range zones[:len(zones)-1] {
			if centre >= top(zone.row) && centre <= bottom(zone.last)+1 {
				drop.zone = zone
				break
			}
		}
		drop.siblings = drop.zone.chats
		if !slices.Contains(drop.siblings, drag.key) {
			drop.siblings = append(slices.Clone(drop.siblings), drag.key)
		}
		drop.into = drop.zone.sorted || len(drop.siblings) == 1 || centre <= bottom(drop.zone.row)
	}
	drop.to = ui.dropIndex(drag, drop.siblings)
	return drop
}

// moved says whether the drop puts the chat in another folder, or in none.
func (drop sideDrop) moved(key string) bool {
	return drop.zone != nil && !slices.Contains(drop.zone.chats, key)
}

// showSideDrop shows where the dragged row would land: the folder lit, or a
// line between two rows.
func (ui *desktopUI) showSideDrop(drag *sideDrag) {
	drop := ui.dropOf(drag)
	if !drop.into {
		ui.showDropLine(drag, drop.siblings, drop.to)
		return
	}
	if !drop.moved(drag.key) {
		ui.sideMarker.Hide()
		return
	}
	row := drop.zone.row
	ui.sideMarker.FillColor, ui.sideMarker.CornerRadius = withAlpha(drop.zone.hue, 0.3), rounded(6)
	ui.sideMarker.Move(row.Position())
	ui.sideMarker.Resize(row.Size())
	ui.sideMarker.Show()
	ui.sideMarker.Refresh()
}
