// SPDX-License-Identifier: MPL-2.0

package agent

// A conversation's items as stored, and how a tool call is described,
// shared by the desktop and the headless server (the view is internal/ui/transcript.go).

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"1loop/internal/core"
	"1loop/internal/settings"
)

type ChatItem struct {
	ID        string           `json:"id,omitempty"`    // stable prompt identity across edited versions
	Kind      string           `json:"kind"`            // user, assistant, error, note or tool
	Title     string           `json:"title,omitempty"` // tool rows saved by earlier versions
	Text      string           `json:"text"`            // the message, or a tool's output
	Images    []core.ImagePart `json:"images,omitempty"`
	Files     []FileAttachment `json:"files,omitempty"`     // user rows: the attached files, apart from the text
	Tool      string           `json:"tool,omitempty"`      // tool rows: the tool's name
	Args      string           `json:"args,omitempty"`      // tool rows: the call's JSON arguments
	Diff      string           `json:"diff,omitempty"`      // edit_file rows: the diff, once shown for approval
	Millis    int64            `json:"millis,omitempty"`    // tool rows: execution time
	Failed    string           `json:"failed,omitempty"`    // tool rows: the error, when the call failed
	From      *ChatSender      `json:"from,omitempty"`      // user and note rows: the chat that sent it (chats.go)
	Until     int64            `json:"until,omitempty"`     // note rows: when the wait they tell of ends, in Unix ms (LiveNoteText)
	Dismissed bool             `json:"dismissed,omitempty"` // wrap_up rows: the user closed the card without a reply, the model is told nothing (#869)
}

// StoppedText is the error row of a turn the user stopped, on every engine
// (#687): a stop, not a failure, so the clients draw it muted.
const StoppedText = "Response stopped."

func ToolArgs(raw string) (path, command string, creates bool) {
	var args struct {
		Path    string  `json:"path"`
		Command string  `json:"command"`
		Old     *string `json:"old_text"`
	}
	_ = json.Unmarshal([]byte(raw), &args)
	return args.Path, args.Command, args.Old != nil && *args.Old == ""
}

// imageExtensions are the files a read shows as a picture rather than text.
var imageExtensions = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true}

// ReadsImage says whether a read_file call looks at a picture: an image
// file by its name, or a read whose result kept pictures (#815).
func ReadsImage(item ChatItem) bool {
	if item.Tool != "read_file" {
		return false
	}
	if path, _, _ := ToolArgs(item.Args); imageExtensions[strings.ToLower(filepath.Ext(path))] {
		return true
	}
	return ToolImageCount(item) > 0
}

func DescribeTool(item ChatItem, running bool) (verb, target string, mono bool) {
	if TodoNote(item) {
		if item.Text == TodoCheckNote {
			return "Checked", "the task list · steps not completed", false
		}
		return "Reminded of", "the task list", false
	}
	if verb, target, mono, ok := describeAction(item, running); ok { // tool_summary.go
		return verb, target, mono
	}
	path, command, creates := ToolArgs(item.Args)
	pick := func(done, doing string) string {
		if running {
			return doing
		}
		return done
	}
	switch item.Tool {
	case "imagegen":
		var args struct{ Prompt string }
		_ = json.Unmarshal([]byte(item.Args), &args)
		return pick("Generated image", "Generating image"), FirstLine(args.Prompt), false
	case "shell":
		first, _, multi := strings.Cut(strings.TrimSpace(command), "\n")
		if multi {
			first += " …"
		}
		return pick("Ran", "Running"), first, true
	case "search_files":
		var args struct{ Pattern string }
		_ = json.Unmarshal([]byte(item.Args), &args)
		return pick("Searched", "Searching"), args.Pattern, false
	case "command_output":
		var args struct{ ID, Stream string }
		_ = json.Unmarshal([]byte(item.Args), &args)
		return pick("Read command output", "Reading command output"), args.ID + " · " + args.Stream, false
	case "read_file":
		if ReadsImage(item) {
			return pick("Looked at", "Looking at"), path, false
		}
		return pick("Read", "Reading"), path, false
	case "list_directory":
		if path == "" || path == "." {
			path = "workspace root"
		}
		return pick("Listed", "Listing"), path, false
	case "edit_file":
		if path == "" { // rows saved before arguments were kept
			path = diffPath(item.Diff)
		}
		if creates {
			return pick("Created", "Creating"), path, false
		}
		return pick("Edited", "Editing"), path, false
	case "apply_patch":
		paths := patchPaths(item.Args)
		switch len(paths) {
		case 0:
			return pick("Edited", "Editing"), diffPath(item.Diff), false
		case 1:
			return pick("Edited", "Editing"), paths[0], false
		}
		return pick("Edited", "Editing"), fmt.Sprintf("%s and %d more", paths[0], len(paths)-1), false
	}
	// A tool of another harness (Claude Code's Grep, WebFetch, Agent…):
	// its name and the argument that says what it is about.
	var args map[string]any
	_ = json.Unmarshal([]byte(item.Args), &args)
	for _, key := range []string{"pattern", "query", "url", "description", "skill", "subject", "prompt"} {
		if text, ok := args[key].(string); ok && text != "" {
			target = FirstLine(text)
			break
		}
	}
	switch item.Tool {
	case "Grep", "Glob":
		return pick("Searched", "Searching"), target, true
	case "WebSearch":
		return pick("Searched the web for", "Searching the web for"), target, false
	case "WebFetch":
		return pick("Fetched", "Fetching"), target, false
	case "Task", "Agent":
		return pick("Ran an agent:", "Running an agent:"), target, false
	case "TodoWrite", "update_todo", "mcp__1loop_todo__update_todo": // TodoTool
		return pick("Updated", "Updating"), "the task list", false
	case "wrap_up", "mcp__1loop_todo__wrap_up":
		return pick("Wrapped up", "Wrapping up"), "the turn", false
	case "recall":
		return pick("Recalled", "Recalling"), "conversation history", false
	case "checkpoint":
		return pick("Recorded", "Recording"), "a context checkpoint", false
	case "settings":
		var change struct{ Action, Key string }
		_ = json.Unmarshal([]byte(item.Args), &change)
		target = "1loop's settings"
		if setting, ok := settings.Lookup(change.Key); ok {
			target = setting.Title
		}
		if change.Action == "set" {
			return pick("Changed", "Changing"), target, false
		}
		return pick("Read", "Reading"), target, false
	case "subchat":
		var call struct{ Action, ID, Title, Brief string }
		_ = json.Unmarshal([]byte(item.Args), &call)
		switch call.Action {
		case "start":
			target = call.Title
			if target == "" {
				target = FirstLine(call.Brief)
			}
			return pick("Started a subchat:", "Starting a subchat:"), target, false
		case "message":
			return describeChatMessage(call.ID, pick)
		case "stop":
			return pick("Stopped", "Stopping"), "subchat " + call.ID, false
		}
		return pick("Checked", "Checking"), "the subchats", false
	case "chats":
		var call struct{ Action, ID string }
		_ = json.Unmarshal([]byte(item.Args), &call)
		switch call.Action {
		case "message":
			return describeChatMessage(call.ID, pick)
		case "rename":
			return pick("Renamed", "Renaming"), "this chat", false
		}
		return pick("Listed", "Listing"), "the other chats", false
	case "memory":
		var memory struct{ Action string }
		_ = json.Unmarshal([]byte(item.Args), &memory)
		target = "your preferences"
		switch memory.Action {
		case "view":
			return pick("Read", "Reading"), target, false
		case "remove":
			return pick("Removed a memory from", "Removing a memory from"), target, false
		}
		return pick("Saved a memory to", "Saving a memory to"), target, false
	}
	if target == "" {
		return pick("Used", "Using"), item.Tool, false
	}
	return pick("Used", "Using") + " " + item.Tool + ":", target, false
}

// patchPaths are the files an apply_patch call names.
func patchPaths(raw string) []string {
	var args struct{ Patch string }
	_ = json.Unmarshal([]byte(raw), &args)
	var paths []string
	for _, line := range strings.Split(args.Patch, "\n") {
		for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: "} {
			if name, ok := strings.CutPrefix(line, prefix); ok {
				paths = append(paths, strings.TrimSpace(name))
			}
		}
	}
	return paths
}

func diffPath(diff string) string {
	for _, line := range strings.SplitN(diff, "\n", 3) {
		if strings.HasPrefix(line, "+++ b/") {
			return strings.TrimPrefix(line, "+++ b/")
		}
	}
	return "file"
}

func FirstLine(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return first
}

// describeChatMessage is a message sent to another chat, in a tool row.
func describeChatMessage(id string, pick func(done, doing string) string) (verb, target string, mono bool) {
	if id == "parent" {
		return pick("Asked", "Asking"), "the parent conversation", false
	}
	return pick("Messaged", "Messaging"), "chat " + id, false
}

// What the chat says when 1loop reminds the model of its TODO list
// (todoWatch).
const (
	TodoReminderNote = "TODO reminder"
	TodoCheckNote    = "TODO check · steps not completed"
)

// TodoNote tells whether an item is one of these: the desktop shows it as a
// call, like the list's updates.
func TodoNote(item ChatItem) bool {
	return item.Kind == "note" && (item.Text == TodoReminderNote || item.Text == TodoCheckNote)
}

// TodoTool says whether a tool call updates the chat's task list: 1loop's
// own, through its MCP server, or Claude Code's TodoWrite.
func TodoTool(name string) bool {
	switch name {
	case "TodoWrite", "update_todo", "mcp__1loop_todo__update_todo":
		return true
	}
	return false
}
