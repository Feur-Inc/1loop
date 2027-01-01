// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Each harness session keeps its own place in the chat. The end of an
// Antigravity turn moved the place of Claude Code's system login instead of
// its own: neither was then told what the other had done meanwhile.
func TestSyncMovesTheMarkOfTheSessionThatRan(t *testing.T) {
	turn := func(cfg *Config, provider, home, session string, items int) {
		cfg.Provider, cfg.ClaudeHome = provider, home
		cfg.SetClaudeSession(session)
		cfg.SyncClaudeSession(session, items)
	}
	mark := func(cfg Config, provider, home string) int {
		cfg.Provider, cfg.ClaudeHome = provider, home
		return HarnessMark(cfg)
	}
	const agy = agySessionPrefix + "g"

	var cfg Config
	turn(&cfg, "claudecode", "", "c", 2)
	turn(&cfg, "antigravity", "", agy, 4)
	if got := mark(cfg, "claudecode", ""); got != 2 {
		t.Errorf("Claude Code has seen 2 items, its mark says %d: what Antigravity did is not told", got)
	}
	if got := mark(cfg, "antigravity", ""); got != 4 {
		t.Errorf("Antigravity has seen 4 items, its mark says %d", got)
	}
	turn(&cfg, "claudecode", "", "c", 6)
	if got := mark(cfg, "antigravity", ""); got != 4 {
		t.Errorf("after Claude Code's turn, Antigravity's mark says %d, want 4", got)
	}
	turn(&cfg, "claudecode", "/homes/work", "w@work", 8)
	turn(&cfg, "antigravity", "/homes/work", agy, 10) // the folder of the account before is still set
	for _, want := range []struct {
		provider, home string
		mark           int
	}{{"claudecode", "", 6}, {"claudecode", "/homes/work", 8}, {"antigravity", "", 10}} {
		if got := mark(cfg, want.provider, want.home); got != want.mark {
			t.Errorf("%s %q: mark %d, want %d", want.provider, want.home, got, want.mark)
		}
	}
}

// Back on Antigravity after another model, its session is told what it
// missed, and names itself when it has seen it.
func TestAntigravityIsToldWhatItMissed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	log := fakeAgyACP(t)
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	items := []ChatItem{
		{Kind: "user", Text: "old question"}, {Kind: "assistant", Text: "old answer"},
		{Kind: "user", Text: "the train leaves at 07:42"}, {Kind: "assistant", Text: "noted by Claude"},
		{Kind: "user", Text: "when does it leave?"},
	}
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Recall: func(context.Context) ([]ChatItem, error) { return items, nil }}
	cfg.SetClaudeSession(agySessionPrefix + "g")
	cfg.SyncClaudeSession(agySessionPrefix+"g", 2)
	cfg.SetClaudeSession("c") // Claude Code's turn
	cfg.SyncClaudeSession("c", 4)
	synced := ""
	emit := func(kind string, value any) {
		switch kind {
		case "approval":
			go backend.Approve(value.(map[string]any)["id"].(string), true)
		case "session_synced":
			synced = value.(string)
		}
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	history := []Message{{Role: "user", Content: "old question"}, {Role: "assistant", Content: "old answer"}, {Role: "user", Content: "when does it leave?"}}
	if err := backend.runAntigravity(context.Background(), cfg, history, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if synced != agySessionPrefix+"g" {
		t.Errorf("the session that has seen the chat is %q", synced)
	}
	data, _ := os.ReadFile(log)
	prompt := ""
	for _, line := range strings.Split(string(data), "\n") {
		var sent struct {
			Method string
			Params json.RawMessage
		}
		if json.Unmarshal([]byte(line), &sent) == nil && sent.Method == "session/prompt" {
			prompt = string(sent.Params)
		}
	}
	if !strings.Contains(prompt, "the train leaves at 07:42") || !strings.Contains(prompt, "noted by Claude") {
		t.Errorf("not told what happened meanwhile: %s", prompt)
	}
	if strings.Contains(prompt, "old answer") {
		t.Errorf("told again what it had seen: %s", prompt)
	}
}
