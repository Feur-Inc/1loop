// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"encoding/json"
	"testing"

	"1loop/internal/agent"
)

// A chat's task list keeps its total time over a restart, still while no
// turn runs, and the clients get it; a list saved before has none.
func TestTodoTotalOverARestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root, dir := t.TempDir(), t.TempDir()
	server, err := newHeadlessServer(ctx, root, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	list := func() *agent.TodoState {
		todo := &agent.TodoState{}
		if err := json.Unmarshal([]byte(`[{"id":"a","text":"One","status":"in_progress","startedAt":"2026-12-31T10:00:00Z"}]`), todo); err != nil {
			t.Fatal(err)
		}
		return todo
	}
	timed := list()
	timed.SetSeconds(751)
	server.mu.Lock()
	server.chats = []*serverChat{
		{ID: "timed", Todo: timed, Cache: &agent.ContextCache{}, Config: agent.Config{Workspace: root}},
		{ID: "older", Todo: list(), Cache: &agent.ContextCache{}, Config: agent.Config{Workspace: root}},
	}
	err = server.saveLocked()
	server.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	server.close()

	again, err := newHeadlessServer(ctx, root, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer again.close()
	again.mu.Lock()
	defer again.mu.Unlock()
	total := again.metaLocked(again.chatLocked("timed")).TodoTime
	if total == nil || total.Seconds != 751 || total.Running != 0 {
		t.Fatalf("total after the restart: %+v", total)
	}
	if total := again.metaLocked(again.chatLocked("older")).TodoTime; total != nil {
		t.Fatalf("a list saved without its total has one: %+v", total)
	}
}
