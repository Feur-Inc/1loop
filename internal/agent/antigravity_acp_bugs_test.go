// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"testing"
)

func TestOtherSessionsSeparatesAntigravityAndSystemClaude(t *testing.T) {
	cfg := Config{Provider: "claudecode"}
	cfg.SetClaudeSession("claude-sys-1")
	cfg.SyncClaudeSession("claude-sys-1", 5)
	if got := HarnessSession(cfg); got != "claude-sys-1" {
		t.Fatalf("claude HarnessSession = %q, want claude-sys-1", got)
	}

	// Switch to Antigravity: must stash Claude system login under "" instead of colliding.
	cfg.Provider = "antigravity"
	cfg.SetClaudeSession(agySessionPrefix + "agy-1")
	cfg.SyncClaudeSession(agySessionPrefix+"agy-1", 8)
	if got := HarnessSession(cfg); got != "agy-1" {
		t.Fatalf("antigravity HarnessSession = %q, want agy-1", got)
	}

	// Switch back to Claude system login: must recover claude-sys-1 from OtherSessions.
	cfg.Provider = "claudecode"
	if got := HarnessSession(cfg); got != "claude-sys-1" {
		t.Fatalf("recovered claude HarnessSession = %q, want claude-sys-1", got)
	}
	if got := HarnessMark(cfg); got != 5 {
		t.Fatalf("recovered claude HarnessMark = %d, want 5", got)
	}

	// Switch to an own-login Claude account, then back to Antigravity: must recover agy-1.
	cfg.ClaudeHome = "/tmp/acct1"
	cfg.SetClaudeSession("claude-acct-1@acct1")
	cfg.Provider = "antigravity"
	if got := HarnessSession(cfg); got != "agy-1" {
		t.Fatalf("recovered antigravity HarnessSession = %q, want agy-1", got)
	}
	if got := HarnessMark(cfg); got != 8 {
		t.Fatalf("recovered antigravity HarnessMark = %d, want 8", got)
	}
}
