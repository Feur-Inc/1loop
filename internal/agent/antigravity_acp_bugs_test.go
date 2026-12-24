// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"testing"
)

func TestOtherSessionsSeparatesAntigravityAndSystemClaude(t *testing.T) {
	cfg := Config{Provider: "claudecode"}
	cfg.SetClaudeSession("claude-sys-1")
	cfg.SyncClaudeSession(5)
	if got := HarnessSession(cfg); got != "claude-sys-1" {
		t.Fatalf("claude HarnessSession = %q, want claude-sys-1", got)
	}

	// Switch to Antigravity: must stash Claude system login under "" instead of colliding.
	cfg.Provider = "antigravity"
	cfg.SetClaudeSession(agySessionPrefix + "agy-1")
	cfg.SessionMark = 8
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

// Antigravity's turns mark and reset its own session, active or kept aside,
// never Claude Code's.
func TestAntigravityMarksAndResetsItsOwnSession(t *testing.T) {
	kept := map[string]LoginSession{"agy": {Session: "agy:old"}, "acct": {Session: "c2@acct", Mark: 3}}
	cfg := Config{Provider: "antigravity", Session: "claude-1", SessionMark: 5, OtherSessions: kept}
	cfg.SyncClaudeSession(9)
	if HarnessMark(cfg) != 9 || cfg.SessionMark != 5 {
		t.Errorf("marks: Antigravity %d, Claude Code %d", HarnessMark(cfg), cfg.SessionMark)
	}
	cfg.ResetSession()
	if got := HarnessSession(cfg); got != "" {
		t.Errorf("Antigravity resumes %q after a reset", got)
	}
	if cfg.Session != "claude-1" || cfg.SessionMark != 5 || cfg.OtherSessions["acct"].Mark != 3 {
		t.Errorf("Claude Code's sessions: %q at %d, %v", cfg.Session, cfg.SessionMark, cfg.OtherSessions)
	}
	if len(kept) != 2 || kept["agy"].Mark != 0 {
		t.Errorf("another copy's sessions changed: %v", kept)
	}

	cfg = Config{Provider: "antigravity"}
	cfg.SetClaudeSession("agy:new")
	cfg.SyncClaudeSession(4)
	if HarnessMark(cfg) != 4 {
		t.Errorf("the active session's mark = %d", HarnessMark(cfg))
	}
	cfg.ResetSession()
	if cfg.Session != "" || cfg.SessionMark != 0 {
		t.Errorf("still at %q, %d", cfg.Session, cfg.SessionMark)
	}
}
