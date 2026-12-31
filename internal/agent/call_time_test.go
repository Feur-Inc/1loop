// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"1loop/internal/core"
	"1loop/internal/settings"
)

func TestCallClock(t *testing.T) {
	start := time.UnixMilli(1_800_000_000_000)
	at := func(ms int64) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }

	var item ChatItem
	if item.RunningFor(at(5000)) != 0 {
		t.Fatal("a call held back already counts")
	}
	item.BeginCall(start)
	if got := item.RunningFor(at(4200)); got != 4200 {
		t.Fatalf("running for %d ms", got)
	}
	item.EndCall(ToolOutcome{Output: "ok", Elapsed: 4300 * time.Millisecond}, at(4310)) // the result comes a little late
	if item.Millis != 4300 || item.Started != 0 || item.RunningFor(at(9000)) != 0 || item.Text != "ok" {
		t.Fatalf("ended: %+v", item)
	}

	// Asked before it ran: the wait counts for nothing.
	item = ChatItem{}
	item.AskCall(at(0))
	if item.RunningFor(at(60_000)) != 0 {
		t.Fatal("the wait for an approval counts")
	}
	item.ResumeCall(at(60_000))
	item.BeginCall(at(60_001))
	item.EndCall(ToolOutcome{Elapsed: 2 * time.Second}, at(62_001))
	if item.Millis != 2000 {
		t.Fatalf("approved call: %d ms", item.Millis)
	}

	// Asked while it ran, by an engine that measures the wait too.
	item = ChatItem{}
	item.BeginCall(start)
	item.AskCall(at(3000))
	item.ResumeCall(at(63_000))
	if got := item.RunningFor(at(64_000)); got != 4000 {
		t.Fatalf("after the approval: %d ms", got)
	}
	item.EndCall(ToolOutcome{Elapsed: 65 * time.Second}, at(65_000))
	if item.Millis != 5000 {
		t.Fatalf("total with an approval in the middle: %d ms", item.Millis)
	}

	// Refused, or over in less than a millisecond.
	item = ChatItem{}
	item.EndCall(ToolOutcome{Err: errors.New("Command denied")}, start)
	if item.Millis != 0 || item.Failed != "Command denied" {
		t.Fatalf("refused: %+v", item)
	}
	item.EndCall(ToolOutcome{Elapsed: 40 * time.Microsecond}, start)
	if item.Millis != 1 {
		t.Fatalf("a fast call has no time: %d", item.Millis)
	}

	// Stopped while it ran, then while it waited for an approval.
	item = ChatItem{}
	item.BeginCall(start)
	item.StopCall(at(7500))
	if item.Millis != 7500 || item.Failed != StoppedCall || item.Started != 0 {
		t.Fatalf("stopped: %+v", item)
	}
	item = ChatItem{}
	item.BeginCall(start)
	item.AskCall(at(20))
	item.StopCall(at(7500))
	if item.Millis != 0 || item.Failed != StoppedCall {
		t.Fatalf("stopped before the approval: %+v", item)
	}
}

func TestStopOpenCalls(t *testing.T) {
	items := []ChatItem{{Kind: "tool", Millis: 12}, {Kind: "tool"}, {Kind: "tool", Started: 1_800_000_000_000, Text: "half"}}
	StopOpenCalls(items)
	if items[0].Failed != "" || items[0].Millis != 12 || items[1].Failed != "" {
		t.Fatalf("calls that were over changed: %+v", items[:2])
	}
	if items[2].Failed != StoppedCall || items[2].Started != 0 || items[2].Millis != 0 || items[2].Text != "half" {
		t.Fatalf("the call 1loop closed on: %+v", items[2])
	}
}

func TestAskingCall(t *testing.T) {
	items := []ChatItem{{}, {Started: 5}, {Started: 5}, {}}
	calls := map[string]int{"a": 1, "b": 2, "c": 3, "over": 0}
	states := map[int]string{1: "running", 2: "running", 3: "running"}
	for id, want := range map[string]int{"a": 1, "c": 3, "": 2, "a subagent's": 2, "over": 2} {
		if got := AskingCall(items, calls, states, map[string]any{"call": id}); got != want {
			t.Errorf("approval for %q: row %d, want %d", id, got, want)
		}
	}
	items[1].Started, items[2].Started = 0, 0
	if got := AskingCall(items, calls, states, map[string]any{}); got != 3 {
		t.Errorf("none begun: row %d, want the last", got)
	}
	if got := AskingCall(items, calls, nil, map[string]any{}); got != -1 {
		t.Errorf("no call open: row %d", got)
	}
}

// callRows follows a run's events as the desktop and the server do. The
// user takes wait to answer each approval.
type callRows struct {
	sync.Mutex
	items  []ChatItem
	calls  map[string]int
	states map[int]string
	asked  []int
	waits  AskedRows
}

func (rows *callRows) follow(backend *App, allow bool, wait time.Duration) emitter {
	rows.calls, rows.states = map[string]int{}, map[int]string{}
	return func(kind string, value any) {
		rows.Lock()
		defer rows.Unlock()
		switch kind {
		case "tool":
			outcome := value.(ToolOutcome)
			rows.calls[outcome.ID] = len(rows.items)
			rows.states[len(rows.items)] = "running"
			rows.items = append(rows.items, ChatItem{Kind: "tool", Tool: outcome.Name})
		case "approval":
			index := AskingCall(rows.items, rows.calls, rows.states, value.(map[string]any))
			rows.asked = append(rows.asked, index)
			rows.waits.Ask(value.(map[string]any), index)
			rows.items[index].AskCall(time.Now())
			rows.states[index] = "pending"
			id := value.(map[string]any)["id"].(string)
			time.AfterFunc(wait, func() { backend.Approve(id, allow) })
		case "approval_end":
			if index := rows.waits.End(value.(ApprovalEnd), rows.states); index >= 0 {
				rows.states[index] = "running"
				rows.items[index].ResumeCall(value.(ApprovalEnd).At)
			}
		case "tool_exec":
			outcome := value.(ToolOutcome)
			if outcome.Started.IsZero() {
				panic("tool_exec does not say when the call began")
			}
			rows.items[rows.calls[outcome.ID]].BeginCall(outcome.Started)
		case "tool_result":
			outcome := value.(ToolOutcome)
			index := rows.calls[outcome.ID]
			rows.items[index].EndCall(outcome, time.Now())
			delete(rows.states, index)
		}
	}
}

func took(t *testing.T, what string, item ChatItem, from, to int64) {
	t.Helper()
	if item.Millis < from || item.Millis > to {
		t.Errorf("%s: %d ms, want %d to %d", what, item.Millis, from, to)
	}
}

// 1loop's own loop: a command's time leaves the approval out, a refused one
// has none.
func TestShellTimeLeavesTheApprovalOut(t *testing.T) {
	for _, allow := range []bool{true, false} {
		backend, rows := &App{Approvals: map[string]chan ApprovalAnswer{}}, &callRows{}
		emit := rows.follow(backend, allow, 1500*time.Millisecond)
		call := ToolCall{ID: core.Identifier()}
		call.Function.Name, call.Function.Arguments = "shell", `{"command":"sleep 0.3"}`
		emit("tool_result", backend.executeTool(context.Background(), t.TempDir(), call, emit))
		if len(rows.asked) != 1 {
			t.Fatalf("asked %v", rows.asked)
		}
		if allow {
			took(t, "approved", rows.items[0], 300, 1400)
		} else {
			took(t, "refused", rows.items[0], 0, 0)
		}
	}
}

// Claude Code runs reads side by side and holds a command back: the
// approval is shown on the call it is about, and each keeps its own time.
func TestClaudeCallTimes(t *testing.T) {
	for _, allow := range []bool{true, false} {
		answer := `"content":"fetched"`
		if !allow {
			answer = `"is_error":true,"content":"The user denied this action."`
		}
		fakeClaude(t, fmt.Sprintf(`    printf '%%s\n' '{"type":"system","subtype":"init","session_id":"s","apiKeySource":"none"}'
    printf '%%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"tool_use","id":"fetch","name":"WebFetch","input":{"url":"https://example.test"}},{"type":"tool_use","id":"read","name":"Read","input":{"file_path":"/a"}},{"type":"tool_use","id":"bash","name":"Bash","input":{"command":"sleep 1"}}]}}'
    sleep 0.3
    printf '%%s\n' '{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"WebFetch","tool_use_id":"fetch","input":{"url":"https://example.test"}}}'
    IFS= read -r answer
    sleep 0.2
    printf '%%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"fetch",%s}]}}'
    printf '%%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"read","content":"text"}]}}'
    sleep 0.5
    printf '%%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bash","content":"ok"}]}}'
    printf '%%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s"}'`, answer))
		backend, rows := &App{Approvals: map[string]chan ApprovalAnswer{}}, &callRows{}
		cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir()}
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := backend.runClaudeCode(ctx, cfg, []Message{{Role: "user", Content: "go"}}, inbox, rows.follow(backend, allow, 1200*time.Millisecond))
		cancel()
		if err != nil || len(rows.items) != 3 || len(rows.asked) != 1 || rows.asked[0] != 0 {
			t.Fatalf("err %v, rows %+v, asked %v", err, rows.items, rows.asked)
		}
		if allow {
			took(t, "the approved fetch", rows.items[0], 200, 1100)
		} else {
			took(t, "the refused fetch", rows.items[0], 0, 0)
		}
		took(t, "the read beside it", rows.items[1], 1600, 4000)
		took(t, "the command held back", rows.items[2], 450, 1500)
	}
}

// Antigravity asks for a permission on a call it already called running.
func TestAntigravityCallTimes(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
		fakeAgyACP(t)
		backend, rows := &App{Approvals: map[string]chan ApprovalAnswer{}}, &callRows{}
		cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir()}
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "list"}}, inbox, rows.follow(backend, allow, 1500*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if len(rows.items) != 1 || len(rows.asked) != 1 {
			t.Fatalf("rows %+v, asked %v", rows.items, rows.asked)
		}
		if allow {
			took(t, "approved", rows.items[0], 1, 1000)
		} else {
			took(t, "refused", rows.items[0], 0, 0)
			if !strings.Contains(rows.items[0].Failed, "denied") {
				t.Errorf("refused call: %+v", rows.items[0])
			}
		}
	}
}

// Two calls of 1loop's own tools wait at once: each approval is shown on its
// own row, by the ID Claude Code gives, or by the tool and its arguments.
func TestMCPApprovalFindsItsCall(t *testing.T) {
	sort := `{"action":"set","key":"` + settings.KeyWorktreeSort + `","value":"name"}`
	for _, c := range []struct {
		name  string
		first string // the first row's arguments; the second row's are sort
		meta  string
	}{
		{"its ID", sort, `,"_meta":{"claudecode/toolUseId":"a","progressToken":2}`},
		{"its arguments", `{ "value":"off", "key":"` + settings.KeyMemory + `", "action":"set" }`, ""},
	} {
		_, access := fakeSettings()
		backend, rows := &App{Approvals: map[string]chan ApprovalAnswer{}}, &callRows{}
		emit := rows.follow(backend, false, time.Millisecond)
		endpoint, token, stop, err := backend.startTodoMCPServer(newTodoMCPBinding(context.Background(), Config{Settings: access}, emit))
		if err != nil {
			t.Fatal(err)
		}
		emit("tool", ToolOutcome{ID: "a", Name: "settings"})
		emit("tool", ToolOutcome{ID: "b", Name: "settings"})
		rows.Lock()
		rows.items[0].Args, rows.items[1].Args = c.first, sort
		rows.Unlock()
		for _, id := range []string{"a", "b"} {
			emit("tool_exec", ToolOutcome{ID: id, Started: time.Now()})
		}
		var arguments bytes.Buffer // the engine writes them its own way
		_ = json.Compact(&arguments, []byte(c.first))
		request, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"settings","arguments":`+arguments.String()+c.meta+`}}`))
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		stop()
		if len(rows.asked) != 1 || rows.asked[0] != 0 {
			t.Errorf("%s: asked on rows %v, want the first; %s", c.name, rows.asked, body)
		}
	}
}
