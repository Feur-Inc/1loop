// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"strings"
	"testing"

	"1loop/internal/agent"
)

// A model that takes over after a usage limit has the compaction limit saved
// since its models were listed, not the one of that moment.
func TestResumeUsesTheLimitSavedMeanwhile(t *testing.T) {
	server, root, call := testServer(t)
	connection := agent.Connection{ID: "c", Name: "Claude Code", Provider: "claudecode", Enabled: true, AllModels: true}
	server.mu.Lock()
	server.connections = []agent.Connection{connection}
	server.cfg = agent.Config{Provider: "claudecode", ConnectionID: "c", Model: "opus", Workspace: root}
	server.choices = map[string]agent.ModelChoice{"sonnet · Claude": {Connection: connection, ID: "sonnet"}}
	server.mu.Unlock()
	if code, data := call("POST", "/api/model/compaction", strings.NewReader(`{"label":"sonnet · Claude","limit":400000}`)); code != 200 {
		t.Fatalf("save: %d %s", code, data)
	}
	server.mu.Lock()
	resume := server.runConfigLocked(&serverChat{ID: "chat", Config: server.cfg}, make(chan struct{}, 1)).ResumeModel
	server.mu.Unlock()
	next, err := resume(context.Background(), agent.ResumeStep{ConnectionID: "c", Model: "sonnet"})
	if err != nil || next.CompactAt != 400000 {
		t.Errorf("compacted at %d (%v)", next.CompactAt, err)
	}
}
