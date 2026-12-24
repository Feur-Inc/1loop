// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

// The pointer crossing several rows quickly shows one ⋯, the last row's:
// the others do not wait for their grace period to go.
func TestOneMoreButtonAtATime(t *testing.T) {
	ui := sidebarUI(t)
	var rows, buttons []*tapRow
	for _, name := range []string{"one", "two", "three"} {
		row := newRow(name, nil, styleNav, func() {})
		stack := ui.withMore(row, func(fyne.CanvasObject) *sheet { return nil }).(*fyne.Container)
		rows = append(rows, row)
		buttons = append(buttons, findMore(t, stack))
	}
	shown := func() (n int) {
		for _, button := range buttons {
			if button.Visible() {
				n++
			}
		}
		return
	}
	for i, row := range rows {
		if i > 0 {
			rows[i-1].MouseOut()
		}
		row.MouseIn(nil)
		if shown() != 1 || !buttons[i].Visible() {
			t.Fatalf("on row %d: %d buttons show", i, shown())
		}
	}
	// From the row to its own button: it stays.
	rows[2].MouseOut()
	buttons[2].MouseIn(nil)
	graceOver := func() {
		time.Sleep(150 * time.Millisecond)
		test.Drain() // what the timers handed to the UI thread
	}
	graceOver()
	if shown() != 1 || !buttons[2].Visible() {
		t.Error("the button went away under the pointer")
	}
	buttons[2].MouseOut()
	if !buttons[2].Visible() {
		t.Error("no grace period")
	}
	graceOver()
	if shown() != 0 {
		t.Error("the button stays once the pointer has left")
	}
}

func findMore(t *testing.T, object fyne.CanvasObject) *tapRow {
	t.Helper()
	var found *tapRow
	var walk func(fyne.CanvasObject)
	walk = func(object fyne.CanvasObject) {
		switch object := object.(type) {
		case *tapRow:
			if object.icon == iconMore {
				found = object
			}
		case *fyne.Container:
			for _, child := range object.Objects {
				walk(child)
			}
		case *container.Scroll:
			walk(object.Content)
		}
	}
	walk(object)
	if found == nil {
		t.Fatal("no ⋯ button")
	}
	return found
}
