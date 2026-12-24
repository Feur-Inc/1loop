// SPDX-License-Identifier: MPL-2.0

package agent

import "testing"

func TestSummarizeTools(t *testing.T) {
	call := func(tool, args string) ChatItem { return ChatItem{Kind: "tool", Tool: tool, Args: args} }
	for _, test := range []struct {
		name  string
		items []ChatItem
		want  string
	}{
		{"none", nil, ""},
		{"the same file twice counts once", []ChatItem{
			call("edit_file", `{"path":"a.go"}`), call("shell", `{"command":"go test"}`), call("edit_file", `{"path":"a.go"}`), call("edit_file", `{"path":"b.go"}`)},
			"Edited 2 files, ran 1 command"},
		{"pictures apart from the other reads", []ChatItem{
			call("read_file", `{"path":"a.go"}`), call("read_file", `{"path":"shot.png"}`), call("read_file", `{"path":"other.png"}`)},
			"Read 1 file, looked at 2 images"},
		{"a patch counts its files", []ChatItem{
			call("apply_patch", `{"patch":"*** Begin Patch\n*** Update File: a.go\n*** Add File: b.go\n*** End Patch"}`)},
			"Edited 2 files"},
		{"a patch made through Claude Code", []ChatItem{
			call("mcp__1loop_todo__apply_patch", `{"patch":"*** Begin Patch\n*** Update File: a.go\n*** Add File: b.go\n*** End Patch"}`)},
			"Edited 2 files"},
		{"the others last", []ChatItem{
			call("recall", `{}`), call("browser_read", `{"action":"screenshot"}`), call("browser_tabs", `{"action":"list"}`), call("mcp__kicad__help", `{}`), call("Grep", `{"pattern":"x"}`)},
			"Used the browser 2 times, searched, 2 other actions"},
		{"no count for the tasks", []ChatItem{call("update_todo", `{}`), call("update_todo", `{}`)}, "Updated the tasks"},
		{"a reminder beside a call", []ChatItem{{Kind: "note", Text: TodoReminderNote}, call("shell", `{"command":"ls"}`)}, "Ran 1 command"},
		{"reminders alone", []ChatItem{{Kind: "note", Text: TodoCheckNote}, {Kind: "note", Text: TodoReminderNote}}, "Reminded of the tasks"},
	} {
		if got := SummarizeTools(test.items); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}
