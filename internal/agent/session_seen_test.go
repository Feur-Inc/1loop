// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// seenChat is a chat as the app and the server keep it: its items, and the
// mark each "session_synced" moves.
type seenChat struct {
	mu    sync.Mutex
	cfg   Config
	items []ChatItem
	index map[string]int
	steer []Message
	queue []Message
	event func(kind string)
}

func newSeenChat(t *testing.T) *seenChat {
	chat := &seenChat{index: map[string]int{}}
	chat.cfg = Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
	return chat
}

func (chat *seenChat) emit(kind string, value any) {
	chat.mu.Lock()
	switch kind {
	case "delta":
		chat.items = append(chat.items, ChatItem{Kind: "assistant", Text: value.(string)})
	case "tool":
		outcome := value.(ToolOutcome)
		chat.index[outcome.ID] = len(chat.items)
		chat.items = append(chat.items, ChatItem{Kind: "tool", Tool: outcome.Name, Args: outcome.Args})
	case "tool_result":
		outcome := value.(ToolOutcome)
		chat.items[chat.index[outcome.ID]].Text = outcome.Output
	case "injected":
		chat.items = append(chat.items, MessageItem("", value.(Message)))
	case "wait_note":
		chat.items = append(chat.items, value.(ChatItem))
	case "session":
		chat.cfg.SetClaudeSession(value.(string))
	case "session_synced":
		chat.cfg.SyncClaudeSession(len(chat.items))
	}
	chat.mu.Unlock()
	if chat.event != nil {
		chat.event(kind)
	}
}

// turn sends a message and returns how the run ended.
func (chat *seenChat) turn(ctx context.Context, text string) error {
	chat.mu.Lock()
	chat.items = append(chat.items, ChatItem{Kind: "user", Text: text})
	cfg := chat.cfg
	chat.mu.Unlock()
	cfg.Recall = func(context.Context) ([]ChatItem, error) {
		chat.mu.Lock()
		defer chat.mu.Unlock()
		return append([]ChatItem(nil), chat.items...), nil
	}
	inbox := Inbox{Steer: func() []Message {
		chat.mu.Lock()
		defer chat.mu.Unlock()
		out := chat.steer
		chat.steer = nil
		return out
	}, Next: func() (Message, bool) {
		chat.mu.Lock()
		defer chat.mu.Unlock()
		if len(chat.queue) == 0 {
			return Message{}, false
		}
		next := chat.queue[0]
		chat.queue = chat.queue[1:]
		return next, true
	}}
	err := (&App{}).Run(ctx, cfg, []Message{{Role: "user", Content: text}}, inbox, chat.emit)
	if err != nil {
		chat.mu.Lock()
		chat.items = append(chat.items, ChatItem{Kind: "error", Text: err.Error()})
		chat.mu.Unlock()
	}
	return err
}

// claudePrompts are the messages the fake Claude Code received.
func claudePrompts(t *testing.T, dir string) (out []string) {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(dir, "input.jsonl"))
	for _, line := range strings.Split(string(data), "\n") {
		var sent struct {
			Type    string
			Message struct{ Content json.RawMessage }
		}
		if json.Unmarshal([]byte(line), &sent) == nil && sent.Type == "user" {
			out = append(out, string(sent.Message.Content))
		}
	}
	return out
}

// seenWork is a fake turn that reads a file, then goes on as the prompt
// says: "stop" hangs, "limit" meets a usage limit once, "fail" errs.
const seenWork = `    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-seen","apiKeySource":"none"}'
    case "$line" in
    *'Continue the interrupted'*|*'and now?'*) ;;
    *)
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"claude","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"a.txt"}}]}}'
    printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"THE FILE IT READ"}]}}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m2","model":"claude","content":[{"type":"text","text":"WHAT IT SAID"}]}}'
    ;;
    esac
    case "$line" in
    *'Continue the interrupted'*|*'and now?'*) ;;
    *'please stop'*) exec sleep 60 ;;
    *'please limit'*)
      printf '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":%s}}\n' "$(date +%s)"
      continue ;;
    *'please fail'*)
      printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"it broke","session_id":"s-seen"}'
      continue ;;
    esac
    printf '%s\n' '{"type":"assistant","message":{"id":"m3","model":"claude","content":[{"type":"text","text":"ok"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s-seen"}'
    ;;
  *'"get_context_usage"'*)
    printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"1loop-context","response":{}}}'`

// A turn stopped or failed midway leaves its work in Claude Code's session:
// the next message must not tell it all again as another model's.
func TestSessionNotToldItsOwnWork(t *testing.T) {
	for _, how := range []string{"stop", "fail"} {
		t.Run(how, func(t *testing.T) {
			dir := fakeClaude(t, seenWork)
			chat := newSeenChat(t)
			if err := chat.turn(context.Background(), "hello"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ends := 0
			chat.event = func(kind string) {
				if kind == "message_end" {
					if ends++; how == "stop" {
						time.AfterFunc(100*time.Millisecond, cancel)
					}
				}
			}
			if err := chat.turn(ctx, "please "+how); err == nil {
				t.Fatal("the turn was meant to end badly")
			}
			chat.event = nil
			if err := chat.turn(context.Background(), "and now?"); err != nil {
				t.Fatal(err)
			}
			prompts := claudePrompts(t, dir)
			last := prompts[len(prompts)-1]
			if !strings.Contains(last, "and now?") {
				t.Fatalf("the last message is %s", last)
			}
			if strings.Contains(last, "THE FILE IT READ") || strings.Contains(last, "another model") {
				t.Errorf("Claude Code was told its own work: %s", last)
			}
		})
	}
}

// Nor does the run that goes on by itself after a usage limit.
func TestResumedRunNotToldItsOwnWork(t *testing.T) {
	dir := fakeClaude(t, seenWork)
	chat := newSeenChat(t)
	chat.cfg.AutoResume = &AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "wait"}}}
	if err := chat.turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := chat.turn(context.Background(), "please limit"); err != nil {
		t.Fatal(err)
	}
	prompts := claudePrompts(t, dir)
	last := prompts[len(prompts)-1]
	if !strings.Contains(last, "Continue the interrupted") {
		t.Fatalf("the last message is %s", last)
	}
	if strings.Contains(last, "THE FILE IT READ") || strings.Contains(last, "another model") {
		t.Errorf("Claude Code was told its own work: %s", last)
	}
}

// A message sent while Claude Code worked, and never read because the turn
// was stopped, still reaches it with the next one.
func TestUnreadMessageToldAgain(t *testing.T) {
	dir := fakeClaude(t, strings.Replace(seenWork, `"subtype":"init"`, `"subtype":"init","n":1`, 1))
	chat := newSeenChat(t)
	if err := chat.turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	chat.event = func(kind string) {
		switch kind {
		case "message_end":
			chat.mu.Lock()
			chat.steer = []Message{{Role: "user", Content: "USE THE BLUE ONE"}}
			chat.mu.Unlock()
		case "injected":
			once.Do(func() { time.AfterFunc(100*time.Millisecond, cancel) })
		}
	}
	if err := chat.turn(ctx, "please stop"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended with %v", err)
	}
	chat.event = nil
	if err := chat.turn(context.Background(), "and now?"); err != nil {
		t.Fatal(err)
	}
	prompts := claudePrompts(t, dir)
	last := prompts[len(prompts)-1]
	if !strings.Contains(last, "USE THE BLUE ONE") {
		t.Errorf("the unread message is lost: %s", last)
	}
	if strings.Contains(last, "THE FILE IT READ") {
		t.Errorf("Claude Code was told its own work: %s", last)
	}
}

// Of two messages waiting, the second is still unread while Claude Code
// answers the first.
func TestSecondWaitingMessageToldAgain(t *testing.T) {
	dir := fakeClaude(t, strings.Replace(seenWork, "*'please limit'*)", `*'please queue'*)
      sleep 1
      printf '%s\n' '{"type":"result","subtype":"success","result":"ok","session_id":"s-seen","queued_turn_count":2}'
      printf '%s\n' '{"type":"assistant","message":{"id":"m4","model":"claude","content":[{"type":"text","text":"on the first"}]}}'
      exec sleep 60 ;;
    *'please limit'*)`, 1))
	chat := newSeenChat(t)
	if err := chat.turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ends := 0
	chat.event = func(kind string) {
		if kind == "message_end" {
			if ends++; ends == 1 {
				chat.mu.Lock()
				chat.steer = []Message{{Role: "user", Content: "FIRST ONE"}, {Role: "user", Content: "SECOND ONE"}}
				chat.mu.Unlock()
			} else {
				time.AfterFunc(100*time.Millisecond, cancel)
			}
		}
	}
	if err := chat.turn(ctx, "please queue"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended with %v", err)
	}
	chat.event = nil
	if err := chat.turn(context.Background(), "and now?"); err != nil {
		t.Fatal(err)
	}
	prompts := claudePrompts(t, dir)
	if last := prompts[len(prompts)-1]; !strings.Contains(last, "SECOND ONE") || strings.Contains(last, "THE FILE IT READ") {
		t.Errorf("told %s", last)
	}
}

// Nor is it lost when a usage limit ends the turn first, and the run goes on
// by itself: it is told, without the work done before it.
func TestUnreadMessageToldAfterLimit(t *testing.T) {
	dir := fakeClaude(t, strings.Replace(seenWork, "*'please limit'*)", "*'please limit'*) sleep 1", 1))
	chat := newSeenChat(t)
	chat.cfg.AutoResume = &AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "wait"}}}
	if err := chat.turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	chat.event = func(kind string) {
		if kind == "message_end" {
			once.Do(func() {
				chat.mu.Lock()
				chat.steer = []Message{{Role: "user", Content: "USE THE BLUE ONE"}}
				chat.mu.Unlock()
			})
		}
	}
	if err := chat.turn(context.Background(), "please limit"); err != nil {
		t.Fatal(err)
	}
	prompts := claudePrompts(t, dir)
	last := prompts[len(prompts)-1]
	if !strings.Contains(last, "Continue the interrupted") || !strings.Contains(last, "USE THE BLUE ONE") {
		t.Errorf("the unread message is lost: %s", last)
	}
	if strings.Contains(last, "THE FILE IT READ") {
		t.Errorf("Claude Code was told its own work: %s", last)
	}
}

// A model that took over and met its own limit before a word has read
// nothing, whatever the one before it had.
func TestSeenStartsAgainWithEachRun(t *testing.T) {
	dir := fakeClaude(t, strings.Replace(seenWork, "'Continue the interrupted'*|*'and now?'*) ;;", "'Continue the interrupted'*) printf '{\"type\":\"rate_limit_event\",\"rate_limit_info\":{\"status\":\"rejected\",\"resetsAt\":%s}}\\n' \"$(date +%s)\"; continue ;;\n    *'and now?'*) ;;", 1))
	chat := newSeenChat(t)
	other := chat.cfg
	other.Session, other.SessionMark = "s-seen", 1
	chat.cfg.ResumeModel = func(context.Context, ResumeStep) (Config, error) {
		next := other
		next.Recall = func(context.Context) ([]ChatItem, error) {
			chat.mu.Lock()
			defer chat.mu.Unlock()
			return append([]ChatItem(nil), chat.items...), nil
		}
		return next, nil
	}
	chat.cfg.AutoResume = &AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "switch"}, {Action: "wait"}}}
	_ = chat.turn(context.Background(), "please limit")
	prompts := claudePrompts(t, dir)
	if len(prompts) != 3 {
		t.Fatalf("%d messages sent: %q", len(prompts), prompts)
	}
	for _, prompt := range prompts[1:] {
		if !strings.Contains(prompt, "THE FILE IT READ") {
			t.Errorf("the second model is not told what the first did: %s", prompt)
		}
	}
}

// steeredAgy is a fake agy: a message sent during "begin" leaves that answer
// going on for a while, and "broken" fails before a word.
func steeredAgy(t *testing.T) (prompts func() []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "prompts")
	script := `#!/usr/bin/env python3
import json, sys
def send(**o):
    sys.stdout.write(json.dumps(dict(jsonrpc="2.0", **o)) + "\n"); sys.stdout.flush()
def update(**u):
    send(method="session/update", params={"sessionId": "s", "update": u})
def say(text):
    update(sessionUpdate="agent_message_chunk", content={"type": "text", "text": text})
def tool(id, **u):
    update(sessionUpdate="tool_call", toolCallId=id, name="run_command", rawInput={"CommandLine": id}, **u)
busy = False
for line in sys.stdin:
    msg = json.loads(line)
    method, mid = msg.get("method"), msg.get("id")
    if method == "initialize":
        send(id=mid, result={"protocolVersion": 1, "agentCapabilities": {}})
    elif method in ("session/new", "session/resume"):
        send(id=mid, result={"sessionId": "s"})
    elif method == "session/prompt":
        text = msg["params"]["prompt"][0]["text"]
        open("` + log + `", "a").write(json.dumps(text) + "\n")
        if busy:
            tool("t1", status="completed", rawOutput={"output": "THE FILE IT READ"})
            say("still the first answer")
            tool("t2", status="in_progress")
        elif "begin" in text:
            busy = True
            tool("t1", status="in_progress")
        elif "broken" in text:
            send(id=mid, error={"code": 1, "message": "it broke"})
        else:
            say("WHAT IT SAID")
            send(id=mid, result={"stopReason": "end_turn"})
    elif mid is not None and method:
        send(id=mid, result={})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return func() (out []string) {
		data, _ := os.ReadFile(log)
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var text string
			_ = json.Unmarshal([]byte(line), &text)
			out = append(out, text)
		}
		return out
	}
}

// A message Antigravity had not read when the turn ended reaches it with the
// next one, without the work its session already holds.
func TestUnreadMessageToldAgainToAntigravity(t *testing.T) {
	for _, how := range []string{"steered, then stopped", "queued, then failed"} {
		t.Run(how, func(t *testing.T) {
			prompts := steeredAgy(t)
			chat := newSeenChat(t)
			chat.cfg.Provider = "antigravity"
			if err := chat.turn(context.Background(), "hello"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			text, unread, tools := "begin", "USE THE BLUE ONE", 0
			if how == "queued, then failed" {
				text, unread = "first", "broken USE THE BLUE ONE"
				chat.queue = []Message{{Role: "user", Content: unread}}
			} else {
				chat.event = func(kind string) {
					if kind == "tool" {
						if tools++; tools == 1 {
							chat.mu.Lock()
							chat.steer = []Message{{Role: "user", Content: unread}}
							chat.mu.Unlock()
						} else {
							time.AfterFunc(100*time.Millisecond, cancel)
						}
					}
				}
			}
			if err := chat.turn(ctx, text); err == nil {
				t.Fatal("the turn was meant to end badly")
			}
			chat.event = nil
			if err := chat.turn(context.Background(), "and now?"); err != nil && how != "queued, then failed" {
				t.Fatal(err)
			}
			sent := prompts()
			last := sent[len(sent)-1]
			if !strings.Contains(last, "and now?") || !strings.Contains(last, "USE THE BLUE ONE") {
				t.Errorf("the unread message is lost: %s", last)
			}
			if strings.Contains(last, "hello") || strings.Contains(last, "WHAT IT SAID") {
				t.Errorf("Antigravity was told its own work: %s", last)
			}
		})
	}
}

// Antigravity and Claude Code's system login keep a mark each: a turn of one
// must not say the other has seen it.
func TestAntigravityMarkIsItsOwn(t *testing.T) {
	prompts := steeredAgy(t)
	chat := newSeenChat(t)
	chat.cfg.SetClaudeSession("claude-1")
	chat.items = []ChatItem{{Kind: "user", Text: "one"}, {Kind: "assistant", Text: "by Claude"}}
	chat.cfg.SyncClaudeSession(2)
	chat.cfg.Provider = "antigravity"
	if err := chat.turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := HarnessMark(chat.cfg); got != len(chat.items) {
		t.Errorf("Antigravity's mark is %d of %d", got, len(chat.items))
	}
	chat.cfg.Provider = "claudecode"
	if got := HarnessMark(chat.cfg); got != 2 {
		t.Errorf("Claude Code's mark moved to %d", got)
	}
	// Claude Code goes on, then Antigravity comes back to its session.
	chat.cfg.SetClaudeSession("claude-1")
	chat.items = append(chat.items, ChatItem{Kind: "user", Text: "two"}, ChatItem{Kind: "assistant", Text: "MORE BY CLAUDE"})
	chat.cfg.SyncClaudeSession(len(chat.items))
	chat.cfg.Provider = "antigravity"
	if err := chat.turn(context.Background(), "and now?"); err != nil {
		t.Fatal(err)
	}
	sent := prompts()
	if last := sent[len(sent)-1]; !strings.Contains(last, "MORE BY CLAUDE") || strings.Contains(last, "WHAT IT SAID") {
		t.Errorf("Antigravity was told %q", last)
	}
}

func TestMeanwhile(t *testing.T) {
	items := []ChatItem{{Kind: "user", Text: "one"}, {Kind: "assistant", Text: "seen"}}
	cfg := Config{Provider: "claudecode", Model: "default", Recall: func(context.Context) ([]ChatItem, error) { return items, nil }}
	prompt := ChatItem{Kind: "user", Text: "next"}
	said := func(mark int) string { return meanwhile(context.Background(), cfg, mark) }

	items = append(items, ChatItem{Kind: "error", Text: StoppedText}, ChatItem{Kind: "note", Text: "TODO check"}, prompt)
	if got := said(2); got != "" {
		t.Errorf("1loop's own notes were told: %q", got)
	}
	items = append(items[:2:2], ChatItem{Kind: "user", Text: "two"}, ChatItem{Kind: "assistant", Text: "by another model"}, prompt)
	if got := said(2); !strings.Contains(got, "by another model") || strings.Contains(got, "seen") || strings.Contains(got, "next") {
		t.Errorf("told %q", got)
	}
	// 1.8 million characters filled the window and were compacted twice.
	items = append(items[:2:2], ChatItem{Kind: "tool", Tool: "shell", Text: strings.Repeat("x", 1_800_000)}, prompt)
	if got := len(said(2)); got > RecapBudget(cfg)+500 {
		t.Errorf("%d characters told without the user's choice", got)
	}
	cfg.HandoffApplied = true // the user chose to send it as it is
	if got := len(said(2)); got < 1_800_000 {
		t.Errorf("the chosen handoff was cut to %d characters", got)
	}
}

// Antigravity keeps the work of a stopped turn too: stopped while a command
// waits for approval, its session is still up to date with the chat.
func TestStoppedAntigravityTurnIsSeen(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	fakeAgyACP(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	last := ""
	emit := func(kind string, _ any) {
		switch kind {
		case "approval":
			cancel()
		case "tool", "session_synced":
			last = kind
		}
	}
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir()}
	if err := backend.runAntigravity(ctx, cfg, []Message{{Role: "user", Content: "list"}}, inbox, emit); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended with %v", err)
	}
	if last != "session_synced" {
		t.Errorf("after the call, the session was not marked as up to date (last event %q)", last)
	}
}
