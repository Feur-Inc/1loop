// SPDX-License-Identifier: MPL-2.0

package server

import (
	"bytes"
	"encoding/json"
	"testing"

	"1loop/internal/agent"
)

// Closing a next-step card (#869) marks its wrap_up, sends the clients the
// change and the chat's waiting state, and sends nothing to the model.
func TestDismissNextStep(t *testing.T) {
	server, _, call := testServer(t)
	args := `{"recap":"Done.","ask":"Ship?","actions":[{"label":"Ship"}],"blocked":true}`
	chat := &serverChat{ID: "c1", Title: "t", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Items: []agent.ChatItem{{Kind: "user", Text: "go"}, {Kind: "tool", Tool: "wrap_up", Args: args, Text: "ok"}}}
	server.mu.Lock()
	server.chats = append(server.chats, chat)
	server.mu.Unlock()
	post := func(body map[string]any) int {
		data, _ := json.Marshal(body)
		code, _ := call("POST", "/api/next-step/dismiss", bytes.NewReader(data))
		return code
	}

	if code := post(map[string]any{"chat": "nope", "index": 1}); code != 404 {
		t.Fatalf("an unknown chat: %d", code)
	}
	if code := post(map[string]any{"chat": "c1", "index": 0}); code != 200 {
		t.Fatalf("a row that is not the card: %d", code)
	}
	server.mu.Lock()
	dismissed := chat.Items[1].Dismissed
	server.mu.Unlock()
	if dismissed {
		t.Fatal("closed by a click on another row")
	}

	if code := post(map[string]any{"chat": "c1", "index": 1}); code != 200 {
		t.Fatalf("closing: %d", code)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if !chat.Items[1].Dismissed || len(chat.Items) != 2 || chat.run != nil || len(chat.History) != 0 {
		t.Fatalf("after closing: items %+v, run %v, history %d", chat.Items, chat.run != nil, len(chat.History))
	}
	if !server.itemLocked(chat, 1).Dismissed {
		t.Fatal("the clients do not see the card closed")
	}
	for _, summary := range server.summariesLocked() {
		if summary.ID == "c1" && summary.Blocked {
			t.Fatal("the chat still waits on the user")
		}
	}
}
