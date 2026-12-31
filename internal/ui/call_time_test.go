// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// panelFacts is the line under the heading of the call the panel shows.
func panelFacts(ui *desktopUI) string {
	var facts []string
	fyne.DoAndWait(func() {
		walkObjects(ui.panel.page, func(object fyne.CanvasObject) {
			if text, ok := object.(*canvas.Text); ok && text.TextSize == 12.5 && !text.TextStyle.Monospace && text.Text != "" {
				facts = append(facts, text.Text)
			}
		})
	})
	return strings.Join(facts, " | ")
}

func wantFacts(t *testing.T, ui *desktopUI, what, want string) {
	t.Helper()
	if got := panelFacts(ui); !regexp.MustCompile("^" + want + "$").MatchString(got) {
		t.Fatalf("%s: the panel says %q, want %q", what, got, want)
	}
}

func TestPanelCountsARunningCall(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	chat.run = &chatRun{turn: current, started: time.Now()}
	call := agent.ToolOutcome{ID: "c1", Name: "shell", Args: `{"command":"make"}`}
	current.handle(uiEvent{"tool", call})
	index := len(chat.Items) - 1
	ui.panel.open(chat, index)
	ui.panel.shown, ui.panel.target = 1, 1
	wantFacts(t, ui, "not begun", "Running…")

	// The open panel follows the approval, then the run, without a click.
	current.handle(uiEvent{"approval", map[string]any{"id": "a", "title": "Run a command?", "preview": "make"}})
	wantFacts(t, ui, "asked", "Awaiting your approval")
	current.handle(uiEvent{"approval_end", agent.ApprovalEnd{ID: "a", At: time.Now()}})
	call.Started = time.Now().Add(-64 * time.Second)
	current.handle(uiEvent{"tool_exec", call})
	wantFacts(t, ui, "running", `Running… \| 1m 04s`)
	time.Sleep(2200 * time.Millisecond) // nothing else happens: the clock alone
	wantFacts(t, ui, "two seconds later", `Running… \| 1m 0[67]s`)

	// Another call at the same time has its own clock.
	other := agent.ToolOutcome{ID: "c2", Name: "read_file", Args: `{"path":"a"}`, Started: time.Now().Add(-3 * time.Second)}
	current.handle(uiEvent{"tool", other})
	current.handle(uiEvent{"tool_exec", other})
	ui.panel.open(chat, index+1)
	wantFacts(t, ui, "the other call", `Running… \| 3 s`)

	// Over: the time in all, the one of the conversation's row.
	call.Elapsed = 66300 * time.Millisecond
	current.handle(uiEvent{"tool_result", call})
	ui.panel.open(chat, index)
	wantFacts(t, ui, "over", `Exit 0 \| 1m 06s`)
	if row, ok := ui.liveView(chat, index).(*toolRow); !ok || elapsed(row.item.Millis) != "1m 06s" {
		t.Fatalf("the conversation's row says %+v", row)
	}

	// The turn is stopped: how long the call had run.
	ui.panel.open(chat, index+1)
	current.finish()
	wantFacts(t, ui, "stopped", `Stopped before it finished \| \d(\.\d)? s`)
	chat.run = nil
	ui.panel.render()
	wantFacts(t, ui, "the chat at rest", `Stopped before it finished \| \d(\.\d)? s`)

	for want, item := range map[string]agent.ChatItem{
		`Exit 2 \| 850 ms`: {Kind: "tool", Tool: "shell", Failed: "exit status 2", Millis: 850},
		"Exit 0":           {Kind: "tool", Tool: "shell"}, // saved before calls kept their time
		"Denied":           {Kind: "tool", Tool: "shell", Failed: errors.New("Command denied").Error()},
	} {
		chat.Items = append(chat.Items, item)
		ui.panel.open(chat, len(chat.Items)-1)
		wantFacts(t, ui, "a call at rest", want)
	}
}

// Folded, the panel's clock rests; it is right again once open.
func TestFoldedPanelDoesNotCount(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	chat.run = &chatRun{turn: current, started: time.Now()}
	call := agent.ToolOutcome{ID: "c1", Name: "shell", Args: `{"command":"make"}`, Started: time.Now().Add(-10*time.Second - 300*time.Millisecond)}
	current.handle(uiEvent{"tool", call})
	current.handle(uiEvent{"tool_exec", call})
	fyne.DoAndWait(func() { ui.panel.unfold(); ui.panel.open(chat, len(chat.Items)-1) })
	wantFacts(t, ui, "open", `Running… \| 10 s`)
	fyne.DoAndWait(ui.panel.fold)
	time.Sleep(1500 * time.Millisecond)
	wantFacts(t, ui, "folded", `Running… \| 10 s`)
	fyne.DoAndWait(ui.panel.unfold)
	wantFacts(t, ui, "open again", `Running… \| 1[12] s`)
	time.Sleep(1200 * time.Millisecond)
	wantFacts(t, ui, "a second later", `Running… \| 1[34] s`)
	fyne.DoAndWait(current.finish)
}

// Two calls wait for an answer each: the first answer resumes its own only.
func TestEachApprovalResumesItsCall(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	chat.run = &chatRun{turn: current, started: time.Now()}
	for _, id := range []string{"c1", "c2"} {
		call := agent.ToolOutcome{ID: id, Name: "mcp__1loop_todo__" + id, Args: "{}", Started: time.Now()}
		current.handle(uiEvent{"tool", call})
		current.handle(uiEvent{"tool_exec", call})
	}
	last := len(chat.Items) - 1
	for _, id := range []string{"a", "b"} { // the engine does not say whose they are
		current.handle(uiEvent{"approval", map[string]any{"id": id, "title": "Go on?", "preview": ""}})
	}
	if current.states[last] != "pending" || current.states[last-1] != "pending" {
		t.Fatalf("both wait: %v", current.states)
	}
	current.handle(uiEvent{"approval_end", agent.ApprovalEnd{ID: "a", At: time.Now()}})
	if current.states[last] != "running" || current.states[last-1] != "pending" {
		t.Fatalf("one was answered: %v", current.states)
	}
	current.handle(uiEvent{"approval_end", agent.ApprovalEnd{ID: "b", At: time.Now()}})
	if current.states[last-1] != "running" {
		t.Fatalf("both were answered: %v", current.states)
	}
	current.finish()
}

// A server's call counts from what the server says it has run, on this
// computer's clock.
func TestPanelCountsAServersCall(t *testing.T) {
	ui, remote, _ := serverWindow(t, nil)
	running := remoteapi.Item{ID: "t1", Kind: "tool", Tool: "shell", Args: `{"command":"make"}`, State: "running", Ran: 5200}
	openRead(remote, "c1", 10, remoteapi.Item{ID: "u1", Kind: "user", Text: "hello"}, running)
	ui.panel.open(remote.convs["c1"], 1)
	ui.panel.shown, ui.panel.target = 1, 1
	wantFacts(t, ui, "running", `Running… \| 5 s`)
	pending := running
	pending.State, pending.Ran = "pending", 0
	remote.apply(itemEvent(t, "c1", 1, pending, 11))
	wantFacts(t, ui, "asked", "Awaiting your approval")
	done := running
	done.State, done.Ran, done.Millis = "done", 0, 6100
	remote.apply(itemEvent(t, "c1", 1, done, 12))
	wantFacts(t, ui, "over", `Exit 0 \| 6.1 s`)
}
