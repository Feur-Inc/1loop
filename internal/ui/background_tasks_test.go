// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

// A command's state says how it ended and how long it ran (#597).
func TestBackgroundState(t *testing.T) {
	start := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		task   agent.BackgroundTaskInfo
		status string
		state  string
	}{
		{agent.BackgroundTaskInfo{Running: true, Started: start}, "in_progress", "Running · 42s"},
		{agent.BackgroundTaskInfo{Started: start, Ended: start.Add(3 * time.Second)}, "completed", "Done in 3s"},
		{agent.BackgroundTaskInfo{Started: start, Ended: start.Add(70 * time.Second), ExitCode: 2}, "pending", "Failed with code 2 after 1m10s"},
		{agent.BackgroundTaskInfo{Started: start, Ended: start.Add(5 * time.Second), Stopped: true, ExitCode: -1}, "pending", "Stopped after 5s"},
	}
	for _, c := range cases {
		status, state := backgroundState(c.task, start.Add(42*time.Second))
		if status != c.status || state != c.state {
			t.Errorf("%+v: %s %q, want %s %q", c.task, status, state, c.status, c.state)
		}
	}
}

// A task is listed at the end of the Tasks tab, opens on a click with its
// output, and there is no tab apart for it any more.
func TestBackgroundTasksInTasksTab(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat := window.chatByID("root")
	window.openLocalChat(chat)
	tasks := window.chatTasks(chat)
	tasks.Adopt(agent.BackgroundTaskInfo{ID: "b1", Command: "npm run dev"}, func() {})
	tasks.Adopt(agent.BackgroundTaskInfo{ID: "g1", Command: "sleep 30"}, nil)
	fyne.DoAndWait(func() { window.panel.openBackground(chat, "b1") })
	panel := window.panel.of(chat)
	tab := panel.tabs[panel.active]
	if tab.kind != "todo" || tab.background == nil || len(tab.background.rows) != 2 {
		t.Fatalf("tab %s with %+v", tab.kind, tab.background)
	}
	newest, asked := tab.background.rows[0], tab.background.rows[1]
	if newest.output != nil || asked.output == nil || asked.shown != "(no output yet)" {
		t.Errorf("open: %v %v %q", newest.output != nil, asked.output != nil, asked.shown)
	}
	tasks.EndAdopted("b1", 0, false, "ready on 3000\n")
	fyne.DoAndWait(func() {})
	fyne.DoAndWait(func() {
		tab := panel.tabs[panel.active]
		if row := tab.background.rows[1]; row.shown != "ready on 3000" || !strings.HasPrefix(row.state.Text, "Done in ") {
			t.Errorf("ended: %q %q", row.state.Text, row.shown)
		}
	})
	for _, tab := range panel.tabs {
		if tab.title == "Background" {
			t.Error("a Background tab is still there")
		}
	}
}

// The Background tab an earlier version saved opens as Tasks, once.
func TestSavedBackgroundTab(t *testing.T) {
	for _, saved := range [][]savedTab{{{Kind: "commands"}}, {{Kind: "todo"}, {Kind: "commands"}}, {{Kind: "commands"}, {Kind: "todo"}}} {
		window, _ := deleteTreeWindow(t)
		chat := window.chatByID("root")
		for active := range saved {
			chat.panel, chat.Panel = nil, &savedPanel{Open: true, Active: active, Tabs: saved}
			state := window.panel.stateOf(chat)
			if len(state.tabs) != 1 || state.tabs[0].kind != "todo" || state.active != 0 {
				t.Errorf("%v on %d: %d tabs, on %d", saved, active, len(state.tabs), state.active)
			}
		}
	}
}
