// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
)

// The phone shows the server's line under a chat as it is: in words, as the
// desktop says them, never a state's name ("wait", "background …"), and a
// usage limit wait counted down.
func TestServerLineSaysWhatIsAwaited(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, err := newHeadlessServer(ctx, t.TempDir(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer server.close()
	run := &serverRun{calls: map[string]int{}, states: map[int]string{}, index: -1, ended: make(chan struct{})}
	defer close(run.ended)
	chat := &serverChat{ID: "c", Title: "t", run: run}
	line := func() (string, string) {
		server.mu.Lock()
		defer server.mu.Unlock()
		meta := server.metaLocked(chat)
		return meta.Label, meta.Mark
	}
	for _, c := range []struct {
		activity    agent.Activity
		label, mark string
	}{
		{agent.Activity{State: "wait"}, "Waiting for the model…", "wait"},
		{agent.Activity{State: "think"}, "Thinking…", "think"},
		{agent.Activity{State: "background", Detail: "npm test"}, "Waiting for the background task “npm test”…", "wait"},
	} {
		server.emit(chat, run, "activity", c.activity)
		if label, mark := line(); label != c.label || mark != c.mark {
			t.Errorf("%+v: %q (%s), want %q (%s)", c.activity, label, mark, c.label, c.mark)
		}
	}

	call := agent.ToolOutcome{ID: "1", Name: "shell", Args: `{"command":"make"}`}
	server.emit(chat, run, "tool", call)
	server.emit(chat, run, "tool_exec", call)
	server.emit(chat, run, "tool_result", call)
	if label, _ := line(); label != "Waiting for the model…" {
		t.Errorf("after the last result: %q", label)
	}

	until := time.Now().Add(time.Hour + 30*time.Second)
	server.emit(chat, run, "wait_note", agent.ChatItem{Kind: "note", Text: "Rate limit reached on opus. Waiting 1 h 1 min before continuing.", Until: until.UnixMilli()})
	server.emit(chat, run, "activity", agent.Activity{State: "limit", Detail: "opus", Until: until})
	first, mark := line()
	if !strings.HasPrefix(first, "Waiting for usage on opus to come back: 1 h 00 min ") || mark != "wait" {
		t.Fatalf("limit: %q (%s)", first, mark)
	}
	server.mu.Lock()
	note := server.itemLocked(chat, len(chat.Items)-1)
	server.mu.Unlock()
	if note.Until != until.UnixMilli() {
		t.Errorf("the phone does not get when the wait ends: %+v", note)
	}
	time.Sleep(2100 * time.Millisecond)
	if later, _ := line(); later == first {
		t.Errorf("the line still says %q two seconds later", first)
	}
}

// Of two calls side by side, the one still at work has the line.
func TestServerLineFollowsTheCallStillRunning(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, err := newHeadlessServer(ctx, t.TempDir(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer server.close()
	run := &serverRun{calls: map[string]int{}, states: map[int]string{}, index: -1, ended: make(chan struct{})}
	defer close(run.ended)
	chat := &serverChat{ID: "c", Title: "t", run: run}
	slow := agent.ToolOutcome{ID: "c1", Name: "shell", Args: `{"command":"make slow"}`}
	quick := agent.ToolOutcome{ID: "c2", Name: "shell", Args: `{"command":"make quick"}`}
	for _, call := range []agent.ToolOutcome{slow, quick} {
		server.emit(chat, run, "tool", call)
		server.emit(chat, run, "tool_exec", call)
	}
	for _, step := range []struct {
		ended agent.ToolOutcome
		label string
	}{{quick, "Running make slow…"}, {slow, "Waiting for the model…"}} {
		server.emit(chat, run, "tool_result", agent.ToolOutcome{ID: step.ended.ID, Name: step.ended.Name})
		server.mu.Lock()
		label := server.metaLocked(chat).Label
		server.mu.Unlock()
		if label != step.label {
			t.Errorf("%s over: %q, want %q", step.ended.ID, label, step.label)
		}
	}
}
