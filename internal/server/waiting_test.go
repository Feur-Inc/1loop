// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"testing"

	"1loop/internal/agent"
)

// What a client sent and no turn has read yet is still there after a
// restart: paused, in the order it would be read.
func TestWaitingMessagesOutliveTheServer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root, dir := t.TempDir(), t.TempDir()
	server, err := newHeadlessServer(ctx, root, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	server.chats = []*serverChat{{ID: "c", Title: "Chat", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}, Config: agent.Config{Workspace: root},
		queue: []agent.Message{{Role: "user", Content: "then this"}},
		steer: []agent.Message{{Role: "user", Content: "one more thing"}}}}
	server.mu.Unlock()
	server.close()

	again, err := newHeadlessServer(ctx, root, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer again.close()
	again.mu.Lock()
	defer again.mu.Unlock()
	chat := again.chatLocked("c")
	if chat == nil || len(chat.queue) != 2 || chat.queue[0].Content != "one more thing" || chat.queue[1].Content != "then this" || len(chat.Waiting) != 0 || chat.run != nil {
		t.Fatalf("after the restart: %+v", chat)
	}
}
