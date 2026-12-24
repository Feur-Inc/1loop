// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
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

// Each chat of a server numbers its own tasks: one opened in a chat is not
// open in the next, nor shows the other's output. The server is asked only
// for what the user can see and what can still change.
func TestServerTasksPerChat(t *testing.T) {
	asked := make(chan string, 100)
	ui, remote, _ := serverWindow(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/tasks/") {
			asked <- r.URL.Path
			_, _ = w.Write([]byte(`{"output":"from ` + r.URL.Path + `"}`))
			return
		}
		_, _ = w.Write([]byte("{}"))
	})
	requests := func(wait time.Duration) (paths []string) { // those of the next moments
		for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			test.Drain()
			select {
			case path := <-asked:
				paths = append(paths, path)
			default:
			}
		}
		return paths
	}
	show := func(chat string, tasks ...agent.BackgroundTaskInfo) {
		openRead(remote, chat, 1, remoteapi.Item{ID: "u" + chat, Kind: "user", Text: chat})
		remote.syncTabs(remote.convs[chat], []remoteapi.Tab{{Key: "todo", Kind: "todo", Title: "Tasks"}})
		remote.meta.Tasks = tasks
		remote.showTab("todo")
		remote.renderTasks()
	}
	running := agent.BackgroundTaskInfo{ID: "1", Command: "make", Running: true, Started: time.Now()}
	silent := agent.BackgroundTaskInfo{ID: "2", Command: "sleep 9", Running: true, Silent: true, Started: time.Now()}
	ended := agent.BackgroundTaskInfo{ID: "3", Command: "ls", Started: time.Now(), Ended: time.Now()}
	show("c1", running, silent, ended)
	for _, id := range []string{"1", "2", "3"} {
		remote.openBackground(id)
	}
	if paths := requests(300 * time.Millisecond); len(paths) == 0 {
		t.Fatal("the open tasks were not read")
	}
	if row := remote.background.rows[2]; row.shown != "from /api/chats/c1/tasks/1" {
		t.Errorf("the open task shows %q", row.shown)
	}
	for range 3 {
		remote.renderTasks() // each second
		for _, path := range requests(100 * time.Millisecond) {
			if !strings.HasSuffix(path, "/1") {
				t.Errorf("%s was read again", path)
			}
		}
	}
	ui.panel.fold()
	remote.renderTasks()
	if paths := requests(100 * time.Millisecond); len(paths) != 0 {
		t.Errorf("read behind a folded panel: %q", paths)
	}
	ui.panel.unfold()

	show("c2", running)
	if row := remote.background.rows[0]; row.output != nil {
		t.Errorf("the other chat's task is open, with %q", row.shown)
	}
	remote.openBackground("1")
	if row := remote.background.rows[0]; row.shown != "Loading…" {
		t.Errorf("before its output came: %q", row.shown)
	}
	show("c1", running)
	if row := remote.background.rows[0]; row.output == nil {
		t.Error("the task opened before is closed")
	}
}
