// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeAgyCommands is an agy that treats commands as agy 1.6.2 does with
// 1loop's profiles: /usage alone is answered without the model, /plan runs at
// the start of the prompt, anything else is a prompt, /compact included. It
// writes each prompt it gets in the file returned.
func fakeAgyCommands(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("ONELOOP_FLATPAK", "")
	bin := t.TempDir()
	prompts := filepath.Join(bin, "prompts")
	script := `#!/usr/bin/env python3
import json, sys
def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()
sid = "new-session"
def update(**fields):
    send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": fields}})
for line in sys.stdin:
    msg = json.loads(line)
    method, mid = msg.get("method"), msg.get("id")
    result = {}
    if method == "initialize":
        result = {"protocolVersion": 1, "agentCapabilities": {"_meta": {"antigravity": {"systemPrompt": {"append": True}}}}}
    elif method == "session/new":
        result = {"sessionId": sid}
    elif method == "session/resume":
        sid = msg["params"]["sessionId"]
        result = {"sessionId": sid}
    elif method == "session/prompt":
        text = "".join(block.get("text", "") for block in msg["params"]["prompt"])
        with open("` + prompts + `", "a") as f:
            f.write(json.dumps({"session": sid, "text": text, "argv": sys.argv[1:]}) + "\n")
        answer = "answer"
        if text == "/usage":
            answer = "usage report"
        elif text.startswith("/plan"):
            answer = "a plan"
        elif text.startswith("Write only a compact handoff"):
            answer = "THE SUMMARY"
        update(sessionUpdate="agent_message_chunk", content={"type": "text", "text": answer})
        result = {"stopReason": "end_turn"}
    if mid is not None:
        send({"jsonrpc": "2.0", "id": mid, "result": result})
    if method == "session/new":
        update(sessionUpdate="available_commands_update", availableCommands=[{"name": "plan", "description": "Plan carefully"}, {"name": "usage", "description": "Show usage"}])
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return prompts
}

type agyPrompt struct {
	Session, Text string
	Argv          []string
}

func agyPrompts(t *testing.T, path string) (prompts []agyPrompt) {
	t.Helper()
	raw, _ := os.ReadFile(path)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var prompt agyPrompt
		if json.Unmarshal([]byte(line), &prompt) == nil {
			prompts = append(prompts, prompt)
		}
	}
	return prompts
}

// agyChat is what a chat keeps of its turns.
type agyChat struct {
	cfg     Config
	history []Message
	items   []ChatItem // what the chat shows, for the session's mark
	text    string
	notes   []string
	synced  bool
	reset   bool
}

func (chat *agyChat) run(t *testing.T, prompt string, next ...string) {
	t.Helper()
	chat.text, chat.notes, chat.synced, chat.reset = "", nil, false, false
	chat.history = append(chat.history, Message{Role: "user", Content: prompt})
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) {
		if len(next) == 0 {
			return Message{}, false
		}
		message := Message{Role: "user", Content: next[0]}
		next = next[1:]
		return message, true
	}}
	err := (&App{}).runAntigravity(context.Background(), chat.cfg, chat.history, inbox, func(event string, value any) {
		switch event {
		case "history":
			chat.history = value.([]Message)
		case "session":
			chat.cfg.SetClaudeSession(value.(string))
		case "session_reset":
			chat.cfg.ResetSession()
			chat.reset = true
		case "session_synced":
			chat.cfg.SyncClaudeSession(len(chat.items))
			chat.synced = true
		case "delta":
			chat.text += value.(string)
		case "context_note":
			chat.notes = append(chat.notes, value.(string))
		}
	})
	if err != nil {
		t.Fatalf("%s: %v", prompt, err)
	}
}

func longAgyChat(t *testing.T) *agyChat {
	todo := &TodoState{}
	_, _ = todo.update(json.RawMessage(`{"add":["a step"],"updates":[],"remove":[],"order":[],"clear":false,"advance":false}`))
	return &agyChat{
		cfg: Config{Provider: "antigravity", Model: "demo", Workspace: t.TempDir(), Session: "agy:old-session", Todo: todo, Compaction: &CompactionState{}},
		history: []Message{
			{Role: "user", Content: "Build the parser"},
			{Role: "assistant", Content: "OLD DETAILS " + strings.Repeat("a long story of what was done. ", 20000)},
			{Role: "user", Content: "Now the tests"},
			{Role: "assistant", Content: "Done."},
		},
	}
}

// agy runs a command only at the start of the prompt: the TODO list 1loop
// adds to the turn must not come before it.
func TestAgyCommandsComeFirst(t *testing.T) {
	path := fakeAgyCommands(t)
	chat := longAgyChat(t)
	chat.run(t, "/plan the release")
	if chat.text != "a plan" || !chat.synced {
		t.Errorf("/plan did not run: %q, synced %v", chat.text, chat.synced)
	}
	chat.run(t, "/usage")
	if chat.text != "usage report" || chat.synced {
		t.Errorf("/usage did not run: %q, synced %v", chat.text, chat.synced)
	}
	chat.run(t, "a plain message")
	prompts := agyPrompts(t, path)
	if len(prompts) != 3 {
		t.Fatalf("prompts = %+v", prompts)
	}
	if !strings.HasPrefix(prompts[0].Text, "/plan the release\n\n") || !strings.Contains(prompts[0].Text, "a step") {
		t.Errorf("/plan lost the turn's context: %q", prompts[0].Text)
	}
	if !strings.HasPrefix(prompts[2].Text, "[1loop context") || !strings.HasSuffix(prompts[2].Text, "a plain message") {
		t.Errorf("a plain message = %q", prompts[2].Text)
	}
}

// /usage in a chat agy has no session for must not leave one that knows
// nothing of the conversation.
func TestAgyUsageKeepsNoNewSession(t *testing.T) {
	fakeAgyCommands(t)
	chat := longAgyChat(t)
	chat.cfg.Session = ""
	chat.run(t, "/usage")
	if chat.text != "usage report" || chat.cfg.Session != "" {
		t.Errorf("answer %q, session %q", chat.text, chat.cfg.Session)
	}
}

// /compact: the old session sums the conversation up, the next message opens
// a new one that starts from the summary.
func TestAgyCompact(t *testing.T) {
	path := fakeAgyCommands(t)
	chat := longAgyChat(t)
	before := HistoryEstimate(chat.history)
	chat.run(t, "/compact keep the API design")
	if after := HistoryEstimate(chat.history); after > before/4 {
		t.Errorf("%d → %d tokens", before, after)
	}
	if !chat.reset || chat.cfg.Session != "" || len(chat.notes) != 1 || !strings.HasPrefix(chat.notes[0], "Context compacted · asked by you") {
		t.Fatalf("reset %v, session %q, notes %q", chat.reset, chat.cfg.Session, chat.notes)
	}
	chat.run(t, "go on")
	prompts := agyPrompts(t, path)
	if len(prompts) != 2 {
		t.Fatalf("%d prompts", len(prompts))
	}
	summary, next := prompts[0], prompts[1]
	if summary.Session != "old-session" || !strings.Contains(summary.Text, "Continuation focus: keep the API design") || !strings.Contains(strings.Join(summary.Argv, " "), agyProfileRemote) {
		t.Errorf("summary asked with %+v", summary)
	}
	if next.Session != "new-session" || !strings.Contains(next.Text, "THE SUMMARY") || !strings.Contains(next.Text, "Build the parser") || len(next.Text) > 5000 {
		t.Errorf("the next message goes to %s with %d characters", next.Session, len(next.Text))
	}
	if chat.cfg.Session != "agy:new-session" {
		t.Errorf("session = %q", chat.cfg.Session)
	}
}

// /compact back in Antigravity after another model: the summary covers what
// that one did, with its commands quoted, and Antigravity then starts from
// the summary while the other harness keeps its session.
func TestAgyCompactAfterAnotherModel(t *testing.T) {
	path := fakeAgyCommands(t)
	chat := longAgyChat(t)
	chat.items = []ChatItem{{Kind: "user", Text: "Build the parser"}, {Kind: "assistant", Text: "Done."}}
	chat.cfg.Recall = func(context.Context) ([]ChatItem, error) { return chat.items, nil }
	chat.run(t, "work")
	chat.cfg.SetClaudeSession("claude-1") // Claude Code works, then /compact in Antigravity
	chat.items = append(chat.items, ChatItem{Kind: "user", Text: "run /plan please"}, ChatItem{Kind: "assistant", Text: "CLAUDE'S WORK"}, ChatItem{Kind: "user", Text: "/compact"})
	chat.run(t, "/compact")
	prompts := agyPrompts(t, path)
	last := prompts[len(prompts)-1]
	if last.Session != "old-session" || !strings.Contains(last.Text, "CLAUDE'S WORK") || strings.Contains(last.Text, "Build the parser") || !strings.Contains(last.Text, "run `/plan` please") {
		t.Errorf("summary asked in %q with %q", last.Session, last.Text)
	}
	if chat.cfg.Session != "claude-1" || HarnessSession(chat.cfg) != "" {
		t.Errorf("after /compact: active %q, Antigravity's %q", chat.cfg.Session, HarnessSession(chat.cfg))
	}
	chat.run(t, "go on")
	if prompts = agyPrompts(t, path); prompts[len(prompts)-1].Session != "new-session" {
		t.Errorf("the next message goes to %q", prompts[len(prompts)-1].Session)
	}
}

// A /compact queued while agy works runs once the task is over.
func TestAgyCompactQueued(t *testing.T) {
	path := fakeAgyCommands(t)
	chat := longAgyChat(t)
	chat.run(t, "work", "/compact", "after")
	if !chat.reset || len(chat.notes) != 1 {
		t.Fatalf("not compacted: reset %v, notes %q", chat.reset, chat.notes)
	}
	prompts := agyPrompts(t, path)
	if len(prompts) != 2 || !strings.HasSuffix(prompts[0].Text, "work") || !strings.HasPrefix(prompts[1].Text, "Write only a compact handoff") {
		t.Fatalf("prompts = %d", len(prompts))
	}
}

func TestAgyCommandList(t *testing.T) {
	path := fakeAgyCommands(t)
	backend, conn, dir := &App{}, Connection{ID: "g", Provider: "antigravity"}, t.TempDir()
	info, err := backend.HarnessCommands(context.Background(), conn, dir)
	if err != nil || len(info.Commands) != 2 || info.Commands[0].Name != "plan" {
		t.Fatalf("commands = %+v, %v", info.Commands, err)
	}
	if _, ok := backend.CachedClaudeInfo(conn, dir); !ok {
		t.Error("the list is asked again each time")
	}
	if prompts := agyPrompts(t, path); len(prompts) != 0 {
		t.Errorf("listing the commands asked the model: %+v", prompts)
	}
}

func TestAgyPromptText(t *testing.T) {
	for _, test := range []struct{ prompt, preface, want string }{
		{"hello", "", "hello"},
		{"hello", "NOTE\n\n", "NOTE\n\nhello"},
		{"/plan it", "NOTE\n\n", "/plan it\n\nNOTE"},
		{"/usage", "NOTE\n\n", "/usage"},
		{"/etc/hosts is wrong", "NOTE\n\n", "NOTE\n\n/etc/hosts is wrong"},
		{"go on /plan", "USER: /plan /learn a\nin /etc/hosts\n/usage\n\n", "USER: `/plan` `/learn` a\nin /etc/hosts\n`/usage`\n\ngo on /plan"},
	} {
		if got := acpPromptText(Message{Content: test.prompt}, test.preface); got != test.want {
			t.Errorf("%q after %q = %q, want %q", test.prompt, test.preface, got, test.want)
		}
	}
}
