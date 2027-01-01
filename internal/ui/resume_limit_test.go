// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"testing"

	"1loop/internal/agent"
)

// A model that takes over after a usage limit has the compaction limit saved
// since its models were listed (from the phone), not the one of that moment.
func TestResumeUsesTheLimitSavedMeanwhile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ui := sidebarUI(t)
	ui.backend = &agent.App{}
	connection := agent.Connection{ID: "c", Name: "Claude Code", Provider: "claudecode", Enabled: true, AllModels: true}
	ui.connectionsList = []agent.Connection{connection}
	ui.choices = map[string]agent.ModelChoice{"sonnet · Claude": {Connection: connection, ID: "sonnet"}}
	if err := ui.connectionsList[0].SetCompactLimit("sonnet", 400000); err != nil {
		t.Fatal(err)
	}
	next, err := ui.runConfig(ui.chats[0]).ResumeModel(context.Background(), agent.ResumeStep{ConnectionID: "c", Model: "sonnet"})
	if err != nil || next.CompactAt != 400000 {
		t.Errorf("compacted at %d (%v)", next.CompactAt, err)
	}
}
