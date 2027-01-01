// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	}, Next: func() (Message, bool) { return Message{}, false }}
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
