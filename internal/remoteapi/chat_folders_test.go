// SPDX-License-Identifier: MPL-2.0

package remoteapi

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func change(t *testing.T, order *SidebarOrder, change SidebarChange) {
	t.Helper()
	if err := order.Apply(change, 1); err != nil {
		t.Fatalf("%+v: %v", change, err)
	}
}

func folderNames(folders []ChatFolder) string {
	var names []string
	for _, folder := range folders {
		names = append(names, folder.Name)
	}
	return strings.Join(names, " ")
}

// A folder is made with a chat in it, renamed, moved among its project's
// only, and removed without its chats.
func TestChatFolders(t *testing.T) {
	var order SidebarOrder
	app, web := ProjectKey("/p/app"), ProjectKey("/p/web")
	change(t, &order, SidebarChange{Action: "addFolder", Key: app, Name: "  Bugs\n", Color: "red", Chat: ChatKey("a")})
	change(t, &order, SidebarChange{Action: "addFolder", Key: web, Name: "Web", Color: "blue"})
	change(t, &order, SidebarChange{Action: "addFolder", Key: app, Name: "Ideas", Color: "green"})
	change(t, &order, SidebarChange{Action: "addFolder", Key: app, Name: "Done", Color: "gray"})
	bugs, done := order.Folders[0].ID, order.Folders[3].ID
	if order.Filed[ChatKey("a")] != bugs {
		t.Errorf("filed = %v, want a in Bugs", order.Filed)
	}
	before := order.ChatFolders.Clone()
	change(t, &order, SidebarChange{Action: "moveFolder", Folder: done, To: 0})
	if got := folderNames(order.Of(app)); got != "Done Bugs Ideas" {
		t.Errorf("after the move: %q", got)
	}
	if order.Folders[1].Name != "Web" {
		t.Errorf("the other project's folder moved: %+v", order.Folders)
	}
	change(t, &order, SidebarChange{Action: "editFolder", Folder: bugs, Name: "Fixes", Color: "pink"})
	if before.Folders[0].Name != "Bugs" {
		t.Error("a copy of the folders changed with them")
	}
	change(t, &order, SidebarChange{Action: "file", Key: ChatKey("b"), Folder: bugs})
	change(t, &order, SidebarChange{Action: "file", Key: ChatKey("a"), Folder: ""})
	if len(order.Filed) != 1 || order.Filed[ChatKey("b")] != bugs {
		t.Errorf("filed = %v, want b alone", order.Filed)
	}
	order.FileNew(ChatKey("new"), app, bugs)
	order.FileNew(ChatKey("elsewhere"), web, bugs) // not a folder of its project
	order.FileNew(ChatKey("loose"), app, "")
	if len(order.Filed) != 2 || order.Filed[ChatKey("new")] != bugs {
		t.Errorf("filed = %v, want the new chat with b", order.Filed)
	}
	change(t, &order, SidebarChange{Action: "removeFolder", Folder: bugs})
	if got := folderNames(order.Of(app)); got != "Done Ideas" || len(order.Filed) != 0 {
		t.Errorf("after the removal: %q, filed %v", got, order.Filed)
	}
	for _, bad := range []SidebarChange{
		{Action: "addFolder", Key: app, Name: " ", Color: "red"},
		{Action: "addFolder", Key: app, Name: "X", Color: "mauve"},
		{Action: "addFolder", Key: ChatKey("a"), Name: "X", Color: "red"},
		{Action: "file", Key: ChatKey("a"), Folder: bugs}, // gone
		{Action: "editFolder", Folder: "", Name: "X", Color: "red"},
		{Action: "sort", Key: app, Sort: "size"},
	} {
		if order.Apply(bad, 1) == nil {
			t.Errorf("%+v went through", bad)
		}
	}
}

func TestChatSorts(t *testing.T) {
	var order SidebarOrder
	app := ProjectKey("/p/app")
	if order.SortOf(app) != SortRecent {
		t.Errorf("sort = %q by default", order.SortOf(app))
	}
	change(t, &order, SidebarChange{Action: "sort", Key: app, Sort: SortName})
	if order.SortOf(app) != SortName {
		t.Errorf("sort = %q, want name", order.SortOf(app))
	}
	change(t, &order, SidebarChange{Action: "sort", Key: app, Sort: SortRecent})
	if len(order.Sorts) != 0 {
		t.Errorf("sorts = %v, want none kept", order.Sorts)
	}
	titles := []string{"zebra", "Part 10", "Étude", "part 2", "eta", "Part 02 b", ""}
	slices.SortStableFunc(titles, CompareTitles)
	if want := []string{"", "eta", "Étude", "part 2", "Part 02 b", "Part 10", "zebra"}; !slices.Equal(titles, want) {
		t.Errorf("titles = %q, want %q", titles, want)
	}
}

// The folders follow their project renamed, and go with it removed.
func TestChatFoldersFollowProjects(t *testing.T) {
	root := t.TempDir()
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "app", "lib")
	other, ssh := filepath.Join(root, "other"), "project:ssh:box|/srv/app"
	var order SidebarOrder
	for i, project := range []string{ProjectKey(app), ProjectKey(lib), ProjectKey(other), ssh} {
		change(t, &order, SidebarChange{Action: "addFolder", Key: project, Name: "F", Color: "red", Chat: ChatKey(string(rune('a' + i)))})
		change(t, &order, SidebarChange{Action: "sort", Key: project, Sort: SortName})
	}
	renamed := filepath.Join(root, "renamed")
	order.MoveProjects(app, renamed)
	for _, project := range []string{ProjectKey(renamed), ProjectKey(filepath.Join(renamed, "lib")), ProjectKey(other), ssh} {
		if len(order.Of(project)) != 1 || order.SortOf(project) != SortName {
			t.Errorf("%s: %d folders, sort %s", project, len(order.Of(project)), order.SortOf(project))
		}
	}
	order.MoveProjects(renamed, "")
	if len(order.Folders) != 2 || len(order.Filed) != 2 || len(order.Sorts) != 2 {
		t.Errorf("after the removal: %+v", order.ChatFolders)
	}
	order.RemoveProject(ssh)
	order.Forget("c")
	if len(order.Folders) != 1 || len(order.Filed) != 0 || len(order.Sorts) != 1 {
		t.Errorf("at the end: %+v", order.ChatFolders)
	}
}

// The folders are read beside the pinned ones, never null: a client tells
// by them that the engine keeps folders.
func TestSidebarOrderJSON(t *testing.T) {
	data, err := json.Marshal(SidebarOrder{ChatFolders: ChatFolders{}.Clone()})
	if err != nil || string(data) != `{"pinned":null,"rank":null,"folders":[],"filed":{},"sorts":{}}` {
		t.Errorf("%s %v", data, err)
	}
	var old SidebarOrder
	if json.Unmarshal([]byte(`{"pinned":[],"rank":{}}`), &old) != nil || old.Folders != nil {
		t.Errorf("an older engine's order has folders: %+v", old)
	}
}
