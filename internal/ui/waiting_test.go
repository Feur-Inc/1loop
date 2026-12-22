// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"path/filepath"
	"testing"

	"1loop/internal/agent"
)

// What was written while the agent worked, and that it has not read yet, is
// still there after 1loop closes: paused, in the order it would be read.
func TestWaitingMessagesOutliveTheApp(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "state.json")
	fresh := func() *desktopUI {
		return &desktopUI{desktopApp: &desktopApp{ctx: context.Background(), statePath: path, foldedProjects: map[string]bool{}, shortcutKeys: map[string]string{}}}
	}
	before := fresh()
	before.chats = []*conversation{{ID: "c", Title: "Chat", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Items: []agent.ChatItem{{Kind: "user", Text: "go"}}, History: []agent.Message{{Role: "user", Content: "go"}},
		queue: []agent.Message{{Role: "user", Content: "then this"}},
		steer: []agent.Message{{Role: "user", Content: "one more thing"}}}}
	before.persist(true)
	if before.saveError != "" {
		t.Fatal(before.saveError)
	}
	after := fresh()
	after.load()
	if len(after.chats) != 1 {
		t.Fatalf("%d chats", len(after.chats))
	}
	chat := after.chats[0]
	if len(chat.queue) != 2 || chat.queue[0].Content != "one more thing" || chat.queue[1].Content != "then this" || len(chat.Waiting) != 0 {
		t.Fatalf("queue %+v, waiting %+v", chat.queue, chat.Waiting)
	}
	if chat.run != nil {
		t.Fatal("the messages were sent without the user")
	}
}
