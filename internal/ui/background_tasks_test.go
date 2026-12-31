// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// Each chat of a server numbers its own tasks: a tab on one goes with its
// chat. The server is asked only for the output the user can see and that
// can still change.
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
	remote.openBackground("1")
	remote.syncTabs(remote.convs["c1"], []remoteapi.Tab{{Key: "todo", Kind: "todo", Title: "Tasks"}}) // the server lists no such tab
	if len(requests(300*time.Millisecond)) == 0 {
		t.Fatal("the task shown was not read")
	}
	page := remote.taskPages["1"]
	if page == nil || page.text != "from /api/chats/c1/tasks/1" || tabLabel(ui.panel.tabs[ui.panel.active]) != "make" {
		t.Fatalf("the tab shows %+v", page)
	}
	remote.openBackground("2")
	remote.openBackground("3")
	requests(300 * time.Millisecond)
	for range 3 {
		remote.renderTasks()                                            // each second
		if paths := requests(100 * time.Millisecond); len(paths) != 0 { // 3 has ended, 1 is behind it
			t.Errorf("read again: %q", paths)
		}
	}
	remote.openBackground("1")
	requests(100 * time.Millisecond)
	ui.panel.fold()
	remote.renderTasks()
	if paths := requests(100 * time.Millisecond); len(paths) != 0 {
		t.Errorf("read behind a folded panel: %q", paths)
	}
	ui.panel.unfold()

	show("c2", running)
	if len(remote.taskPages) != 0 {
		t.Error("the other chat's tasks are still open")
	}
	remote.openBackground("1")
	if page := remote.taskPages["1"]; page == nil || page.text != "" {
		t.Errorf("before its output came: %+v", page)
	}
}

// A last reading that fails is made again; a task the server no longer has
// has ended, and is not asked for without end.
func TestServerTaskOutputAfterAFailure(t *testing.T) {
	var calls, status atomic.Int32
	status.Store(http.StatusBadGateway)
	_, remote, _ := serverWindow(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/tasks/") {
			_, _ = w.Write([]byte("{}"))
			return
		}
		calls.Add(1)
		if code := int(status.Load()); code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		_, _ = w.Write([]byte(`{"output":"done"}`))
	})
	settle := func(page *backgroundPage) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); page.reading; time.Sleep(5 * time.Millisecond) {
			if test.Drain(); time.Now().After(end) {
				t.Fatal("no answer")
			}
		}
	}
	openRead(remote, "c1", 1, remoteapi.Item{ID: "u", Kind: "user", Text: "c1"})
	remote.syncTabs(remote.convs["c1"], []remoteapi.Tab{{Key: "todo", Kind: "todo", Title: "Tasks"}})
	remote.meta.Tasks = []agent.BackgroundTaskInfo{{ID: "1", Command: "ls", Started: time.Now(), Ended: time.Now()}, {ID: "2", Command: "make", Running: true, Started: time.Now()}}
	remote.openBackground("1")
	page := remote.taskPages["1"]
	settle(page)
	if page.complete || page.text != "" {
		t.Fatalf("after a failure: complete %v, %q", page.complete, page.text)
	}
	status.Store(http.StatusOK)
	remote.renderTasks() // the next second
	settle(page)
	if !page.complete || page.text != "done" {
		t.Fatalf("read again: complete %v, %q", page.complete, page.text)
	}

	status.Store(http.StatusNotFound)
	remote.openBackground("2")
	page = remote.taskPages["2"]
	settle(page)
	remote.meta.Tasks = nil
	remote.renderTasks()
	settle(page)
	if page.task.Running || page.state.Text != "Ended" || !page.complete {
		t.Fatalf("no longer listed: %q, complete %v", page.state.Text, page.complete)
	}
	before := calls.Load()
	remote.renderTasks()
	settle(page)
	if calls.Load() != before {
		t.Error("asked again for a task the server no longer has")
	}
}
