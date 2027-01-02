// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"maps"
	"slices"
	"testing"

	"1loop/internal/remoteapi"
)

// A project has the same chat folders, in the same order, with the same
// chats, on both devices; again after they changed.
func TestTransferKeepsTheFolders(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	for _, id := range []string{"one", "two", "three"} {
		a.chat(id, id, root, false)
	}
	here := &a.host.Sidebar
	change := func(change remoteapi.SidebarChange) {
		t.Helper()
		if err := here.Apply(change, 1); err != nil {
			t.Fatal(err)
		}
	}
	key := remoteapi.ProjectKey(root)
	change(remoteapi.SidebarChange{Action: "addFolder", Key: key, Name: "Bugs", Color: "red", Chat: remoteapi.ChatKey("one")})
	change(remoteapi.SidebarChange{Action: "addFolder", Key: key, Name: "Ideas", Color: "blue", Chat: remoteapi.ChatKey("two")})
	change(remoteapi.SidebarChange{Action: "addFolder", Key: remoteapi.ProjectKey("/else"), Name: "Else", Color: "gray"})
	change(remoteapi.SidebarChange{Action: "sort", Key: key, Sort: remoteapi.SortName})
	run(t, send(a, b, root, nil, true))

	there := &b.host.Sidebar
	thereKey := remoteapi.ProjectKey(b.host.Projects[0])
	same := func(when string) {
		t.Helper()
		var want []remoteapi.ChatFolder
		for _, folder := range here.Of(key) {
			folder.Project = thereKey
			want = append(want, folder)
		}
		if got := there.Of(thereKey); !slices.Equal(got, want) || !maps.Equal(there.Filed, here.Filed) || there.SortOf(thereKey) != here.SortOf(key) || len(there.Folders) != len(want) {
			t.Errorf("%s: %+v, want %+v; %v, want %v", when, there.ChatFolders, want, there.Filed, here.Filed)
		}
	}
	same("the first time")

	ideas := here.Of(key)[1].ID
	change(remoteapi.SidebarChange{Action: "moveFolder", Folder: ideas, To: 0})
	change(remoteapi.SidebarChange{Action: "editFolder", Folder: ideas, Name: "Later", Color: "pink"})
	change(remoteapi.SidebarChange{Action: "removeFolder", Folder: here.Of(key)[1].ID})
	change(remoteapi.SidebarChange{Action: "file", Key: remoteapi.ChatKey("three"), Folder: ideas})
	change(remoteapi.SidebarChange{Action: "sort", Key: key, Sort: remoteapi.SortRecent})
	run(t, send(a, b, root, nil, true))
	same("once changed")
}

func TestPlacesOfAChatAlone(t *testing.T) {
	order := func() remoteapi.SidebarOrder {
		return remoteapi.SidebarOrder{ChatFolders: remoteapi.ChatFolders{
			Folders: []remoteapi.ChatFolder{{ID: "x", Project: remoteapi.ProjectKey("/there"), Name: "Mine", Color: "red"}, {ID: "taken", Project: remoteapi.ProjectKey("/other"), Name: "Other", Color: "red"}},
			Filed:   map[string]string{remoteapi.ChatKey("kept"): "x"}, Sorts: map[string]string{remoteapi.ProjectKey("/there"): remoteapi.SortName}}}
	}
	source := remoteapi.SidebarOrder{ChatFolders: remoteapi.ChatFolders{
		Folders: []remoteapi.ChatFolder{{ID: "a", Project: remoteapi.ProjectKey("/here"), Name: "A", Color: "blue"}, {ID: "taken", Project: remoteapi.ProjectKey("/here"), Name: "B", Color: "pink"}},
		Filed:   map[string]string{remoteapi.ChatKey("one"): "a", remoteapi.ChatKey("two"): "taken"}}}

	alone := PlacesOf(source, "/here", []string{"one"})
	alone.onlyChats()
	there := order()
	alone.PlaceIn(&there, "/there")
	if folders := there.Of(remoteapi.ProjectKey("/there")); len(folders) != 2 || folders[1].ID != "a" || there.Filed[remoteapi.ChatKey("one")] != "a" ||
		there.Filed[remoteapi.ChatKey("kept")] != "x" || there.SortOf(remoteapi.ProjectKey("/there")) != remoteapi.SortName {
		t.Errorf("one chat: %+v", there.ChatFolders)
	}

	// An identity another project has there is not taken from it, and the
	// next transfer finds the folder again.
	there = order()
	for range 2 {
		PlacesOf(source, "/here", []string{"one", "two"}).PlaceIn(&there, "/there")
	}
	folders := there.Of(remoteapi.ProjectKey("/there"))
	if len(folders) != 3 || folders[1].Name != "B" || folders[1].ID == "taken" || there.Filed[remoteapi.ChatKey("two")] != folders[1].ID || folders[2].ID != "x" || len(there.Of(remoteapi.ProjectKey("/other"))) != 1 {
		t.Errorf("all: %+v", there.ChatFolders)
	}
}
