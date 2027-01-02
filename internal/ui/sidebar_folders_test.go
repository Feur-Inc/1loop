// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image/color"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// foldersUI is sidebarUI with four chats in its project and two folders,
// "Bugs" with two of them and "Ideas" with none.
func foldersUI(t *testing.T) (ui *desktopUI, bugs, ideas string) {
	t.Helper()
	was := animationsOff
	animationsOff = true
	t.Cleanup(func() { animationsOff = was })
	ui = sidebarUI(t)
	ui.sideMarker = canvas.NewRectangle(colAmber)
	ui.chats = nil
	for _, title := range []string{"Part 10", "Zoom", "part 2", "About"} {
		ui.chats = append(ui.chats, &conversation{ID: title, Title: title, Config: agent.Config{Workspace: "/home/u/app"}})
	}
	project := projectKey(localTarget, "/home/u/app")
	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "addFolder", Key: project, Name: "Bugs", Color: "red", Chat: chatKey("", "Part 10")})
	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "addFolder", Key: project, Name: "Ideas", Color: "green"})
	bugs, ideas = ui.chatFolders.Folders[0].ID, ui.chatFolders.Folders[1].ID
	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "file", Key: chatKey("", "part 2"), Folder: bugs})
	ui.projectList.Resize(fyne.NewSize(280, 2000))
	ui.renderChats()
	return ui, bugs, ideas
}

func wantRows(t *testing.T, ui *desktopUI, when string, want ...string) {
	t.Helper()
	var got []string // the project's, without the SSH machine's after it
	for _, text := range sidebarTexts(ui) {
		if text == "site" {
			break
		}
		got = append(got, text)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, want %q", when, got, want)
	}
}

// The folders come above the project's other chats, each with its own, and
// the sort chosen for the project goes for both.
func TestSidebarListsFolders(t *testing.T) {
	ui, bugs, _ := foldersUI(t)
	wantRows(t, ui, "at first", "app", "Bugs", "Part 10", "part 2", "Ideas", "Zoom", "About")
	if row := ui.sideRows[folderKey(localTarget, bugs)].row; row.iconInk != folderHue("red") || row.trailing != "" {
		t.Errorf("the folder's row: ink %v, count %q", row.iconInk, row.trailing)
	}
	inside, outside := ui.sideRows[chatKey("", "part 2")].row, ui.sideRows[chatKey("", "Zoom")].row
	if inside.place.indent != outside.place.indent || inside.place.rail != railInk("red") || outside.place.rail.A != 0 {
		t.Errorf("a folder's chat is at %v, another at %v", inside.place, outside.place)
	}
	// The line beside a folder's chats has no hole between two rows, wherever they start.
	above, below := ui.sideRows[chatKey("", "Part 10")].object, ui.sideRows[chatKey("", "part 2")].object
	line := above.(*fyne.Container).Objects[0].(*fyne.Container).Objects[0].(*canvas.Rectangle)
	if end := above.Position().Y + line.Size().Height; end < below.Position().Y+1 || line.FillColor.(color.NRGBA).A != 0xff {
		t.Errorf("the folder's line ends at %v in %v, the next row starts at %v", end, line.FillColor, below.Position().Y)
	}
	project := projectKey(localTarget, "/home/u/app")
	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "sort", Key: project, Sort: remoteapi.SortName})
	wantRows(t, ui, "by name", "app", "Bugs", "part 2", "Part 10", "Ideas", "About", "Zoom")
	ui.sideRank = map[string]int64{chatKey("", "About"): -9, chatKey("", "part 2"): -8}
	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "sort", Key: project, Sort: remoteapi.SortCreated})
	wantRows(t, ui, "by age", "app", "Bugs", "Part 10", "part 2", "Ideas", "Zoom", "About")
	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "sort", Key: project, Sort: remoteapi.SortRecent})
	wantRows(t, ui, "by use", "app", "Bugs", "part 2", "Part 10", "Ideas", "About", "Zoom")

	ui.foldProject(folderKey(localTarget, bugs), true)
	wantRows(t, ui, "folded", "app", "Bugs", "Ideas", "About", "Zoom")
	if row := ui.sideRows[folderKey(localTarget, bugs)].row; row.trailing != "2" || !row.steady {
		t.Errorf("folded, the folder's count is %q, kept while hovered: %v", row.trailing, row.steady)
	}
	hidden := ui.sideChats[slices.IndexFunc(ui.sideChats, func(chat sideChat) bool { return chat.id == "part 2" })]
	ui.unfoldTo(hidden) // Search, or the next chat's shortcut
	ui.renderChats()
	wantListed(t, ui, "part 2")

	ui.changeFolders(localTarget, remoteapi.SidebarChange{Action: "removeFolder", Folder: bugs})
	wantRows(t, ui, "removed", "app", "Ideas", "About", "part 2", "Part 10", "Zoom")
	if again := ui.sideRows[chatKey("", "part 2")].row; again.place != outside.place {
		t.Errorf("a chat out of its folder is still at %v", again.place)
	}
}

// dragTo drags a chat's or folder's row until its middle is at y, and lets go.
func dragTo(ui *desktopUI, key string, y float32) {
	kept := ui.sideRows[key]
	home := kept.object.Position().Y + kept.object.Size().Height/2
	kept.row.Dragged(&fyne.DragEvent{Dragged: fyne.NewDelta(0, y-home)})
	kept.row.DragEnd()
}

// A chat's row dropped on a folder goes in it, between two of its chats
// takes that place, and below the folders comes out; a folder's row moves
// among the folders.
func TestDragChatIntoFolder(t *testing.T) {
	ui, bugs, ideas := foldersUI(t)
	middle := func(key string) float32 {
		object := ui.sideRows[key].object
		return object.Position().Y + object.Size().Height/2
	}
	zoom := chatKey("", "Zoom")
	dragTo(ui, zoom, middle(folderKey(localTarget, ideas)))
	wantRows(t, ui, "dropped on Ideas", "app", "Bugs", "Part 10", "part 2", "Ideas", "Zoom", "About")
	if ui.chatFolders.Filed[zoom] != ideas {
		t.Fatalf("filed = %v", ui.chatFolders.Filed)
	}
	dragTo(ui, zoom, middle(chatKey("", "part 2"))-4)
	wantRows(t, ui, "dropped between two chats", "app", "Bugs", "Part 10", "Zoom", "part 2", "Ideas", "About")
	dragTo(ui, zoom, middle(chatKey("", "About"))+10)
	wantRows(t, ui, "dropped under the folders", "app", "Bugs", "Part 10", "part 2", "Ideas", "About", "Zoom")
	if ui.chatFolders.Filed[zoom] != "" {
		t.Errorf("still filed: %v", ui.chatFolders.Filed)
	}
	dragTo(ui, folderKey(localTarget, ideas), middle(folderKey(localTarget, bugs))-4)
	wantRows(t, ui, "Ideas first", "app", "Ideas", "Bugs", "Part 10", "part 2", "About", "Zoom")
}

// A folder's menu starts a chat that goes in it, once sent; the folder is
// only for the start screen it was chosen on, and for its project.
func TestNewChatInFolder(t *testing.T) {
	ui, bugs, ideas := foldersUI(t)
	ui.cfg.Workspace = "/home/u/app"
	if folder := ui.startFolder(); folder.ID != "" {
		t.Fatalf("a chat starts in %q", folder.Name)
	}
	ui.newIn = bugs
	ui.renderChats()
	if !ui.sideRows[folderKey(localTarget, bugs)].row.selected || ui.sideRows[projectKey(localTarget, "/home/u/app")].row.selected {
		t.Error("the sidebar does not show the chat's folder as the place it starts in")
	}
	if label := ui.folderLabel(); label != "app › Bugs" {
		t.Errorf("the start screen says %q", label)
	}
	ui.worktrees = map[string]string{"/home/u/app-fix": "/home/u/app"}
	ui.cfg.Workspace = "/home/u/app-fix"
	if ui.startFolder().ID != bugs {
		t.Error("a worktree's chat is not in its project's folder")
	}
	ui.cfg.Workspace = "/home/u/web"
	if folder := ui.startFolder(); folder.ID != "" {
		t.Errorf("another project's chat starts in %q", folder.Name)
	}
	ui.cfg.Workspace = "/home/u/app"
	ui.current = ui.chats[0]
	if folder := ui.startFolder(); folder.ID != "" {
		t.Errorf("with a chat open: %q", folder.Name)
	}
	ui.current, ui.newIn = nil, ideas
	ui.chatFolders.Folders = ui.chatFolders.Folders[:1]
	if folder := ui.startFolder(); folder.ID != "" {
		t.Errorf("a folder removed meanwhile: %q", folder.Name)
	}
}

// The folders are kept for the next start; the phone gets those of this
// computer's own projects, not an SSH machine's.
func TestFoldersKept(t *testing.T) {
	test.NewTempApp(t)
	path := filepath.Join(t.TempDir(), "state.json")
	open := func() *desktopUI {
		return &desktopUI{desktopApp: &desktopApp{ctx: context.Background(), statePath: path, foldedProjects: map[string]bool{}, shortcutKeys: map[string]string{}}}
	}
	before := open()
	own, there := projectKey(localTarget, "/p/app"), projectKey(sshTarget("m1"), "/srv/site")
	for _, project := range []string{own, there} {
		order := remoteapi.SidebarOrder{ChatFolders: before.chatFolders}
		for _, change := range []remoteapi.SidebarChange{{Action: "addFolder", Key: project, Name: "F", Color: "pink", Chat: chatKey("", project)}, {Action: "sort", Key: project, Sort: remoteapi.SortName}} {
			if err := order.Apply(change, 0); err != nil {
				t.Fatal(err)
			}
		}
		before.chatFolders = order.ChatFolders
	}
	before.persist(true)
	after := open()
	after.load()
	if !after.chatFolders.Equal(before.chatFolders) || len(after.chatFolders.Folders) != 2 {
		t.Errorf("after a restart: %+v", after.chatFolders)
	}
	phone := after.phoneSidebar()
	if len(phone.Folders) != 1 || phone.Folders[0].Project != own || len(phone.Filed) != 1 || len(phone.Sorts) != 1 {
		t.Errorf("the phone gets %+v", phone.ChatFolders)
	}
}

// A server's folders are the server's: listed from it, changed there. One
// too old to keep any offers none.
func TestServerFolders(t *testing.T) {
	order := remoteapi.SidebarOrder{ChatFolders: remoteapi.ChatFolders{Folders: []remoteapi.ChatFolder{{ID: "f1", Project: remoteapi.ProjectKey("/srv/api"), Name: "On the server", Color: "blue"}},
		Filed: map[string]string{remoteapi.ChatKey("s1"): "f1"}}}
	asked := make(chan remoteapi.SidebarChange, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var change remoteapi.SidebarChange
		json.NewDecoder(r.Body).Decode(&change)
		json.NewEncoder(w).Encode(map[string]any{"sidebar": order})
		asked <- change
	}))
	defer server.Close()
	ui := serverSidebar(t, []remoteapi.Chat{{ID: "s1", Title: "Server chat", Workspace: "/srv/api"}}, nil)
	group := func() targetGroup {
		return ui.serverGroup("https://box.lan:47101")
	}
	if actions := ui.folderProjectActions(group(), "/srv/api", nil); actions != nil {
		t.Errorf("a server too old offers %v", actions)
	}
	ui.server.takeFolders(&order)
	ui.renderChats()
	wantListed(t, ui, "On the server", "Server chat")
	zones := ui.sideZones[chatKey("https://box.lan:47101", "s1")]
	if len(zones) != 2 || zones[0].bookKey(chatKey("https://box.lan:47101", "s1")) != remoteapi.ChatKey("s1") {
		t.Errorf("the chat's zones: %+v", zones)
	}
	if len(ui.folderProjectActions(group(), "/srv/api", nil)) != 2 {
		t.Error("no folder entries in the project's menu")
	}
	pin := sha256.Sum256(server.Certificate().Raw)
	client, err := newRemoteClient(serverAddress{URL: server.URL, Fingerprint: hex.EncodeToString(pin[:]), Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	ui.server.client = client
	ui.changeFolders(serverTarget(server.URL), remoteapi.SidebarChange{Action: "file", Key: remoteapi.ChatKey("s1")})
	select {
	case change := <-asked:
		if change.Action != "file" || change.Key != remoteapi.ChatKey("s1") {
			t.Errorf("the server was asked %+v", change)
		}
	case <-time.After(10 * time.Second):
		t.Error("the server was not asked")
	}
	if len(ui.chatFolders.Folders) != 0 {
		t.Errorf("a server's folder was kept here: %+v", ui.chatFolders)
	}
}

// A folder picked on a server whose connection has not answered yet is the
// one its link listed: the chat goes in it.
func TestNewChatInFolderWhileConnecting(t *testing.T) {
	held := newHeldServer(200)
	close(held.release)
	ui, remote, _ := serverWindow(t, held.handle)
	ui.links = []*serverLink{{address: remote.client.address, answered: true, listing: serverListing{name: "box", projects: []string{"/srv/api"},
		folders: &remoteapi.ChatFolders{Folders: []remoteapi.ChatFolder{{ID: "f1", Project: remoteapi.ProjectKey("/srv/api"), Name: "Bugs", Color: "red"}}}}}}
	remote.live.answered = false // useServer, a moment ago
	ui.cfg.Workspace, ui.newIn = "/srv/api", "f1"
	ui.renderChats()
	if label := ui.folderLabel(); label != "api › Bugs" {
		t.Errorf("the start screen says %q", label)
	}
	remote.post("", "hello", "send", nil, nil, "sending:1")
	untilDrained(t, "the message to be sent", func() bool { return held.count("/api/send") == 1 })
	held.mu.Lock()
	defer held.mu.Unlock()
	if folder := held.bodies["/api/send"][0]["folder"]; folder != "f1" {
		t.Errorf("the chat was sent to folder %v", folder)
	}
}

// The reply to a change is older than the server's events come since: it
// must not bring the folders back to what they were.
func TestFolderReplyAfterNewerEvent(t *testing.T) {
	folder := func(id string) remoteapi.ChatFolder {
		return remoteapi.ChatFolder{ID: id, Project: remoteapi.ProjectKey("/srv/api"), Name: id, Color: "blue"}
	}
	listed := func(folders ...remoteapi.ChatFolder) remoteapi.SidebarOrder {
		return remoteapi.SidebarOrder{ChatFolders: remoteapi.ChatFolders{Folders: folders}.Clone()}
	}
	asked, answer := make(chan bool), make(chan bool)
	ui, remote, _ := serverWindow(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sidebar" {
			w.Write([]byte("{}"))
			return
		}
		asked <- true
		<-answer
		json.NewEncoder(w).Encode(map[string]any{"sidebar": listed(folder("f1"))})
	})
	change := func() { // draws the sidebar once its reply came
		t.Helper()
		ui.changeFolders(serverTarget(remote.client.address.URL), remoteapi.SidebarChange{Action: "addFolder", Key: remoteapi.ProjectKey("/srv/api"), Name: "f1", Color: "blue"})
		<-asked
	}
	old := listed()
	remote.takeFolders(&old)
	change()
	answer <- true
	untilDrained(t, "the reply", func() bool { return len(remote.folders.Folders) == 1 })

	change()
	data, _ := json.Marshal(map[string]any{"chats": remote.chats, "sidebar": listed(folder("f1"), folder("f2"))})
	remote.apply(serverEvent{"chats", 20, string(data)}) // another device made f2
	drawn := make(chan bool)
	go func() {
		answer <- true
		time.Sleep(300 * time.Millisecond) // the reply is read and applied
		fyne.Do(func() { close(drawn) })
	}()
	untilDrained(t, "the reply", func() bool {
		select {
		case <-drawn:
			return true
		default:
			return false
		}
	})
	if len(remote.folders.Folders) != 2 {
		t.Errorf("after the reply: %+v", remote.folders.Folders)
	}
}

// The start screen says so when its folder is renamed or removed from a phone.
func TestFolderChangedElsewhere(t *testing.T) {
	ui, bugs, _ := foldersUI(t)
	ui.folder, ui.header = newRow("", nil, styleChip, nil), newFitLabel("", 14, colText)
	ui.cfg.Workspace, ui.newIn = "/home/u/app", bugs
	ui.setDevices([]remoteapi.PairedDevice{{Name: "Pixel", TokenHash: remoteapi.TokenHash("pixel")}})
	server := &remoteServer{ui: ui, hub: remoteapi.NewEvents(ui.ctx), dirty: map[*conversation]map[int]bool{}, meta: map[*conversation]bool{}}
	routes := remoteapi.NewMux(server, false)
	for _, change := range []struct{ body, label string }{
		{`{"action":"editFolder","folder":"` + bugs + `","name":"Issues","color":"red"}`, "app › Issues"},
		{`{"action":"removeFolder","folder":"` + bugs + `"}`, "app"},
	} {
		req := httptest.NewRequest("POST", "/api/sidebar", strings.NewReader(change.body))
		req.Header.Set("Authorization", "Bearer pixel")
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != 200 || ui.folder.text != change.label {
			t.Errorf("%s: %d, the start screen says %q, want %q", change.body, rec.Code, ui.folder.text, change.label)
		}
	}
}

func TestRemovedWorktreeLeavesNoFolderEntry(t *testing.T) {
	ui, bugs, _ := foldersUI(t)
	ui.statePath = filepath.Join(t.TempDir(), "state.json")
	ui.worktrees = map[string]string{"/home/u/app-fix": "/home/u/app"}
	ui.chats[0].Config.Workspace = "/home/u/app-fix" // filed in Bugs, as is part 2
	ui.forgetLocalWorktree("/home/u/app", "/home/u/app-fix")
	if len(ui.chatFolders.Filed) != 1 || ui.chatFolders.Filed[chatKey("", "part 2")] != bugs {
		t.Errorf("filed: %+v", ui.chatFolders.Filed)
	}
}

// A project copied to a server has the same folders there: a fold, a move
// or a click on one is not one on the other.
func TestTheFoldersOfACopyAreItsOwn(t *testing.T) {
	server := serverTarget("https://studio:47100")
	if folderKey(localTarget, "a") == folderKey(server, "a") || folderKey(server, "a") == folderKey(serverTarget("https://attic:47100"), "a") {
		t.Fatal("two folders have one key")
	}
	if (sideChat{target: server.id}).on() != server || (sideChat{}).on() != localTarget {
		t.Fatal("a chat is not on its target")
	}
	ui, _, _ := serverWindow(t, nil)
	folders := func(project string) *remoteapi.ChatFolders {
		return &remoteapi.ChatFolders{Folders: []remoteapi.ChatFolder{{ID: "a", Project: remoteapi.ProjectKey(project), Name: "Bugs", Color: "red"}}, Filed: map[string]string{remoteapi.ChatKey("chat-1"): "a"}}
	}
	here := targetGroup{target: localTarget, known: true, projects: []string{"/src/garden"}, chats: []sideChat{{id: "chat-1", title: "One", folder: "/src/garden", open: func() {}}}, folders: folders("/src/garden")}
	there := targetGroup{target: server, known: true, projects: []string{"/srv/garden"}, chats: []sideChat{{target: server.id, id: "chat-1", title: "One", folder: "/srv/garden", open: func() {}}}, folders: folders("/srv/garden")}
	ui.foldedProjects[folderKey(server, "a")] = true
	ui.renderSidebar([]targetGroup{here, there})
	local, remote := ui.sideRows[folderKey(localTarget, "a")], ui.sideRows[folderKey(server, "a")]
	if local.row == nil || remote.row == nil || local.row == remote.row || local.row.trailing != "" || remote.row.trailing != "1" {
		t.Fatalf("the folders are not two rows: %+v, %+v", local.row, remote.row)
	}
	if ui.sideRows[chatKey("", "chat-1")] == nil || ui.sideRows[chatKey(server.id, "chat-1")] != nil {
		t.Error("the fold of one folds the other")
	}
}
