// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// A closed pane or window leaves nothing in the lists a change of theme
// goes through: they kept all it had shown until 1loop quit.
func TestClosedPanesAndWindowsLeaveTheThemesLists(t *testing.T) {
	test.NewTempApp(t)
	window, _ := twoWindows(t)
	window.windows = window.windows[:1]
	window.window = test.NewWindow(nil)
	window.window.SetContent(window.build())
	window.window.Resize(fyne.NewSize(1400, 820))
	chat := &conversation{ID: "a", Title: "A"}
	window.chats = []*conversation{chat}
	sizes := func() []int {
		return []int{len(onRepaint), len(onBlurSync), len(extraRoots), len(glows), len(elementGlasses), len(lendViews), len(titleBars)}
	}
	before := sizes()
	for range 3 {
		pane := window.splitPane(chat, false)
		if pane == nil {
			t.Fatal("the window did not split")
		}
		if during := sizes(); during[0] <= before[0] || during[3] <= before[3] || during[4] <= before[4] {
			t.Fatalf("the pane is in no list: %v, then %v", before, during)
		}
		pane.closePane()
		if after := sizes(); !slices.Equal(before, after) {
			t.Fatalf("a pane closed: %v, then %v", before, after)
		}
		other := window.openWindow(chat)
		if other == nil {
			t.Fatal("no window opened")
		}
		other.closeAlone()
		if after := sizes(); !slices.Equal(before, after) {
			t.Fatalf("a window closed: %v, then %v", before, after)
		}
	}
}

// Fyne's walks are given the rows Layout shows, and every row while one may
// be shown elsewhere.
func TestTranscriptShownRows(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	ui := &desktopUI{}
	ui.items = &transcriptLayout{ui: ui}
	ui.items.reset()
	ui.transcript = container.New(ui.items)
	ui.transcript.Resize(fyne.NewSize(712, 4000))
	scroll := &kineticScroll{}
	scroll.Content = ui.transcript
	scroll.Resize(fyne.NewSize(712, 200))
	ui.scroll = scroll
	add := func() {
		row := canvas.NewRectangle(colText)
		row.SetMinSize(fyne.NewSize(712, 30))
		ui.transcript.Objects = append(ui.transcript.Objects, row)
	}
	check := func(when string, some bool) {
		t.Helper()
		shown := ui.items.Shown(ui.transcript.Objects)
		if some == (len(shown) == len(ui.transcript.Objects)) {
			t.Fatalf("%s: %d rows of %d", when, len(shown), len(ui.transcript.Objects))
		}
		for i, row := range ui.transcript.Objects {
			if row.Visible() && !slices.Contains(shown, row) {
				t.Fatalf("%s: row %d is visible and left out", when, i)
			}
		}
	}
	for range 200 {
		add()
	}
	check("before a layout", false)
	for _, offset := range []float32{0, 1500, 1e6, 700} {
		scroll.Offset.Y = offset
		relayout(ui.transcript)
		check("scrolled", true)
	}
	add()
	check("a row added", false)
	relayout(ui.transcript)
	check("laid out", true)
	old := ui.transcript.Objects[3]
	ui.transcript.Objects[3] = canvas.NewRectangle(colText)
	ui.items.replaced(old)
	check("a row replaced", false)
	relayout(ui.transcript)
	check("laid out again", true)
	ui.transcript.Objects = ui.transcript.Objects[:50]
	check("rows taken away", false)
}
