// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// A command that lasts says it runs, with its time, not that the agent
// waits for something: the clock is for the model, the background tasks
// and the usage limits.
func TestLongCommandSaysItRuns(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	call := agent.ToolOutcome{ID: "c1", Name: "shell", Args: `{"command":"go test ./..."}`}
	current.handle(uiEvent{"tool", call})
	current.handle(uiEvent{"tool_exec", call})
	time.Sleep(longCommand + 1200*time.Millisecond)
	var label, mark string
	fyne.DoAndWait(func() { label, mark = ui.thinkLabel.text, ui.workMark.state })
	if !strings.HasPrefix(label, "Running go test ./...… ") || !strings.HasSuffix(label, " s") || mark != "bash" {
		t.Fatalf("after %v: %q, ring %q; want the command running with its time", longCommand, label, mark)
	}
	current.handle(uiEvent{"activity", agent.Activity{State: "think"}}) // ends the counting
}

// During an outage the line says so, with the time it has lasted, then that
// the task resumes.
func TestOutageCountsUp(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	line := func() (label, mark string) {
		fyne.DoAndWait(func() { label, mark = ui.thinkLabel.text, ui.workMark.state })
		return label, mark
	}
	current.handle(uiEvent{"activity", agent.Activity{State: "offline", Since: time.Now().Add(-time.Minute)}})
	first, mark := line()
	if !strings.HasPrefix(first, "Connection lost, waiting for the internet: 1 min 0") || mark != "wait" {
		t.Fatalf("line: %q, ring %q", first, mark)
	}
	time.Sleep(1200 * time.Millisecond)
	if later, _ := line(); later == first {
		t.Errorf("the line still says %q a second later", first)
	}
	current.handle(uiEvent{"activity", agent.Activity{State: "reconnect"}})
	if back, mark := line(); back != "Connection back, resuming the task…" || mark != "wait" {
		t.Errorf("once back: %q, ring %q", back, mark)
	}
}

// A usage limit wait says what it waits for and counts the time left
// down, the line under the chat and the note alike.
func TestUsageLimitWaitCountsDown(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	until := time.Now().Add(2*time.Hour + 21*time.Minute + 30*time.Second)
	current.handle(uiEvent{"wait_note", agent.ChatItem{Kind: "note", Text: "Rate limit reached on opus. Waiting 2 h 22 min before continuing.", Until: until.UnixMilli()}})
	current.handle(uiEvent{"activity", agent.Activity{State: "limit", Detail: "opus", Until: until}})
	var first, mark string
	fyne.DoAndWait(func() { first, mark = ui.thinkLabel.text, ui.workMark.state })
	if !strings.HasPrefix(first, "Waiting for usage on opus to come back: 2 h 21 min ") || mark != "wait" {
		t.Fatalf("line: %q, ring %q", first, mark)
	}
	if chat.Items[len(chat.Items)-1].Until != until.UnixMilli() {
		t.Fatal("the note does not keep when the wait ends")
	}
	notes := func() (texts []string) {
		fyne.DoAndWait(func() {
			walkObjects(ui.window.Content(), func(object fyne.CanvasObject) {
				if flow, ok := object.(*flowText); ok && len(flow.spans) == 1 && strings.HasPrefix(flow.spans[0].text, "Rate limit reached") {
					texts = append(texts, flow.spans[0].text)
				}
			})
		})
		return texts
	}
	before := notes()
	time.Sleep(2100 * time.Millisecond)
	var later string
	fyne.DoAndWait(func() { later = ui.thinkLabel.text })
	after := notes()
	if later == first {
		t.Errorf("the line still says %q two seconds later", first)
	}
	if len(before) != 1 || len(after) != 1 || before[0] == after[0] || !strings.Contains(after[0], "Waiting 2 h 21 min ") {
		t.Errorf("the note did not count down: %q then %q", before, after)
	}
	current.handle(uiEvent{"activity", agent.Activity{State: "wait"}})
	fyne.DoAndWait(func() { later = ui.thinkLabel.text })
	if later != "Waiting for the model…" {
		t.Errorf("once usage is back: %q", later)
	}
}

// walkObjects visits every object drawn under root, widgets' parts included.
func walkObjects(root fyne.CanvasObject, visit func(fyne.CanvasObject)) {
	if root == nil {
		return
	}
	visit(root)
	switch object := root.(type) {
	case *fyne.Container:
		for _, child := range object.Objects {
			walkObjects(child, visit)
		}
	case fyne.Widget:
		if _, ok := object.(*flowText); ok {
			return
		}
		for _, child := range test.WidgetRenderer(object).Objects() {
			walkObjects(child, visit)
		}
	}
}
