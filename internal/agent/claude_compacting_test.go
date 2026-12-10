// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"testing"
)

// While Claude Code compacts its context, the chat says so: its "compacting"
// status shows the compact activity until the status clears, not only the
// note once it is over.
func TestClaudeCompactingShows(t *testing.T) {
	fakeClaude(t, `    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-compact","apiKeySource":"none"}'
    printf '%s\n' '{"type":"system","subtype":"status","status":"compacting"}'
    printf '%s\n' '{"type":"system","subtype":"status","status":null,"compact_result":"success"}'
    printf '%s\n' '{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto"}}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-compact"}'`)
	var states []string
	emit := func(event string, value any) {
		if activity, ok := value.(Activity); ok && event == "activity" {
			states = append(states, activity.State)
		}
	}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := (&App{}).runClaudeCode(context.Background(), cfg, []Message{{Role: "user", Content: "work"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	compact := -1
	for i, state := range states {
		if state == "compact" {
			compact = i
			break
		}
	}
	if compact < 0 {
		t.Fatalf("the compaction was not shown: %v", states)
	}
	if compact+1 >= len(states) || states[compact+1] == "compact" {
		t.Errorf("the compaction did not end: %v", states)
	}
}
