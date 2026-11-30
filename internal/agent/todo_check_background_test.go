// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A turn that ends with work left in the background gets no TODO check:
// that work wakes the model, and the check would have told it to stop.
func TestTodoCheckWaitsForBackgroundWork(t *testing.T) {
	dir := fakeClaude(t, `    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-bg","apiKeySource":"none"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"sleep 600","run_in_background":true}}]}}'
    printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"started in the background"}]}}'
    printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"description":"Wait for the CI"}]}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m2","model":"x","content":[{"type":"text","text":"Waiting for the CI."}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"Waiting for the CI.","session_id":"s-bg"}'`)
	todo := &TodoState{items: []TodoItem{{ID: "a", Text: "fix the PR", Status: "in_progress"}}}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir(), Todo: todo}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = (&App{}).runClaudeCode(ctx, cfg, []Message{{Role: "user", Content: "fix it"}}, inbox, func(string, any) {})
	input, _ := os.ReadFile(filepath.Join(dir, "input.jsonl"))
	if strings.Contains(string(input), "TODO check") {
		t.Errorf("a TODO check while the background task runs: %s", input)
	}
}
