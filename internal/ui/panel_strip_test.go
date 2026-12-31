// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// Tabs show by family, in the order each was opened within it (#596).
func TestStripOrderByFamily(t *testing.T) {
	tabs := []panelTab{{kind: "terminal"}, {kind: "tool"}, {kind: "files"}, {kind: "todo"}, {kind: "tool"}, {kind: "server:browser"}, {kind: "terminal"}}
	got := fmt.Sprint(stripOrder(tabs))
	if want := "[3 1 4 0 6 5 2]"; got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
}

// Many tabs in a narrow panel: the arrows show and scroll the strip, each
// dimmed at its end, the tab shown is scrolled into view, and the list has
// every tab.
func TestStripArrowsAndList(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	panel := window.panel
	kinds := []string{"terminal", "files", "changes", "terminal", "github", "terminal", "files", "browser", "terminal", "changes", "terminal", "terminal"}
	for i, kind := range kinds {
		panel.tabs = append(panel.tabs, panelTab{kind: kind, title: fmt.Sprintf("Tab %d", i), icon: iconFolder, content: spacer(1, 1)})
	}
	panel.choose(0)
	panel.view.Resize(fyne.NewSize(420, 600))
	panel.header.Resize(fyne.NewSize(420, 44))
	panel.header.Refresh()
	panel.syncStripArrows()
	if !panel.stripLeft.Visible() || !panel.stripRight.Visible() {
		t.Fatalf("12 tabs in 420 points: arrows shown %v %v", panel.stripLeft.Visible(), panel.stripRight.Visible())
	}
	if !panel.stripLeft.disabled || panel.stripRight.disabled {
		t.Fatalf("at the start: left disabled %v, right disabled %v", panel.stripLeft.disabled, panel.stripRight.disabled)
	}
	panel.stripRight.onTap()
	if panel.strips.Offset.X <= 0 {
		t.Fatal("the right arrow did not scroll")
	}
	if panel.stripLeft.disabled {
		t.Fatal("scrolled: the left arrow is still dimmed")
	}
	// The last tab of the strip (a terminal, the last family's last) shown:
	// it is scrolled into view.
	last := stripOrder(panel.tabs)[len(panel.tabs)-1]
	panel.choose(last)
	panel.revealActive()
	view := panel.stripViews[last]
	if x := view.Position().X + view.Size().Width - panel.strips.Offset.X; x > panel.strips.Size().Width+1 {
		t.Fatalf("the tab shown ends at %v, past the strip's %v", x, panel.strips.Size().Width)
	}
	menu := 0
	for range stripOrder(panel.tabs) {
		menu++
	}
	if menu != len(kinds) {
		t.Fatalf("the list has %d tabs, want %d", menu, len(kinds))
	}
	// Few tabs: no arrows.
	panel.tabs = panel.tabs[:1]
	panel.choose(0)
	panel.header.Resize(fyne.NewSize(700, 44))
	panel.header.Refresh()
	panel.syncStripArrows()
	if panel.stripLeft.Visible() || panel.stripRight.Visible() {
		t.Fatal("one tab fits: the arrows still show")
	}
}

// The list button keeps its place while the panel is folded, when no frame
// lays its header out: after a look at a chat with many tabs, a chat's first
// tab opened the panel with the list button against the next one, where the
// right arrow had pushed it, until the window was resized.
func TestStripButtonsKeepTheirPlaces(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	panel := window.panel
	var next *tapRow // the button after the list
	for _, object := range panel.header.Objects {
		if box, ok := object.(*fyne.Container); ok {
			for _, inside := range box.Objects {
				if row, ok := inside.(*tapRow); ok && row.Visible() && next == nil {
					next = row
				}
			}
		}
	}
	left := func(object fyne.CanvasObject) float32 {
		at, ok := offsetIn(panel.header, object)
		if !ok {
			t.Fatal("not in the header")
		}
		return at.X
	}
	show := func(count int, width float32) {
		panel.tabs = nil
		for i := range count {
			panel.tabs = append(panel.tabs, panelTab{kind: "files", title: fmt.Sprintf("Folder %d", i), icon: iconFolder, content: spacer(1, 1)})
		}
		panel.active = min(0, count-1)
		panel.render()
		if arrows := count > 1; panel.stripLeft.Visible() != arrows || panel.stripRight.Visible() != arrows || panel.stripList.Visible() != (count > 0) {
			t.Fatalf("%d tabs: arrows shown %v %v, list %v", count, panel.stripLeft.Visible(), panel.stripRight.Visible(), panel.stripList.Visible())
		}
		if count > 0 {
			if gap := left(next) - left(panel.stripList) - panel.stripList.MinSize().Width; gap != theme.Padding() {
				t.Errorf("%d tabs: %v between the list and the next button, want %v", count, gap, theme.Padding())
			}
		}
		panel.header.Resize(fyne.NewSize(width, 44)) // each chat has its panel's width
	}
	panel.header.Resize(fyne.NewSize(400, 44))
	show(1, 400)
	show(12, 440)
	show(12, 480)
	show(0, 500)
	show(1, 500)
	show(12, 440)
	show(1, 400)
}

// A kind opened again is numbered: Terminal, Terminal 2, Terminal 3; a
// number is not taken twice while its tab is open.
func TestNextTitle(t *testing.T) {
	panel := &toolPanel{}
	for _, want := range []string{"Terminal", "Terminal 2", "Terminal 3"} {
		got := panel.nextTitle("terminal", "Terminal")
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		panel.tabs = append(panel.tabs, panelTab{kind: "terminal", title: got})
	}
	panel.tabs = panel.tabs[1:] // Terminal closed: 2 and 3 are open
	if got := panel.nextTitle("terminal", "Terminal"); got != "Terminal 4" {
		t.Fatalf("after closing the first: %q", got)
	}
}
