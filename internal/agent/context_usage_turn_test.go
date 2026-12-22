// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"testing"
)

// Claude Code gives the window by category during a turn too: one that
// fails has it all the same.
func TestClaudeContextUsageDuringTheTurn(t *testing.T) {
	fakeClaude(t, `    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s","apiKeySource":"none"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","usage":{"input_tokens":900},"content":[{"type":"text","text":"Working."}]}}'
    ;;
  *'"1loop-context-turn"'*)
    printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"1loop-context-turn","response":{"totalTokens":900,"maxTokens":1000,"rawMaxTokens":1000,"categories":[{"id":"skills","name":"Skills","tokens":900,"kind":"used"}]}}}'
    printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"broken","session_id":"s"}'`)
	var counted *ContextUsage
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	err := (&App{}).runClaudeCode(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, inbox, func(kind string, value any) {
		if kind == "context_usage" {
			usage := value.(ContextUsage)
			counted = &usage
		}
	})
	if err == nil {
		t.Error("the turn did not fail")
	}
	if counted == nil || counted.Used != 900 || counted.Provider != "claudecode" {
		t.Errorf("counted %+v", counted)
	}
}
