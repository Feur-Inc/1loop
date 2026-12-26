// SPDX-License-Identifier: MPL-2.0

package server

import (
	"testing"

	"1loop/internal/agent"
)

// Every client's chat list says that a chat waits on the user, from the
// question or the approval to its answer, and is told at once: the chat may
// not be the one a window has open.
func TestChatListSaysWhoWaits(t *testing.T) {
	server, _, _ := testServer(t)
	run := &serverRun{calls: map[string]int{}, states: map[int]string{}, index: -1, ended: make(chan struct{})}
	chat := &serverChat{ID: "waits", Title: "t", run: run}
	server.mu.Lock()
	server.chats = append(server.chats, chat)
	server.mu.Unlock()
	defer func() {
		server.mu.Lock()
		chat.run = nil
		server.mu.Unlock()
		close(run.ended)
	}()
	waiting := func() bool {
		server.mu.Lock()
		defer server.mu.Unlock()
		for _, summary := range server.summariesLocked() {
			if summary.ID == chat.ID {
				return summary.Waiting
			}
		}
		t.Fatal("the chat is not listed")
		return false
	}
	call := agent.ToolOutcome{ID: "1", Name: "request_user_input"}
	server.emit(chat, run, "tool", call)
	for _, ask := range []struct {
		kind  string
		value any
	}{
		{"question", agent.QuestionRequest{ID: "q", Questions: []agent.Question{{ID: "a", Question: "Which?"}}}},
		{"approval", map[string]any{"id": "p", "title": "Run a command", "preview": "ls"}},
	} {
		if waiting() {
			t.Fatalf("waits before the %s", ask.kind)
		}
		before := server.hub.Seq()
		server.emit(chat, run, ask.kind, ask.value)
		if !waiting() || server.hub.Seq() == before {
			t.Errorf("%s: waiting %v, clients told %v", ask.kind, waiting(), server.hub.Seq() != before)
		}
		before = server.hub.Seq()
		server.emit(chat, run, "tool_result", call)
		if waiting() || server.hub.Seq() == before {
			t.Errorf("after the %s: waiting %v, clients told %v", ask.kind, waiting(), server.hub.Seq() != before)
		}
	}
}
