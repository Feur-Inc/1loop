// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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

// compactingRun is a turn whose Claude Code compacts until the test ends
// the compaction (end), with messages steered meanwhile.
type compactingRun struct {
	mu      sync.Mutex
	steer   []Message
	events  []string // the activities, notices and messages taken in, in order
	started chan struct{}
	gate    string
	input   string
	cancel  context.CancelFunc
	done    chan error
}

func startCompacting(t *testing.T, before, after string) *compactingRun {
	t.Helper()
	gate := filepath.Join(t.TempDir(), "gate")
	// Only the first message compacts: the ones after it are read.
	dir := fakeClaude(t, `    if [ -n "$compacted" ]; then
      printf '%s\n' '{"type":"assistant","message":{"id":"m2","model":"claude","content":[{"type":"text","text":"read"}]}}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"read","session_id":"s-compact"}'
      continue
    fi
    compacted=1
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-compact","apiKeySource":"none"}'
    printf '%s\n' '{"type":"system","subtype":"status","status":"compacting"}'
`+before+`
    while [ ! -e "`+gate+`" ]; do sleep 0.05; done
`+after+`
    ;;
  *'"get_context_usage"'*)
    printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"1loop-context","response":{}}}'`)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	run := &compactingRun{started: make(chan struct{}), gate: gate, input: filepath.Join(dir, "input.jsonl"), cancel: cancel, done: make(chan error, 1)}
	var once sync.Once
	emit := func(event string, value any) {
		run.mu.Lock()
		defer run.mu.Unlock()
		switch event {
		case "activity":
			state := value.(Activity).State
			run.events = append(run.events, state)
			if state == "compact" {
				once.Do(func() { close(run.started) })
			}
		case "notice":
			run.events = append(run.events, value.(string))
		case "injected":
			run.events = append(run.events, "injected "+value.(Message).Content)
		}
	}
	inbox := Inbox{Steer: func() []Message {
		run.mu.Lock()
		defer run.mu.Unlock()
		out := run.steer
		run.steer = nil
		return out
	}, Next: func() (Message, bool) { return Message{}, false }}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
	go func() {
		run.done <- (&App{}).runClaudeCode(ctx, cfg, []Message{{Role: "user", Content: "work"}}, inbox, emit)
	}()
	select {
	case <-run.started:
	case err := <-run.done:
		t.Fatalf("the turn ended before compacting: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("the compaction never started")
	}
	return run
}

func (run *compactingRun) send(texts ...string) {
	run.mu.Lock()
	defer run.mu.Unlock()
	for _, text := range texts {
		run.steer = append(run.steer, Message{Role: "user", Content: text})
	}
}

func (run *compactingRun) seen() (events []string, waiting int) {
	run.mu.Lock()
	defer run.mu.Unlock()
	return slices.Clone(run.events), len(run.steer)
}

func (run *compactingRun) end(t *testing.T) error {
	t.Helper()
	if err := os.WriteFile(run.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return run.wait(t)
}

func (run *compactingRun) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-run.done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the turn never ended")
		return nil
	}
}

// Messages sent while Claude Code compacts wait for the end of the
// compaction, done or failed: the line under the chat goes on saying
// "Compacting the conversation", not "Waiting for the model".
func TestSteerWhileClaudeCompacts(t *testing.T) {
	for name, end := range map[string]string{
		"done": `    printf '%s\n' '{"type":"system","subtype":"status","status":null,"compact_result":"success"}'
    printf '%s\n' '{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto"}}'`,
		"failed": `    printf '%s\n' '{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"x"}'`,
		// A Claude Code that does not clear its status.
		"boundary only": `    printf '%s\n' '{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"manual"}}'`,
	} {
		t.Run(name, func(t *testing.T) {
			run := startCompacting(t, "", end+`
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-compact"}'`)
			run.send("one", "two")
			time.Sleep(700 * time.Millisecond) // the inbox is looked at every 200 ms
			events, waiting := run.seen()
			if events[len(events)-1] != "compact" || waiting != 2 {
				t.Errorf("while compacting: %v, %d messages waiting, want the compaction last and 2", events, waiting)
			}
			if err := run.end(t); err != nil {
				t.Fatal(err)
			}
			events, waiting = run.seen()
			compact, one, two := slices.Index(events, "compact"), slices.Index(events, "injected one"), slices.Index(events, "injected two")
			if waiting != 0 || one < compact || two != one+1 && two != one+2 {
				t.Errorf("after the compaction: %v, %d messages waiting", events, waiting)
			}
			input, err := os.ReadFile(run.input)
			if err != nil || !strings.Contains(string(input), "one") || !strings.Contains(string(input), "two") {
				t.Errorf("Claude Code did not get the messages: %v\n%s", err, input)
			}
		})
	}
}

// Stop while Claude Code compacts leaves the message where it waits: it was
// never sent.
func TestStopWhileClaudeCompacts(t *testing.T) {
	run := startCompacting(t, "", "")
	run.send("later")
	time.Sleep(500 * time.Millisecond)
	run.cancel()
	if err := run.wait(t); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped with %v", err)
	}
	if events, waiting := run.seen(); waiting != 1 || slices.Contains(events, "injected later") {
		t.Errorf("after Stop: %v, %d messages waiting", events, waiting)
	}
}

// A retried request of the compaction still says that it compacts.
func TestClaudeCompactingRetries(t *testing.T) {
	run := startCompacting(t, `    printf '%s\n' '{"type":"system","subtype":"api_retry","attempt":1}'`, `
    printf '%s\n' '{"type":"system","subtype":"status","status":null,"compact_result":"success"}'
    printf '%s\n' '{"type":"system","subtype":"api_retry","attempt":1}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"claude","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-compact"}'`)
	if err := run.end(t); err != nil {
		t.Fatal(err)
	}
	events, _ := run.seen()
	during := slices.Index(events, "Compacting the conversation · retrying the request…")
	after := slices.Index(events, "Claude Code is retrying the request…")
	if during < 0 || after < during {
		t.Errorf("the retries were not told apart: %v", events)
	}
}
