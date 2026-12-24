// SPDX-License-Identifier: MPL-2.0

package server

import (
	"testing"

	"1loop/internal/agent"
)

// The context of a Claude Code chat is the same everywhere, during a turn
// (after a compaction) and once it is over.
func TestClaudeContextFollowsTheTurn(t *testing.T) {
	server, root, _ := testServer(t)
	server.mu.Lock()
	chat := &serverChat{ID: "c", Config: agent.Config{Provider: "claudecode", Model: "sonnet", Workspace: root}}
	server.chats = append(server.chats, chat)
	run := &serverRun{index: -1, calls: map[string]int{}, states: map[int]string{}}
	chat.run = run
	server.mu.Unlock()
	check := func(when string, used int) {
		t.Helper()
		server.mu.Lock()
		meta := server.metaLocked(chat)
		server.mu.Unlock()
		if meta.Used != used || meta.ContextUsage == nil || meta.ContextUsage.Used != used {
			t.Errorf("%s: used %d, breakdown %+v", when, meta.Used, meta.ContextUsage)
		}
	}
	server.emit(chat, run, "usage", 955)
	server.emit(chat, run, "context_usage", agent.ContextUsage{Used: 955, Window: 1000, Categories: []agent.ContextCategory{{ID: "messages", Tokens: 955, Kind: "used"}}})
	check("counted", 955)
	server.emit(chat, run, "usage", 98)
	check("compacted during the turn", 98)
	server.mu.Lock()
	chat.run = nil
	server.mu.Unlock()
	check("the turn is over", 98)
	// Another harness does not take this count for its own.
	server.mu.Lock()
	chat.Config.Provider, chat.Config.Model = "antigravity", "gemini-4-neon"
	server.mu.Unlock()
	check("moved to Gemini", 0)
	server.mu.Lock()
	chat.run = run
	server.mu.Unlock()
	server.emit(chat, run, "usage", 5000)
	check("Gemini counted", 5000)
	server.mu.Lock()
	chat.run = nil
	server.mu.Unlock()
}

// A chat on an account's Default preset has the window of the model the
// preset stands for, in its breakdown as in its total.
func TestContextWindowOfDefaultPreset(t *testing.T) {
	server, root, _ := testServer(t)
	conn := agent.Connection{ID: "o", Name: "O", Provider: "antigravity", Enabled: true, DefaultModels: map[string]string{"medium": "gpt-4.1"}}
	target := agent.ModelChoice{Connection: conn, ID: "gpt-4.1", Name: "gpt-4.1"}
	server.mu.Lock()
	server.connections = []agent.Connection{conn}
	server.choices = map[string]agent.ModelChoice{"d": {Connection: conn, ID: "default", DefaultTargets: []agent.ModelChoice{target}}, "t": target}
	chat := &serverChat{ID: "c", Config: agent.Config{Provider: "antigravity", ConnectionID: "o", Model: "default", DefaultPreset: true, Effort: "medium", Workspace: root}}
	server.chats = append(server.chats, chat)
	run := &serverRun{index: -1, calls: map[string]int{}, states: map[int]string{}}
	chat.run = run
	server.mu.Unlock()
	check := func(when string) {
		t.Helper()
		server.mu.Lock()
		meta := server.metaLocked(chat)
		server.mu.Unlock()
		if meta.Window != 1000000 || meta.ContextUsage == nil || meta.ContextUsage.Window != meta.Window {
			t.Errorf("%s: window %d, breakdown %+v", when, meta.Window, meta.ContextUsage)
		}
	}
	check("before a turn")
	server.emit(chat, run, "usage", 300000)
	check("counted")
	server.mu.Lock()
	chat.run = nil
	server.mu.Unlock()
}
