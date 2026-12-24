// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func runFlagged(t *testing.T, script string) (items []ChatItem, deltas string, err error) {
	t.Helper()
	fakeClaude(t, `    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-flag","apiKeySource":"none"}'
`+script)
	emit := func(event string, value any) {
		switch event {
		case "model_flag":
			items = append(items, value.(ChatItem))
		case "delta":
			deltas += value.(string)
		}
	}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "opus", Workspace: t.TempDir()}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	err = (&App{}).runClaudeCode(context.Background(), cfg, []Message{{Role: "user", Content: "work"}}, inbox, emit)
	return items, deltas, err
}

// Another model answered a flagged request: the chat says which, and why.
func TestClaudeSwitchesModelOnFlag(t *testing.T) {
	items, deltas, err := runFlagged(t, `    printf '%s\n' '{"type":"system","subtype":"model_refusal_fallback","trigger":"refusal","direction":"retry","scope":"session","original_model":"claude-opus-5-6","fallback_model":"claude-opus-5-5","request_id":null,"api_refusal_category":"frontier_llm","content":"x"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude-opus-5-5","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-flag"}'`)
	if err != nil || deltas != "done" {
		t.Fatalf("answer %q, error %v", deltas, err)
	}
	if len(items) != 1 || items[0].Flag == nil || items[0].Flag.Fallback != "claude-opus-5-5" || items[0].Flag.Local {
		t.Fatalf("items %+v", items)
	}
	if want := "Opus 5.6's safeguards flagged this message (frontier AI development). Claude Code continues with Opus 5.5."; items[0].Text != want {
		t.Errorf("got %q, want %q", items[0].Text, want)
	}
}

// No model answered: the turn ends on the flag, told once, whether Claude
// Code sent its system message or only the words.
func TestClaudeStopsOnFlag(t *testing.T) {
	words := `API Error: Opus 5.6'\''s safeguards flagged this session. Details: [frontier_llm]`
	spoken := `    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"<synthetic>","content":[{"type":"text","text":"` + words + `"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"` + words + `","session_id":"s-flag"}'`
	notice := `    printf '%s\n' '{"type":"system","subtype":"model_refusal_no_fallback","original_model":"claude-opus-5-6","request_id":null,"api_refusal_category":"frontier_llm","content":"x"}'
`
	for name, script := range map[string]string{"words": spoken, "system message": notice + spoken} {
		t.Run(name, func(t *testing.T) {
			_, deltas, err := runFlagged(t, script)
			var flagged *FlaggedError
			if !errors.As(err, &flagged) || flagged.Flag != (ModelFlag{Model: "claude-opus-5-6", Category: "frontier_llm"}) {
				t.Fatalf("error %#v", err)
			}
			if deltas != "" {
				t.Errorf("also shown as an answer: %q", deltas)
			}
			if item := FailureItem(err); item.Flag == nil || item.Flag.Alternative() != "claude-opus-5-5" {
				t.Errorf("item %+v", item)
			}
		})
	}
}

// A subagent's refusal does not fail a turn that was answered.
func TestSubagentFlagKeepsTheTurn(t *testing.T) {
	_, deltas, err := runFlagged(t, `    printf '%s\n' '{"type":"system","subtype":"model_refusal_no_fallback","original_model":"claude-opus-5","api_refusal_category":"bio","content":"x"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude-opus-5-6","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-flag"}'`)
	if err != nil || deltas != "done" {
		t.Fatalf("answer %q, error %v", deltas, err)
	}
}

// Nor is it the reason of a turn that failed on something else later.
func TestSubagentFlagIsNotALaterError(t *testing.T) {
	_, _, err := runFlagged(t, `    printf '%s\n' '{"type":"system","subtype":"model_refusal_no_fallback","original_model":"claude-opus-5","api_refusal_category":"bio","content":"x"}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"API Error: 500 Internal server error","session_id":"s-flag"}'`)
	var flagged *FlaggedError
	if err == nil || errors.As(err, &flagged) || !strings.Contains(err.Error(), "500") {
		t.Fatalf("error %#v", err)
	}
	// Without words, the refusal is all there is to tell.
	_, _, err = runFlagged(t, `    printf '%s\n' '{"type":"system","subtype":"model_refusal_no_fallback","original_model":"claude-opus-5","api_refusal_category":"bio","content":"x"}'
    printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"s-flag"}'`)
	if !errors.As(err, &flagged) {
		t.Fatalf("error %#v", err)
	}
}

func TestModelNameAndAlternative(t *testing.T) {
	for id, want := range map[string]string{"claude-opus-5-6": "Opus 5.6", "claude-opus-5": "Opus 5", "claude-opus-5-5[1m]": "Opus 5.5", "claude-haiku-4-5-20251001": "Haiku 4.5", "mock": "mock"} {
		if got := ModelName(id); got != want {
			t.Errorf("%s: got %q, want %q", id, got, want)
		}
	}
	for flag, want := range map[ModelFlag]string{
		{Model: "claude-opus-5-6", Category: "cyber"}: "claude-opus-4-8",
		{Model: "claude-opus-5-6"}:                    "claude-opus-5-5",
		{Model: "claude-opus-5", Category: "bio"}:     "",
		{Model: "claude-haiku-5-5"}:                   "",
	} {
		if got := flag.Alternative(); got != want {
			t.Errorf("%+v: got %q, want %q", flag, got, want)
		}
	}
}
