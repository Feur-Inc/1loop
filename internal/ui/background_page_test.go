// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

// A task is listed by its title at the end of the Tasks tab. A click opens
// a tab of its own, with its whole command and its output, which stays once
// the task left the list and is not saved with the chat.
func TestBackgroundTaskTab(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat := window.chatByID("root")
	window.openLocalChat(chat)
	tasks := window.chatTasks(chat)
	command := "cd ~/projects/shop &&\nnpm run dev -- --port 3000"
	tasks.Adopt(agent.BackgroundTaskInfo{ID: "b1", Title: "Dev server", Command: command}, func() {})
	tasks.Adopt(agent.BackgroundTaskInfo{ID: "g1", Command: "cd /tmp; sleep 30"}, nil)
	panel := window.panel.of(chat)
	fyne.DoAndWait(panel.openTodo)
	list := panel.tabs[panel.active]
	if shown := strings.Join(texts(list.todoView), "|"); !strings.Contains(shown, "Dev server") || !strings.Contains(shown, "|sleep 30") || strings.Contains(shown, "cd ") {
		t.Errorf("listed as %s", shown)
	}
	fyne.DoAndWait(func() { panel.openBackground(chat, "b1") })
	tab := panel.tabs[panel.active]
	if tab.kind != "task" || tabLabel(tab) != "Dev server" || len(panel.tabs) != 2 {
		t.Fatalf("%d tabs, on %s %q", len(panel.tabs), tab.kind, tabLabel(tab))
	}
	if got := strings.Join(tab.task.wells[0].lines, "\n"); got != command {
		t.Errorf("the command: %q", got)
	}
	if shown := texts(tab.task.box); !slices.Contains(shown, "No output yet") {
		t.Errorf("before any output: %q", shown)
	}
	fyne.DoAndWait(func() { panel.openTodo(); panel.openBackground(chat, "b1") })
	if len(panel.tabs) != 2 {
		t.Errorf("opened again: %d tabs", len(panel.tabs))
	}
	tasks.EndAdopted("b1", 0, false, "ready on 3000\n")
	fyne.DoAndWait(func() {})
	fyne.DoAndWait(func() {
		if page := tab.task; page.text != "ready on 3000" || !strings.HasPrefix(page.state.Text, "Done in ") {
			t.Errorf("ended: %q %q", page.state.Text, page.text)
		}
		tab.task.read(&agent.BackgroundTasks{}) // no longer kept
		if tab.task.text != "ready on 3000" {
			t.Errorf("after it left the list: %q", tab.task.text)
		}
	})
	panel.stash()
	for _, saved := range chat.Panel.Tabs {
		if saved.Kind == "task" {
			t.Error("the tab is saved with the chat: its task ends with 1loop")
		}
	}
}

// A task can end, and leave the list, while its chat is not on screen: its
// tab there still says so when the chat comes back.
func TestBackgroundTabOfAnotherChat(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat := window.chatByID("root")
	window.openLocalChat(chat)
	tasks, panel := window.chatTasks(chat), window.panel.of(chat)
	for _, id := range []string{"b1", "b2"} {
		tasks.Adopt(agent.BackgroundTaskInfo{ID: id, Title: id, Command: "make"}, func() {})
		fyne.DoAndWait(func() { panel.openBackground(chat, id) })
	}
	pages := map[string]*backgroundPage{}
	for _, tab := range panel.tabs {
		if tab.task != nil {
			pages[tab.ref] = tab.task
		}
	}
	fyne.DoAndWait(func() { panel.switchTo(nil) })
	tasks.EndAdopted("b1", 0, false, "built\n")
	fyne.DoAndWait(func() {})
	fyne.DoAndWait(func() {
		if page := pages["b1"]; page.task.Running || page.text != "built" {
			t.Errorf("behind: %q %q", page.state.Text, page.text)
		}
		page := pages["b2"]
		page.read(&agent.BackgroundTasks{}) // no longer kept, its end never seen
		if page.task.Running || page.state.Text != "Ended" {
			t.Errorf("no longer kept: %q", page.state.Text)
		}
	})
}

// New output takes the place of the old in the same well.
func TestBackgroundPageOutput(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	page := newBackgroundPage(window, agent.BackgroundTaskInfo{ID: "1", Title: "Logs", Command: "tail -f log", Running: true, Started: time.Now()}, func() {})
	page.scroll.Resize(fyne.NewSize(400, 300))
	page.write(strings.Repeat("line\n", 100), true)
	well := page.written
	page.write(strings.Repeat("line\n", 100)+"last", true)
	if page.written != well || well.lines[len(well.lines)-1] != "last" || page.scroll.Offset.Y != 0 {
		t.Errorf("%d lines, scrolled to %v", len(well.lines), page.scroll.Offset.Y)
	}
	page.scroll.ScrollToBottom()
	end := page.scroll.Offset.Y
	page.write(strings.Repeat("line\n", 200), true)
	if page.scroll.Offset.Y <= end {
		t.Errorf("a reader at the end is left at %v of %v", page.scroll.Offset.Y, page.scroll.Content.MinSize().Height)
	}
}
