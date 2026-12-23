// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/scrollbar"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// The chat list's bar is drawn beside its rows, never over them: at rest and
// at its widest. The rows end where the ones above and below the list do.
func TestSidebarBarIsBesideTheRows(t *testing.T) {
	test.NewTempApp(t)
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1180, 500))
	ui.chats = nil
	for i := range 40 {
		folder := fmt.Sprintf("/p/%d", i)
		ui.projects = append(ui.projects, folder)
		ui.chats = append(ui.chats, &conversation{ID: fmt.Sprint(i), Title: "A chat with a rather long title", Config: agent.Config{Workspace: folder}})
	}
	ui.renderChats()
	scroll := ui.sideScroller()
	if scroll == nil || len(scroll.Bars()) == 0 {
		t.Fatal("the list has no bar")
	}
	driver := fyne.CurrentApp().Driver()
	right := func(object fyne.CanvasObject) float32 {
		return driver.AbsolutePositionForObject(object).X + object.Size().Width
	}
	bar := right(scroll) - scrollbar.Edge - scrollbar.Wide // its left edge, at its widest
	rows := 0
	for _, object := range ui.projectList.Objects {
		row := firstRow(object)
		if row == nil {
			continue
		}
		rows++
		if end := right(row); end > bar {
			t.Fatalf("%q ends at %.0f, under the bar that starts at %.0f", row.text, end, bar)
		}
		if end := right(ui.newChat); right(row) != end {
			t.Fatalf("%q ends at %.0f, New chat at %.0f", row.text, right(row), end)
		}
	}
	if rows < 40 || right(ui.connections) != right(ui.newChat) {
		t.Fatalf("%d rows; Settings ends at %.0f, New chat at %.0f", rows, right(ui.connections), right(ui.newChat))
	}
}
