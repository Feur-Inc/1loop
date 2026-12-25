// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// claudeUpdateRun plays one turn of Claude Code 2.1.357: a thinking block
// with no text, one with text, a tool call, then the answer. It returns the
// messages shown, the activity states and the assistant texts kept in the
// history.
func claudeUpdateRun(t *testing.T, model string, partial bool) (shown, states, kept []string) {
	t.Helper()
	var script strings.Builder
	line := func(text string) { fmt.Fprintf(&script, "    printf '%%s\\n' '%s'\n", text) }
	stream := func(event string) {
		if partial {
			line(`{"type":"stream_event","parent_tool_use_id":null,"event":` + event + `}`)
		}
	}
	message := func(block string) {
		line(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m","model":"` + model + `","content":[` + block + `]}}`)
	}
	line(`{"type":"system","subtype":"init","session_id":"s-updates","apiKeySource":"none"}`)
	stream(`{"type":"message_start","message":{"id":"m","model":"` + model + `","content":[]}}`)
	stream(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`)
	stream(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}`)
	stream(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"c2lnMA=="}}`)
	message(`{"type":"thinking","thinking":"","signature":"c2lnMA=="}`)
	stream(`{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":"","signature":""}}`)
	stream(`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"The build takes "}}`)
	stream(`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"23 s now."}}`)
	stream(`{"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"c2lnMQ=="}}`)
	message(`{"type":"thinking","thinking":"The build takes 23 s now.","signature":"c2lnMQ=="}`)
	stream(`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}}`)
	message(`{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"echo hi"}}`)
	line(`{"type":"user","parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"hi"}]}}`)
	stream(`{"type":"message_start","message":{"id":"m2","model":"` + model + `","content":[]}}`)
	stream(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"All done."}}`)
	message(`{"type":"text","text":"All done."}`)
	line(`{"type":"result","subtype":"success","is_error":false,"result":"All done.","session_id":"s-updates"}`)
	// Answers the context request that follows, which the run waits for.
	script.WriteString("    IFS= read -r line\n")
	line(`{"type":"control_response","response":{"subtype":"success","request_id":"1loop-context","response":{}}}`)
	fakeClaude(t, script.String())

	var current strings.Builder
	emit := func(event string, value any) {
		switch event {
		case "delta":
			current.WriteString(value.(string))
		case "message_end":
			shown = append(shown, current.String())
			current.Reset()
		case "tool":
			shown = append(shown, "[tool]")
		case "activity":
			states = append(states, value.(Activity).State)
		case "history":
			kept = nil
			for _, message := range value.([]Message) {
				if message.Role == "assistant" && message.Content != "" {
					kept = append(kept, message.Content)
				}
			}
		}
	}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := (&App{}).runClaudeCode(context.Background(), cfg, []Message{{Role: "user", Content: "is it moving?"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if current.Len() > 0 {
		t.Errorf("text left without its end: %q", current.String())
	}
	return shown, states, kept
}

// What Claude writes between two tool calls comes as a thinking block with
// text: the chat shows it once, before the tool call, and keeps it.
func TestClaudeProgressUpdatesShown(t *testing.T) {
	for _, partial := range []bool{true, false} {
		t.Run(fmt.Sprintf("partial=%v", partial), func(t *testing.T) {
			shown, states, kept := claudeUpdateRun(t, "claude-opus-5-6", partial)
			if want := []string{"The build takes 23 s now.", "[tool]", "All done."}; !reflect.DeepEqual(shown, want) {
				t.Errorf("shown %q, want %q", shown, want)
			}
			if want := []string{"The build takes 23 s now.", "All done."}; !reflect.DeepEqual(kept, want) {
				t.Errorf("history %q, want %q", kept, want)
			}
			if partial && !strings.Contains(strings.Join(states, " "), "think") {
				t.Errorf("the empty thinking block was not announced: %q", states)
			}
		})
	}
}

// The models before Opus 4.7 summarize their reasoning there: still hidden.
func TestClaudeReasoningSummariesHidden(t *testing.T) {
	for _, partial := range []bool{true, false} {
		t.Run(fmt.Sprintf("partial=%v", partial), func(t *testing.T) {
			shown, _, kept := claudeUpdateRun(t, "claude-haiku-4-5-20251001", partial)
			if want := []string{"[tool]", "All done."}; !reflect.DeepEqual(shown, want) {
				t.Errorf("shown %q, want %q", shown, want)
			}
			if want := []string{"All done."}; !reflect.DeepEqual(kept, want) {
				t.Errorf("history %q, want %q", kept, want)
			}
		})
	}
}

func TestClaudeSummarizesReasoning(t *testing.T) {
	for model, want := range map[string]bool{
		"claude-3-7-sonnet-20250219": true,
		"claude-opus-4-20250514":     true,
		"claude-opus-4-1-20250805":   true,
		"claude-haiku-4-5-20251001":  true,
		"claude-sonnet-4-6":          true,
		"claude-opus-4-6[1m]":        true,
		"claude-opus-4-7":            false,
		"claude-opus-4-8":            false,
		"claude-opus-5":              false,
		"claude-opus-5-6":            false,
		"claude-opus-5-6[1m]":        false,
		"claude-sonnet-5-5":          false,
		"claude-haiku-5-5":           false,
		"claude-fable-5-2":           false,
		"":                           false,
	} {
		if got := claudeSummarizesReasoning(model); got != want {
			t.Errorf("claudeSummarizesReasoning(%q) = %v, want %v", model, got, want)
		}
	}
}
