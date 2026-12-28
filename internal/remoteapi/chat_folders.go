// SPDX-License-Identifier: MPL-2.0

package remoteapi

// The chat folders of a project: the user groups its chats in named,
// coloured folders, and chooses how they sort. They are not folders on the
// disk. The engine keeps them for its own projects, with the sidebar's order
// (sidebar.go), so that the desktop, the phone and the browser client show
// the same ones: they are read and changed with it (POST /api/sidebar).
//
// A chat is in one folder at most. One whose folder is gone, or belongs to
// another project than the chat's, is in none.

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"1loop/internal/core"
)

// ChatFolder is a folder of a project's chats.
type ChatFolder struct {
	ID      string `json:"id"`
	Project string `json:"project"` // its project's key (ProjectKey)
	Name    string `json:"name"`
	Color   string `json:"color"` // one of FolderColors
}

// ChatFolders are an engine's chat folders, in the order the user gave
// them, the folder of each chat by its key (ChatKey), and how each project's
// chats sort by the project's key, when not the most recent first.
type ChatFolders struct {
	Folders []ChatFolder      `json:"folders"`
	Filed   map[string]string `json:"filed"`
	Sorts   map[string]string `json:"sorts"`
}

// FolderColors are the colours a folder can have, in the order they are
// offered.
var FolderColors = []string{"blue", "green", "orange", "purple", "red", "yellow", "pink", "gray"}

// How a project's chats sort: the most recent first (the rule of sidebar.go,
// where the user can also move them), by title, or the newest first. An
// engine lists its chats the newest first: no date is needed.
const (
	SortRecent  = "recent"
	SortName    = "name"
	SortCreated = "created"
)

// Clone copies the folders, never null: what clients read.
func (folders ChatFolders) Clone() ChatFolders {
	return ChatFolders{
		Folders: append([]ChatFolder{}, folders.Folders...),
		Filed:   cloneNames(folders.Filed),
		Sorts:   cloneNames(folders.Sorts),
	}
}

func cloneNames(names map[string]string) map[string]string {
	if names == nil {
		return map[string]string{}
	}
	return maps.Clone(names)
}

func (folders ChatFolders) Equal(other ChatFolders) bool {
	return slices.Equal(folders.Folders, other.Folders) && maps.Equal(folders.Filed, other.Filed) && maps.Equal(folders.Sorts, other.Sorts)
}

// Of are a project's folders, in order.
func (folders ChatFolders) Of(project string) []ChatFolder {
	var of []ChatFolder
	for _, folder := range folders.Folders {
		if folder.Project == project {
			of = append(of, folder)
		}
	}
	return of
}

// In is the folder of that ID, when it is one of the project's.
func (folders ChatFolders) In(project, id string) (ChatFolder, bool) {
	at := folders.index(id)
	if at < 0 || folders.Folders[at].Project != project {
		return ChatFolder{}, false
	}
	return folders.Folders[at], true
}

// SortOf is how a project's chats sort.
func (folders ChatFolders) SortOf(project string) string {
	return cmp.Or(folders.Sorts[project], SortRecent)
}

func (folders ChatFolders) index(id string) int {
	return slices.IndexFunc(folders.Folders, func(folder ChatFolder) bool { return folder.ID == id })
}

// apply makes a change to the folders; it says whether change is one.
func (folders *ChatFolders) apply(change SidebarChange) (bool, error) {
	at := folders.index(change.Folder)
	switch change.Action {
	case "addFolder", "sort":
	case "editFolder", "removeFolder", "moveFolder":
		if at < 0 {
			return true, fmt.Errorf("This folder no longer exists")
		}
	case "file":
		if at < 0 && change.Folder != "" {
			return true, fmt.Errorf("This folder no longer exists")
		}
	default:
		return false, nil
	}
	name := CleanChatTitle(change.Name)
	switch change.Action {
	case "addFolder", "editFolder":
		if name == "" {
			return true, fmt.Errorf("A folder needs a name")
		}
		if !slices.Contains(FolderColors, change.Color) {
			return true, fmt.Errorf("Unknown folder colour")
		}
	case "file", "sort":
		if change.Key == "" {
			return true, fmt.Errorf("Say which project or chat")
		}
	}
	switch change.Action {
	case "addFolder":
		if !strings.HasPrefix(change.Key, ProjectKey("")) {
			return true, fmt.Errorf("Say which project")
		}
		folder := ChatFolder{ID: core.Identifier()[:12], Project: change.Key, Name: name, Color: change.Color}
		folders.Folders = append(folders.Folders, folder)
		if change.Chat != "" {
			folders.file(change.Chat, folder.ID)
		}
	case "editFolder":
		folders.Folders[at].Name, folders.Folders[at].Color = name, change.Color
	case "removeFolder": // its chats stay, in no folder
		folders.Folders = slices.Delete(folders.Folders, at, at+1)
		maps.DeleteFunc(folders.Filed, func(_, id string) bool { return id == change.Folder })
	case "moveFolder":
		folders.move(at, change.To)
	case "file":
		folders.file(change.Key, change.Folder)
	case "sort":
		switch change.Sort {
		case SortRecent:
			delete(folders.Sorts, change.Key)
		case SortName, SortCreated:
			if folders.Sorts == nil {
				folders.Sorts = map[string]string{}
			}
			folders.Sorts[change.Key] = change.Sort
		default:
			return true, fmt.Errorf("Unknown sort")
		}
	}
	return true, nil
}

// file puts a chat in a folder, or in none ("").
func (folders *ChatFolders) file(chat, folder string) {
	if folder == "" {
		delete(folders.Filed, chat)
		return
	}
	if folders.Filed == nil {
		folders.Filed = map[string]string{}
	}
	folders.Filed[chat] = folder
}

// FileNew puts a chat just made in the folder it was started in, when that
// is still one of its project's: the chat is made all the same.
func (folders *ChatFolders) FileNew(chat, project, folder string) {
	if _, ok := folders.In(project, folder); ok {
		folders.file(chat, folder)
	}
}

// move puts the folder at index at to place to among its project's; the
// other projects' keep their places.
func (folders *ChatFolders) move(at, to int) {
	project := folders.Folders[at].Project
	var ids []string
	byID := map[string]ChatFolder{}
	for _, folder := range folders.Of(project) {
		ids, byID[folder.ID] = append(ids, folder.ID), folder
	}
	ids = ReorderKeys(ids, folders.Folders[at].ID, to)
	for i, folder := range folders.Folders {
		if folder.Project == project {
			folders.Folders[i], ids = byID[ids[0]], ids[1:]
		}
	}
}

// Forget drops chats deleted, or gone to another device.
func (folders *ChatFolders) Forget(chats ...string) {
	for _, chat := range chats {
		delete(folders.Filed, ChatKey(chat))
	}
}

// MoveProjects follows the projects at path, and under it, renamed
// (destination) or removed ("").
func (folders *ChatFolders) MoveProjects(path, destination string) {
	folders.moveProjects(func(key string) (string, bool) {
		project, ok := strings.CutPrefix(key, ProjectKey(""))
		if !ok || !ProjectWithin(path, project) {
			return key, true
		}
		return ProjectKey(MovedProject(path, destination, project)), destination != ""
	})
}

// RemoveProject drops the folders and the sort of the project of that key.
func (folders *ChatFolders) RemoveProject(project string) {
	folders.moveProjects(func(key string) (string, bool) { return key, key != project })
}

// moveProjects gives each project's folders and sort the key moved returns,
// and drops them when it says false.
func (folders *ChatFolders) moveProjects(moved func(key string) (string, bool)) {
	var kept []ChatFolder
	gone := map[string]bool{}
	for _, folder := range folders.Folders {
		if key, keep := moved(folder.Project); keep {
			folder.Project = key
			kept = append(kept, folder)
		} else {
			gone[folder.ID] = true
		}
	}
	folders.Folders = kept
	maps.DeleteFunc(folders.Filed, func(_, id string) bool { return gone[id] })
	if len(folders.Sorts) > 0 {
		sorts := make(map[string]string, len(folders.Sorts))
		for project, sort := range folders.Sorts {
			if key, keep := moved(project); keep {
				sorts[key] = sort
			}
		}
		folders.Sorts = sorts
	}
}

// CompareTitles orders two chats by title as a reader does: neither case
// nor accents count, and "Part 2" comes before "Part 10".
func CompareTitles(a, b string) int {
	left, right := titleKey(a), titleKey(b)
	for len(left) > 0 && len(right) > 0 {
		if isDigit(left[0]) && isDigit(right[0]) {
			var x, y []rune
			x, left = cutNumber(left)
			y, right = cutNumber(right)
			if order := cmp.Or(cmp.Compare(len(x), len(y)), slices.Compare(x, y)); order != 0 {
				return order
			}
			continue
		}
		if order := cmp.Compare(left[0], right[0]); order != 0 {
			return order
		}
		left, right = left[1:], right[1:]
	}
	return cmp.Compare(len(left), len(right))
}

// titleKey is a title in lower case, without its accents.
func titleKey(title string) []rune {
	var key []rune
	for _, r := range norm.NFD.String(title) {
		if !unicode.Is(unicode.Mn, r) {
			key = append(key, unicode.ToLower(r))
		}
	}
	return key
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// cutNumber cuts the number text starts with, without its leading zeros.
func cutNumber(text []rune) (number, rest []rune) {
	end := 0
	for end < len(text) && isDigit(text[end]) {
		end++
	}
	number, rest = text[:end], text[end:]
	for len(number) > 1 && number[0] == '0' {
		number = number[1:]
	}
	return number, rest
}
