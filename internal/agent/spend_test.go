// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"1loop/internal/usage"
)

// spendingAgy is a fake agy that counts its tokens as the real one does
// (1.6.7): after each model call, then again in the prompt's answer. The
// prompt says how it ends.
func spendingAgy(t *testing.T) (envPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	envPath = filepath.Join(bin, "env")
	script := `#!/usr/bin/env python3
import json, os, sys
open("` + envPath + `", "a").write(os.environ.get("AGY_CLI_AUTO_COMPACT_OVERRIDE", "none") + "\n")
def send(**o):
    sys.stdout.write(json.dumps(dict(jsonrpc="2.0", **o)) + "\n"); sys.stdout.flush()
def spent(n):
    return {"inputTokens": n, "outputTokens": 5, "cachedReadTokens": 7, "cachedWriteTokens": 0, "thoughtTokens": 2}
def update(**u):
    send(method="session/update", params={"sessionId": "s", "update": u})
prompt = text = None
for line in sys.stdin:
    msg = json.loads(line)
    method, mid = msg.get("method"), msg.get("id")
    if method == "initialize":
        send(id=mid, result={"protocolVersion": 1, "agentCapabilities": {}})
    elif method in ("session/new", "session/resume"):
        send(id=mid, result={"sessionId": "s"})
    elif method == "session/prompt":
        prompt, text = mid, msg["params"]["prompt"][0]["text"]
        update(sessionUpdate="usage_update", used=1007, _meta={"antigravity": {"turnUsage": spent(900)}})
        update(sessionUpdate="agent_message_chunk", content={"type": "text", "text": "answer"})
        if "please fail" in text:
            send(id=mid, error={"code": 1, "message": "it broke"})
        elif "no count" in text:
            send(id=mid, result={"stopReason": "end_turn"})
        elif "please stop" not in text:
            send(id=mid, result={"stopReason": "end_turn", "usage": spent(1000)})
    elif method == "session/cancel":
        if "silently" not in text:
            send(id=prompt, result={"stopReason": "cancelled", "usage": spent(1500)})
    elif mid is not None:
        send(id=mid, result={})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return envPath
}

var noInbox = Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}

// What a Gemini turn used is counted once, however the turn ends: nothing
// was when it was stopped or failed.
func TestAntigravityUsageHoweverTheTurnEnds(t *testing.T) {
	spendingAgy(t)
	for _, test := range []struct {
		prompt string
		input  int
	}{
		{"hello", 1000},
		{"please fail", 900},
		{"please stop", 1500},         // with the call the stop cut off
		{"please stop silently", 900}, // an agy that no longer answers
	} {
		t.Run(test.prompt, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ledger := usage.Open("")
			cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir(), Usage: &UsageTag{Ledger: ledger, Chat: "c"}}
			emit := func(kind string, _ any) {
				if kind == "delta" && strings.Contains(test.prompt, "stop") {
					cancel()
				}
			}
			start := time.Now()
			err := (&App{}).runAntigravity(ctx, cfg, []Message{{Role: "user", Content: test.prompt}}, noInbox, emit)
			if (err == nil) != (test.prompt == "hello") || strings.Contains(test.prompt, "stop") && !errors.Is(err, context.Canceled) {
				t.Fatalf("ended with %v", err)
			}
			if took := time.Since(start); took > 15*time.Second {
				t.Errorf("took %s", took)
			}
			records := ledger.Between(time.Time{}, time.Time{})
			if len(records) != 1 || records[0].Tokens != (usage.Tokens{Input: test.input, Output: 5, CacheRead: 7, Reasoning: 2}) {
				t.Errorf("counted %+v", records)
			}
		})
	}
}

// A prompt that ends without its count keeps the last one seen, and the next
// prompt of the turn does not replace it.
func TestAntigravityUsageOfAPromptWithoutACount(t *testing.T) {
	spendingAgy(t)
	ledger := usage.Open("")
	cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir(), Usage: &UsageTag{Ledger: ledger, Chat: "c"}}
	queued := []Message{{Role: "user", Content: "hello"}}
	inbox := noInbox
	inbox.Next = func() (next Message, ok bool) {
		if len(queued) > 0 {
			next, ok, queued = queued[0], true, nil
		}
		return
	}
	if err := (&App{}).runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "no count"}}, inbox, func(string, any) {}); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, record := range ledger.Between(time.Time{}, time.Time{}) {
		total += record.Input
	}
	if total != 1900 {
		t.Errorf("counted %d input tokens, want 900 + 1000", total)
	}
}

// Both agents that run their own loop are given the compaction limit the user
// wrote, and nothing otherwise: their own default applies, and its updates.
func TestHarnessesGetTheCompactionLimit(t *testing.T) {
	envPath := spendingAgy(t)
	dir := fakeClaude(t, `    printf '%s\n' "${CLAUDE_CODE_AUTO_COMPACT_WINDOW:-none}" >> "$(dirname "$0")/env"
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s","apiKeySource":"none"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude","content":[{"type":"text","text":"ok"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s"}'`)
	for _, test := range []struct {
		provider, model string
		setting         int
		want            string
	}{
		{"claudecode", "claude-opus-5-6", 0, "none"},
		{"claudecode", "claude-opus-5-6", 400000, "400000"},
		{"claudecode", "claude-haiku-5-5", 0, "none"},
		{"antigravity", "gemini-4-neon", 0, "none"},
		{"antigravity", "gemini-4-neon", 500000, "500000"},
		{"antigravity", "gemini-4-neon", 50000, "none"},      // saved while the setting was ignored: too low for agy
		{"antigravity", "claude-opus-5-5", 500000, "160000"}, // a 200K window: room is left in it
	} {
		cfg := Config{Provider: test.provider, ConnectionID: "spend-" + test.provider, Model: test.model, CompactAt: test.setting, Workspace: t.TempDir()}
		path, run := envPath, (&App{}).runAntigravity
		if test.provider == "claudecode" {
			path, run = filepath.Join(dir, "env"), (&App{}).runClaudeCode
		}
		_ = os.Remove(path)
		if err := run(context.Background(), cfg, []Message{{Role: "user", Content: "hello"}}, noInbox, func(string, any) {}); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		if strings.TrimSpace(string(got)) != test.want {
			t.Errorf("%s %s with %d: given %q, want %s", test.provider, test.model, test.setting, got, test.want)
		}
	}
}

func TestCompactLimitByProvider(t *testing.T) {
	for _, test := range []struct {
		provider string
		limit    int
		ok       bool
	}{{"antigravity", 300000, true}, {"antigravity", 50000, false}, {"antigravity", 0, true}, {"claudecode", 99999, false}, {"openrouter", 50000, true}, {"openrouter", 1000001, false}} {
		conn := Connection{Provider: test.provider}
		if err := conn.SetCompactLimit("m", test.limit); (err == nil) != test.ok {
			t.Errorf("%s %d: %v", test.provider, test.limit, err)
		}
	}
	// A process kept for the chat's next turn does not keep an old limit.
	a, b := Config{Provider: "antigravity", Model: "gemini-4-neon"}, Config{Provider: "antigravity", Model: "gemini-4-neon", CompactAt: 300000}
	if agyProcessKey(a, "p", "", "") == agyProcessKey(b, "p", "", "") {
		t.Error("agy keeps its old limit")
	}
}

// A model that takes over after a usage limit has its own setting, not the
// one of the model before it.
func TestResumeTakesTheModelsOwnCompactLimit(t *testing.T) {
	current := Config{Provider: "openrouter", Model: "m", CompactAt: 50000}
	conn := Connection{ID: "c", Provider: "claudecode", ModelOptions: map[string]ModelPreferences{"set": {CompactAt: 400000}}}
	for model, want := range map[string]int{"set": 400000, "unset": 0} {
		if got := ResumeConfig(current, ModelChoice{Connection: conn, ID: model}, "", "").CompactAt; got != want {
			t.Errorf("%s: compacted at %d, want %d", model, got, want)
		}
	}
}

// A prompt sent to an agy that has just left ends at once: nothing would
// ever answer it, and a stop no longer cuts it off.
func TestPromptToAnAgyThatLeft(t *testing.T) {
	conn := &acpConn{stdin: discardCloser{}, resps: map[string]chan acpMessage{}, readDone: make(chan struct{})}
	conn.readLoop(strings.NewReader(""))
	done := make(chan error, 1)
	go func() {
		_, err := conn.call(context.WithoutCancel(context.Background()), "session/prompt", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("answered by nobody")
		}
	case <-time.After(3 * time.Second):
		t.Error("the prompt waits forever")
	}
}

type discardCloser struct{}

func (discardCloser) Write(data []byte) (int, error) { return len(data), nil }
func (discardCloser) Close() error                   { return nil }

// Back to an agent with its session, what happened meanwhile goes as it is
// only when it does not fill the context up to its compaction by itself.
func TestHandoffLeavesRoomBeforeCompaction(t *testing.T) {
	for _, provider := range []string{"claudecode", "antigravity"} {
		next := Config{Provider: provider, ConnectionID: "room", Model: "gemini-4-neon", CompactAt: 250000} // a 1M window
		next.Session, next.SessionMark = "s", 1
		if provider == "antigravity" {
			next.Session = agySessionPrefix + "s"
		}
		plan := func(tokens int) HandoffPlan {
			items := []ChatItem{{Kind: "user", Text: "seen"}, {Kind: "assistant", Text: strings.Repeat("word", tokens)}}
			return PlanHandoff(nil, next, nil, items, "A", "B")
		}
		if got := plan(50000); got.AsIsProblem != "" || got.Recommended.Mode != "as_is" {
			t.Errorf("%s: 50K tokens refused: %q", provider, got.AsIsProblem)
		}
		if got := plan(210000); got.AsIsProblem == "" || got.Recommended.Mode != "summary" {
			t.Errorf("%s: 210K tokens sent as they are", provider)
		}
	}
}

// A question asked while an older list stands open is not taken for leave to
// start its steps again; a list the run worked on still has to be finished.
func TestTodoCheckAfterAQuestion(t *testing.T) {
	cfg := Config{Todo: &TodoState{items: []TodoItem{{ID: "a", Text: "build it", Status: "in_progress"}}}}
	var asked, worked todoWatch
	asked.observe("read_file")
	if text := asked.endReminder(cfg); !strings.Contains(text, "your answer is enough: end the turn now") || !strings.Contains(text, "build it") {
		t.Errorf("after a question: %q", text)
	}
	worked.observe("mcp__1loop_todo__update_todo")
	worked.observe("shell")
	if text := worked.endReminder(cfg); strings.Contains(text, "your answer is enough") || !strings.Contains(text, "the user asked for all of it") {
		t.Errorf("after work on the list: %q", text)
	}
}

// The summaries and names an agent writes for 1loop are counted too.
func TestHandoffNotesAreCounted(t *testing.T) {
	spendingAgy(t)
	fakeClaude(t, `    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude-opus-5-6","usage":{"input_tokens":1000,"output_tokens":5,"cache_read_input_tokens":7},"content":[{"type":"text","text":"ok"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s"}'`)
	for _, provider := range []string{"claudecode", "antigravity"} {
		ledger := usage.Open("")
		cfg := Config{Provider: provider, Model: "default", Workspace: t.TempDir(), Usage: &UsageTag{Ledger: ledger, Chat: "c"}}
		if _, err := (&App{}).NameChat(context.Background(), cfg, Message{Role: "user", Content: "hello there"}); err != nil {
			t.Fatal(err)
		}
		next := Config{Provider: "openrouter", Model: "m", Usage: cfg.Usage}
		previous := cfg
		previous.Usage = nil // as the hosts give it
		previous.Session = "s"
		if provider == "antigravity" {
			previous.Session = agySessionPrefix + "s"
		}
		plan := PlanHandoff(&previous, next, []Message{{Role: "user", Content: "hi"}}, nil, "A", "B")
		if _, err := (&App{}).ApplyHandoff(context.Background(), &previous, next, []Message{{Role: "user", Content: "hi"}}, HandoffChoice{Mode: "summary", Summarizer: "previous", Level: LevelEverything}, plan, func(string, any) {}); err != nil {
			t.Fatal(err)
		}
		records := ledger.Between(time.Time{}, time.Time{})
		if len(records) != 2 || records[0].Tokens.Input != 1000 || records[1].Tokens.Input != 1000 {
			t.Errorf("%s: counted %+v", provider, records)
		}
	}
}
