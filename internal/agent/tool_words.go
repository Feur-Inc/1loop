// SPDX-License-Identifier: MPL-2.0

package agent

// What a run of tool calls did, in a few words, for the line that stands
// for all of them: "Edited 2 files, ran 4 commands, looked at 3 images".

import (
	"fmt"
	"strings"
)

// toolKind is a sort of call: what it did once, and several times. A kind
// with %d counts; the others say how many times when it is more than one.
type toolKind struct{ one, many string }

var (
	editedFiles   = toolKind{"edited 1 file", "edited %d files"}
	readFiles     = toolKind{"read 1 file", "read %d files"}
	lookedAt      = toolKind{"looked at 1 image", "looked at %d images"}
	listedFolders = toolKind{"listed 1 folder", "listed %d folders"}
	ranCommands   = toolKind{"ran 1 command", "ran %d commands"}
	ranAgents     = toolKind{"ran 1 agent", "ran %d agents"}
	searched      = toolKind{"searched", "searched %d times"}
	searchedWeb   = toolKind{"searched the web", "searched the web %d times"}
	readPages     = toolKind{"read 1 web page", "read %d web pages"}
	usedBrowser   = toolKind{"used the browser", "used the browser %d times"}
	usedTerminal  = toolKind{"used the terminal", "used the terminal %d times"}
	usedComputer  = toolKind{"used the computer", "used the computer %d times"}
	usedPhone     = toolKind{"used the phone", "used the phone %d times"}
	updatedTasks  = toolKind{"updated the tasks", "updated the tasks"}
	remindedTasks = toolKind{"reminded of the tasks", "reminded of the tasks"}
	otherActions  = toolKind{"1 other action", "%d other actions"}
)

// loopTools begins the names of 1loop's own tools in Claude Code's calls.
const loopTools = "mcp__1loop_todo__"

func toolKindOf(item ChatItem) toolKind {
	item.Tool = strings.TrimPrefix(item.Tool, loopTools)
	switch {
	case TodoNote(item):
		return remindedTasks
	case ReadsImage(item):
		return lookedAt
	case TodoTool(item.Tool):
		return updatedTasks
	case strings.HasPrefix(item.Tool, "browser_"):
		return usedBrowser
	case strings.HasPrefix(item.Tool, "terminal_"):
		return usedTerminal
	case PhoneTool(item.Tool):
		return usedPhone
	}
	switch item.Tool {
	case "edit_file", "apply_patch":
		return editedFiles
	case "read_file":
		return readFiles
	case "list_directory":
		return listedFolders
	case "shell", "adb_shell":
		return ranCommands
	case "search_files", "Grep", "Glob":
		return searched
	case "web_search", "WebSearch":
		return searchedWeb
	case "WebFetch":
		return readPages
	case "Task", "Agent":
		return ranAgents
	case "computer_use":
		return usedComputer
	}
	return otherActions
}

// SummarizeTools says what the calls did, the first sort of them first. A
// file edited or read several times counts once, and a reminder of the TODO
// list is only told of when there is nothing else.
func SummarizeTools(items []ChatItem) string {
	var order []toolKind
	counts := map[toolKind]int{}
	files := map[toolKind]map[string]bool{editedFiles: {}, readFiles: {}, lookedAt: {}}
	for _, item := range items {
		kind := toolKindOf(item)
		if _, met := counts[kind]; !met {
			counts[kind] = 0
			if kind != otherActions && kind != remindedTasks {
				order = append(order, kind)
			}
		}
		paths := []string{""}
		if seen := files[kind]; seen != nil {
			if strings.TrimPrefix(item.Tool, loopTools) == "apply_patch" {
				paths = patchPaths(item.Args)
			} else {
				paths[0], _, _ = ToolArgs(item.Args)
			}
			if len(paths) == 0 || paths[0] == "" { // rows saved before arguments were kept
				paths = []string{diffPath(item.Diff)}
			}
			for _, path := range paths {
				if !seen[path] {
					seen[path] = true
					counts[kind]++
				}
			}
			continue
		}
		counts[kind]++
	}
	if counts[otherActions] > 0 { // last, whenever they were made
		order = append(order, otherActions)
	}
	if len(order) == 0 && counts[remindedTasks] > 0 {
		order = append(order, remindedTasks)
	}
	words := make([]string, len(order))
	for i, kind := range order {
		words[i] = kind.one
		if n := counts[kind]; n > 1 {
			words[i] = kind.many
			if strings.Contains(kind.many, "%d") {
				words[i] = fmt.Sprintf(kind.many, n)
			}
		}
	}
	text := strings.Join(words, ", ")
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
