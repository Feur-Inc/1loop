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
	time.Sleep(longCall + 1200*time.Millisecond)
	var label, mark string
	fyne.DoAndWait(func() { label, mark = ui.thinkLabel.text, ui.workMark.state })
	if !strings.HasPrefix(label, "Running go test ./...… ") || !strings.HasSuffix(label, " s") || mark != "bash" {
		t.Fatalf("after %v: %q, ring %q; want the command running with its time", longCall, label, mark)
	}
	current.handle(uiEvent{"activity", agent.Activity{State: "think"}}) // ends the counting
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

// A command too long for the line is cut short before its time, which moves
// without moving the text or playing the change of activity again.
func TestActivityLineKeepsItsTime(t *testing.T) {
	test.NewApp()
	motion := animationsOff
	animationsOff = false
	defer func() { animationsOff = motion }()
	line := newWorkLine()
	line.Resize(fyne.NewSize(300, line.MinSize().Height))
	command := "Running mkdir -p shots/fake; cat > shots/fake/claude; go test ./internal/ui -run Activity…"
	line.SetText(command)
	line.SetText(command + " 9 s")
	cut := line.label.Text
	if line.clock.Text != "9 s" || !strings.HasSuffix(cut, "…") || !strings.HasPrefix(command, strings.TrimSuffix(cut, "…")) {
		t.Fatalf("shown: %q %q", cut, line.clock.Text)
	}
	for _, spent := range []string{"9 s", "10 s", "1 min 27 s", "2 h 01 min 27 s"} {
		line.SetText(command + " " + spent)
		if end := line.clock.Position().X + line.clock.MinSize().Width; end > 300 || line.clock.Text != spent {
			t.Errorf("%s ends at %v of 300, shown %q", spent, end, line.clock.Text)
		}
		if spent == "10 s" && line.label.Text != cut {
			t.Errorf("the text moved with the time: %q then %q", cut, line.label.Text)
		}
		if line.roll != nil {
			t.Fatalf("%s: the time alone plays the change of activity", spent)
		}
	}
	line.SetText("Waiting for usage to come back: 1 min 00 s left…")
	stopMotion(&line.roll)
	if line.SetText("Waiting for usage to come back: 59 s left…"); line.roll != nil {
		t.Error("a countdown plays the change of activity")
	}
	if line.SetText("Thinking…"); line.roll == nil {
		t.Error("a new activity does not rise in")
	}
}

// What lasts is lit, until the next activity; not what waits for the user.
func TestActivityLineLightsWhatLasts(t *testing.T) {
	test.NewApp()
	motion, after := animationsOff, lightAfter
	animationsOff, lightAfter = false, 20*time.Millisecond
	defer func() { animationsOff, lightAfter = motion, after }()
	line := newWorkLine()
	line.Resize(fyne.NewSize(300, line.MinSize().Height))
	lit := func(within time.Duration) (on bool) {
		for end := time.Now().Add(within); time.Now().Before(end) && !on; time.Sleep(5 * time.Millisecond) {
			fyne.DoAndWait(func() { on = line.light != nil })
		}
		return on
	}
	do := func(change func()) { fyne.DoAndWait(change) }
	if do(func() { line.SetText("Running make…") }); lit(100 * time.Millisecond) {
		t.Error("lit off the screen")
	}
	if do(func() { line.setShown(true) }); !lit(5 * time.Second) {
		t.Fatal("never lit")
	}
	if do(func() { line.SetText("Running make… 6 s") }); !lit(time.Millisecond) {
		t.Error("the time puts the light out")
	}
	do(func() {
		if line.lightAt(0.5); !line.bands[0].Visible() {
			t.Error("no light half way")
		}
		if line.lightAt(1.2); line.bands[0].Visible() {
			t.Error("lit between two passes")
		}
		if line.SetText("Waiting for your approval: Run a command…"); line.light != nil {
			t.Error("a new activity keeps the light")
		}
	})
	if lit(100 * time.Millisecond) {
		t.Error("lit while it waits for the user")
	}
	do(func() { line.SetText("Thinking…") })
	if !lit(5 * time.Second) {
		t.Error("thinking is never lit")
	}
	if do(func() { line.setShown(false) }); line.light != nil {
		t.Error("lit off the screen")
	}
}

// Of two calls side by side, the one still at work has the line, with its
// own time.
func TestActivityLineFollowsTheCallStillRunning(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	slow := agent.ToolOutcome{ID: "c1", Name: "shell", Args: `{"command":"make slow"}`}
	quick := agent.ToolOutcome{ID: "c2", Name: "read_file", Args: `{"path":"a.go"}`}
	for _, call := range []agent.ToolOutcome{slow, quick} {
		current.handle(uiEvent{"tool", call})
		current.handle(uiEvent{"tool_exec", call})
	}
	current.running[0].started = time.Now().Add(-time.Minute)
	if current.label != "Reading a.go…" {
		t.Fatalf("both at work: %q", current.label)
	}
	current.handle(uiEvent{"tool_result", quick})
	if current.label != "Running make slow… 1 min 00 s" || current.mark != "bash" {
		t.Errorf("one at work: %q, ring %q", current.label, current.mark)
	}
	current.handle(uiEvent{"tool_result", slow})
	if current.label != "Waiting for the model…" {
		t.Errorf("none at work: %q", current.label)
	}
}

// One background task ending does not start the wait for the others again.
func TestBackgroundWaitKeepsItsTime(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	current := ui.newTurn(chat, chat.Config)
	current.handle(uiEvent{"activity", agent.Activity{State: "background", Detail: "2 background tasks"}})
	current.idleSince = time.Now().Add(-90 * time.Second)
	current.handle(uiEvent{"activity", agent.Activity{State: "background", Detail: "npm test"}})
	if want := "Waiting for the background task “npm test”… 1 min 30 s"; current.label != want {
		t.Errorf("one task left: %q, want %q", current.label, want)
	}
	current.handle(uiEvent{"activity", agent.Activity{State: "think"}})
	current.handle(uiEvent{"activity", agent.Activity{State: "background", Detail: "npm test"}})
	if want := "Waiting for the background task “npm test”…"; current.label != want {
		t.Errorf("a new wait: %q", current.label)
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
