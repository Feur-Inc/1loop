// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// A client makes a folder, puts a chat in it and sorts the project: every
// client reads them, they follow the project renamed, are there after a
// restart, and a deleted chat leaves its folder.
func TestServerChatFolders(t *testing.T) {
	server, call := pairedServer(t)
	code, body := call("POST", "/api/projects", map[string]any{"path": "demo", "create": true}, true)
	if code != 200 {
		t.Fatalf("add: %d %s", code, body)
	}
	var added struct{ Workspace string }
	json.Unmarshal([]byte(body), &added)
	server.mu.Lock()
	for _, id := range []string{"one", "two"} {
		server.chats = append(server.chats, &serverChat{ID: id, Title: id, Config: agent.Config{Workspace: added.Workspace}, tasks: &agent.BackgroundTasks{}})
	}
	server.mu.Unlock()
	change := func(change remoteapi.SidebarChange) remoteapi.SidebarOrder {
		t.Helper()
		code, body := call("POST", "/api/sidebar", change, true)
		var reply struct{ Sidebar remoteapi.SidebarOrder }
		if code != 200 || json.Unmarshal([]byte(body), &reply) != nil {
			t.Fatalf("%+v: %d %s", change, code, body)
		}
		return reply.Sidebar
	}
	project := remoteapi.ProjectKey(added.Workspace)
	order := change(remoteapi.SidebarChange{Action: "addFolder", Key: project, Name: "Bugs", Color: "red", Chat: remoteapi.ChatKey("one")})
	bugs := order.Folders[0].ID
	change(remoteapi.SidebarChange{Action: "file", Key: remoteapi.ChatKey("two"), Folder: bugs})
	change(remoteapi.SidebarChange{Action: "sort", Key: project, Sort: remoteapi.SortName})
	if code, body := call("POST", "/api/sidebar", remoteapi.SidebarChange{Action: "file", Key: remoteapi.ChatKey("one"), Folder: "gone"}, true); code != 400 {
		t.Errorf("a folder that is gone: %d %s", code, body)
	}

	if code, body := call("POST", "/api/projects/rename", map[string]any{"path": added.Workspace, "name": "renamed"}, true); code != 200 {
		t.Fatalf("rename: %d %s", code, body)
	}
	if code, body := call("POST", "/api/chats/two/delete", map[string]any{}, true); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	project = remoteapi.ProjectKey(filepath.Join(filepath.Dir(added.Workspace), "renamed"))
	check := func(when string, order remoteapi.SidebarOrder) {
		t.Helper()
		if len(order.Of(project)) != 1 || order.SortOf(project) != remoteapi.SortName || len(order.Filed) != 1 || order.Filed[remoteapi.ChatKey("one")] != bugs {
			t.Errorf("%s: %+v", when, order.ChatFolders)
		}
	}
	code, body = call("GET", "/api/state", nil, true)
	var state struct{ Sidebar remoteapi.SidebarOrder }
	if code != 200 || json.Unmarshal([]byte(body), &state) != nil {
		t.Fatalf("state: %d %s", code, body)
	}
	check("read", state.Sidebar)
	again, err := newHeadlessServer(context.Background(), server.root, server.dir, "")
	if err != nil {
		t.Fatal(err)
	}
	check("after a restart", again.sidebar)
}
