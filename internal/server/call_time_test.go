// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"testing"
	"time"

	"1loop/internal/agent"
)

// The server tells its clients how long a call has been running, not while
// it waits for an approval, then its time in all; a call the server closed
// on shows stopped after the restart.
func TestCallTimesOnTheServer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root, dir := t.TempDir(), t.TempDir()
	server, err := newHeadlessServer(ctx, root, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	run := &serverRun{cancel: func() {}, calls: map[string]int{}, states: map[int]string{}, index: -1}
	chat := &serverChat{ID: "c", Title: "t", run: run, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}, Config: agent.Config{Workspace: root}}
	server.mu.Lock()
	server.chats = []*serverChat{chat}
	server.mu.Unlock()
	check := func(what, state, meta string, ran, millis bool) {
		t.Helper()
		server.mu.Lock()
		item := server.itemLocked(chat, 0)
		server.mu.Unlock()
		if item.State != state || item.Meta != meta || item.Ran > 0 != ran || item.Millis > 0 != millis {
			t.Fatalf("%s: state %q, meta %q, ran %d, millis %d", what, item.State, item.Meta, item.Ran, item.Millis)
		}
	}
	call := agent.ToolOutcome{ID: "1", Name: "shell", Args: `{"command":"make"}`}
	server.emit(chat, run, "tool", call)
	check("not begun", "running", "", false, false)
	server.emit(chat, run, "approval", map[string]any{"id": "a", "title": "Run", "preview": ""})
	check("asked", "pending", "Awaiting approval", false, false)
	server.emit(chat, run, "approval_end", agent.ApprovalEnd{ID: "a", At: time.Now()})
	call.Started = time.Now().Add(-5 * time.Second)
	server.emit(chat, run, "tool_exec", call)
	check("running", "running", "", true, false)

	// Another one waits behind it.
	held := agent.ToolOutcome{ID: "2", Name: "shell", Args: `{"command":"make install"}`}
	server.emit(chat, run, "tool", held)

	// Saved as they run, read again by the next start.
	server.mu.Lock()
	err = server.saveLocked()
	server.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	again, err := newHeadlessServer(ctx, root, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	again.mu.Lock()
	cut, behind := again.itemLocked(again.chatLocked("c"), 0), again.itemLocked(again.chatLocked("c"), 1)
	again.mu.Unlock()
	again.close()
	if cut.State != "done" || cut.Failed != agent.StoppedCall || cut.Tone != "muted" || cut.Millis != 0 || cut.Ran != 0 {
		t.Fatalf("after a restart: %+v", cut)
	}
	if behind.State != "done" || behind.Failed != agent.StoppedCall {
		t.Fatalf("the call that had not begun, after a restart: %+v", behind)
	}

	call.Elapsed = 5 * time.Second
	server.emit(chat, run, "tool_result", call)
	check("over", "done", "", false, true)
	server.close()
}
