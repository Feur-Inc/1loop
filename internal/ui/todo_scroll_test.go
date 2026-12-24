// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"encoding/json"
	"fmt"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// The Tasks list keeps its place as the agent changes it: scrolled to the
// end, it stays at the end of a shorter or longer list, an emptied one shows
// from its top, and further up nothing moves.
func TestTaskListKeepsItsPlace(t *testing.T) {
	test.NewTempApp(t)
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1400, 820))
	chat := &conversation{ID: "c", Title: "Chat", Config: agent.Config{Provider: "openai", Model: "gpt-5"}}
	ui.chats = []*conversation{chat}
	ui.openLocalChat(chat)
	list := func(n int) {
		t.Helper()
		items := make([]agent.TodoItem, n)
		for i := range items {
			items[i] = agent.TodoItem{ID: fmt.Sprint(i), Text: fmt.Sprintf("Task %d, with a text long enough to take a second line in the side panel", i), Status: "pending"}
		}
		data, _ := json.Marshal(items)
		todo := &agent.TodoState{}
		if err := json.Unmarshal(data, todo); err != nil {
			t.Fatal(err)
		}
		chat.Todo = todo
		ui.panel.todoChanged(chat)
	}
	list(60)
	ui.panel.openTodo()
	scroll := ui.panel.tabs[ui.panel.active].todoScroll
	end := func() float32 { return fyne.Max(0, scroll.Content.MinSize().Height-scroll.Size().Height) }
	check := func(what string, want float32) {
		t.Helper()
		if got := scroll.Offset.Y; got < want-1 || got > want+1 {
			t.Errorf("%s: the list is at %.0f, want %.0f", what, got, want)
		}
		if y := scroll.Content.Position().Y; y != -scroll.Offset.Y {
			t.Errorf("%s: the content is drawn at %.0f, the scroll at %.0f", what, y, scroll.Offset.Y)
		}
	}
	if end() < 1000 {
		t.Fatalf("the list only scrolls by %.0f", end())
	}
	scroll.ScrollToBottom()
	list(30)
	check("half the tasks removed, at the end", end())
	list(45)
	check("tasks added, at the end", end())
	view := scroll.Size().Height
	chat.ContextUsage = &agent.ContextUsage{Used: 50, Window: 100}
	for i := range 12 {
		chat.ContextUsage.Categories = append(chat.ContextUsage.Categories, agent.ContextCategory{ID: fmt.Sprint(i), Name: "Messages", Tokens: 4, Kind: "used"})
	}
	chat.Config.Provider = "claudecode"
	ui.panel.refreshTodoStatus()
	if scroll.Size().Height >= view {
		t.Fatalf("the context did not grow: the list still has %.0f", scroll.Size().Height)
	}
	check("the context grown under it, at the end", end())
	list(0)
	check("the list emptied", 0)

	list(60)
	check("a new list", 0)
	scroll.ScrollToOffset(fyne.NewPos(0, 200))
	list(50)
	check("the end removed, seen from further up", 200)
}
