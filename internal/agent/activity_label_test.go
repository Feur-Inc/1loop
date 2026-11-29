// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestActivityLabelSaysWhatIsAwaited(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		activity Activity
		want     string
	}{
		{Activity{State: "wait"}, "Waiting for the model"},
		{Activity{State: "background", Detail: "npm test\nmore"}, "Waiting for the background task “npm test”"},
		{Activity{State: "background", Detail: "2 background tasks"}, "Waiting for 2 background tasks"},
		{Activity{State: "approval", Detail: "Run make"}, "Waiting for your approval: Run make"},
		{Activity{State: "question"}, "Waiting for your answer"},
		{Activity{State: "limit", Detail: "opus", Until: now.Add(2*time.Hour + 21*time.Minute + 5*time.Second)}, "Waiting for usage on opus to come back: 2 h 21 min 05 s left"},
		{Activity{State: "limit"}, "Waiting for usage to come back"},
		{Activity{State: "call", Tool: "shell"}, "Writing a command"},
	} {
		if got := ActivityLabel(c.activity, now); got != c.want {
			t.Errorf("%+v: %q, want %q", c.activity, got, c.want)
		}
	}
}

func TestCountdownToTheSecond(t *testing.T) {
	for left, want := range map[time.Duration]string{
		44*time.Second + 200*time.Millisecond: "45 s",
		12*time.Minute + 5*time.Second:        "12 min 05 s",
		2*time.Hour + 5*time.Second:           "2 h 00 min 05 s",
		-time.Second:                          "0 s",
	} {
		if got := Countdown(left); got != want {
			t.Errorf("%v: %q, want %q", left, got, want)
		}
	}
}

// The note's "Waiting 2 h 42 min" is the time really left wherever it is
// shown, then says when usage came back.
func TestLimitNoteCountsDown(t *testing.T) {
	until := time.Date(2026, 11, 29, 21, 40, 0, 0, time.Local)
	item := ChatItem{Kind: "note", Text: limitNote("opus", 2*time.Hour+42*time.Minute), Until: until.UnixMilli()}
	if item.Text != "Rate limit reached on opus. Waiting 2 h 42 min before continuing." {
		t.Fatalf("note: %q", item.Text)
	}
	if got := LiveNoteText(item, until.Add(-(2*time.Hour + 21*time.Minute + 5*time.Second))); got != "Rate limit reached on opus. Waiting 2 h 21 min 05 s before continuing." {
		t.Errorf("during the wait: %q", got)
	}
	if got := LiveNoteText(item, until.Add(time.Second)); got != "Rate limit reached on opus. Usage came back at 21:40." {
		t.Errorf("after the wait: %q", got)
	}
	if got := LiveNoteText(ChatItem{Kind: "note", Text: "Context compacted"}, until); got != "Context compacted" {
		t.Errorf("another note: %q", got)
	}
}

// A usage limit that auto-resume waits out says so under the chat, with the
// time it ends, instead of leaving "Waiting for the model".
func TestAutoResumeWaitSaysItWaitsForUsage(t *testing.T) {
	reset := time.Now().Add(time.Hour).Unix()
	fakeClaude(t, fmt.Sprintf(`    printf '%%s\n' '{"type":"system","subtype":"init","session_id":"s-limit","apiKeySource":"none"}'
    printf '%%s\n' '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":%d}}'
    printf '%%s\n' '{"type":"result","subtype":"error","is_error":true,"result":"limit","session_id":"s-limit"}'`, reset))
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "opus", Workspace: t.TempDir(),
		AutoResume: &AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "wait"}}}}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var note *ChatItem
	var last Activity
	_ = (&App{}).Run(ctx, cfg, []Message{{Role: "user", Content: "go"}}, inbox, func(kind string, value any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "wait_note":
			item := value.(ChatItem)
			note = &item
		case "activity":
			last = value.(Activity)
			if last.State == "limit" {
				cancel() // what the wait shows is known: no need to wait an hour
			}
		}
	})
	mu.Lock()
	defer mu.Unlock()
	if note == nil || !strings.HasPrefix(note.Text, "Rate limit reached on opus. Waiting ") || note.Until/1000 != reset {
		t.Fatalf("note: %+v, want the wait ending at %d", note, reset)
	}
	if last.State != "limit" || last.Until.Unix() != reset {
		t.Fatalf("activity during the wait: %+v", last)
	}
}

// A message sent while Claude Code runs a command does not make the line
// say "Waiting for the model": the command is still what runs.
func TestSteeredMessageKeepsTheCommandLine(t *testing.T) {
	fakeClaude(t, `    if [ ! -e "$0.ran" ]; then
    : > "$0.ran"
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-run","apiKeySource":"none"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"sleep 2"}}]}}'
    sleep 1
    printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m2","model":"x","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-run"}'
    else
    printf '%s\n' '{"type":"assistant","message":{"id":"m3","model":"x","content":[{"type":"text","text":"noted"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"noted","session_id":"s-run"}'
    fi`)
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
	var running, sent atomic.Bool
	inbox := Inbox{Steer: func() []Message {
		if !running.Load() || sent.Swap(true) {
			return nil
		}
		return []Message{{Role: "user", Content: "also this"}}
	}, Next: func() (Message, bool) { return Message{}, false }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var during []string
	_ = (&App{}).runClaudeCode(ctx, cfg, []Message{{Role: "user", Content: "run it"}}, inbox, func(kind string, value any) {
		switch kind {
		case "delta":
			if value == "noted" { // the steered message is answered: the turn is over
				cancel()
			}
		case "tool_exec":
			running.Store(true)
		case "tool_result":
			running.Store(false)
		case "activity":
			if running.Load() {
				during = append(during, value.(Activity).State)
			}
		}
	})
	if !sent.Load() {
		t.Fatal("the message was never steered in")
	}
	for _, state := range during {
		if state == "wait" {
			t.Fatalf("the line said %q while the command ran: %v", "Waiting for the model", during)
		}
	}
}

// A usage limit far away is handed back at once, not retried as if the
// connection were lost ("Reconnecting (2/4)…" for two hours).
func TestFarUsageLimitIsNotRetried(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"usage limit reached","resets_in_seconds":8530}}`))
	}))
	defer server.Close()
	var notices []string
	ctx := context.WithValue(context.Background(), retryNoticeKey{}, func(text string) { notices = append(notices, text) })
	_, err := send(ctx, server.Client(), func() (*http.Request, error) { return http.NewRequest("POST", server.URL, nil) })
	var limit *RateLimitError
	if !errors.As(err, &limit) || time.Until(limit.Reset) < 2*time.Hour {
		t.Fatalf("error: %v", err)
	}
	if hits.Load() != 1 || len(notices) != 0 {
		t.Fatalf("%d requests, notices %q: want one request and no retry", hits.Load(), notices)
	}
}
