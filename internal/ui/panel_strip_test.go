// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

// Tabs show by family, in the order each was opened within it (#596).
func TestStripOrderByFamily(t *testing.T) {
	tabs := []panelTab{{kind: "terminal"}, {kind: "tool"}, {kind: "files"}, {kind: "todo"}, {kind: "tool"}, {kind: "server:browser"}, {kind: "terminal"}}
	got := fmt.Sprint(stripOrder(tabs))
	if want := "[3 1 4 0 6 5 2]"; got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
}

// stripWindow is a window whose panel holds tabs of these kinds, the strip
// width points wide.
func stripWindow(t *testing.T, width float32, kinds ...string) *toolPanel {
	t.Helper()
	window, _ := deleteTreeWindow(t)
	panel := window.panel
	for i, kind := range kinds {
		panel.tabs = append(panel.tabs, panelTab{kind: kind, title: fmt.Sprintf("Tab number %d", i), icon: iconFolder, content: spacer(1, 1)})
	}
	panel.target, panel.shown = 1, 1
	panel.choose(0)
	panel.strip.Resize(fyne.NewSize(width, stripHeight))
	return panel
}

// inStrip are the tabs drawn in the strip, by their place in the panel. It
// fails when two of them overlap or one leaves the strip.
func inStrip(t *testing.T, panel *toolPanel) []int {
	t.Helper()
	strip := panel.strip
	end, room := float32(0), strip.Size().Width
	if strip.more.Visible() {
		room = strip.more.Position().X
	}
	var drawn []int
	for _, tab := range strip.tabs {
		view := strip.views[tab.key]
		if tab.heading || !view.Visible() {
			continue
		}
		if x := view.Position().X; x < end {
			t.Fatalf("%q starts at %v, over the tab that ends at %v", tab.label, x, end)
		}
		end = view.Position().X + view.Size().Width
		if end > room {
			t.Fatalf("%q ends at %v, the strip's room at %v", tab.label, end, room)
		}
		for i := range panel.tabs {
			if keyOfTab(panel.owner, panel.tabs[i]) == tab.key {
				drawn = append(drawn, i)
			}
		}
	}
	return drawn
}

// Whatever the number of tabs and the width, nothing overlaps, the tab shown
// is in the strip, and the list's button counts exactly those that are not.
func TestStripFitsAnyWidth(t *testing.T) {
	kinds := []string{"todo", "tool", "tool", "terminal", "files", "tool", "changes", "browser", "tool", "terminal", "github", "tool", "tool", "terminal", "tool", "tool", "browser", "tool", "tool", "tool"}
	for _, count := range []int{1, 3, 8, 20} {
		panel := stripWindow(t, 400, kinds[:count]...)
		for _, width := range []float32{120, 200, 280, 400, 700, 1100, 4000} {
			panel.strip.Resize(fyne.NewSize(width, stripHeight))
			for shown := range panel.tabs {
				panel.choose(shown)
				drawn := inStrip(t, panel)
				if !slices.Contains(drawn, shown) {
					t.Fatalf("%d tabs in %v: the tab shown, %d, is not among %v", count, width, shown, drawn)
				}
				if hidden := count - len(drawn); panel.strip.hidden != hidden || panel.strip.more.Visible() != (hidden > 0) {
					t.Fatalf("%d tabs in %v: %d are hidden, the button says %d (shown: %v)", count, width, hidden, panel.strip.hidden, panel.strip.more.Visible())
				}
			}
		}
		if len(inStrip(t, panel)) != count {
			t.Fatalf("%d tabs do not all show in 4000 points", count)
		}
	}
}

// Showing a tab that is in the strip moves none of them: what the pointer
// aims at stays there, roomy or crowded. Nothing slides either.
func TestShowingATabMovesNone(t *testing.T) {
	for _, width := range []float32{420, 700, 1600} {
		panel := stripWindow(t, width, "todo", "tool", "tool", "terminal", "files", "tool", "tool", "terminal")
		places := func() string {
			var out []string
			for _, i := range inStrip(t, panel) {
				view := panel.strip.views[keyOfTab(panel.owner, panel.tabs[i])]
				out = append(out, fmt.Sprint(i, view.Position(), view.Size()))
			}
			return strings.Join(out, " ")
		}
		before := places()
		for _, i := range inStrip(t, panel) {
			view := panel.strip.views[keyOfTab(panel.owner, panel.tabs[i])]
			view.Tapped(&fyne.PointEvent{Position: fyne.NewPos(20, 19)})
			if panel.active != i {
				t.Fatalf("a click on tab %d shows %d", i, panel.active)
			}
			if now := places(); now != before {
				t.Fatalf("in %v, showing tab %d moved the tabs:\n%s\n%s", width, i, before, now)
			}
		}
	}
}

// Crowded, the strip keeps the tabs used last, and no title under the width
// it can be read at.
func TestStripKeepsTheLastUsed(t *testing.T) {
	panel := stripWindow(t, 420, "tool", "tool", "tool", "tool", "tool", "tool", "tool", "tool")
	for _, i := range []int{6, 1, 4} {
		panel.choose(i)
	}
	drawn := inStrip(t, panel)
	if !slices.Contains(drawn, 4) || !slices.Contains(drawn, 1) || slices.Contains(drawn, 2) {
		t.Fatalf("after 6, 1 and 4, the strip shows %v", drawn)
	}
	for _, i := range drawn {
		if width := panel.strip.views[keyOfTab(panel.owner, panel.tabs[i])].Size().Width; width < tabLeast {
			t.Fatalf("tab %d is %v wide, under %v", i, width, float32(tabLeast))
		}
	}
}

// The header's buttons stay beside the strip, in order, whatever shows (the
// list's button used to end up under the +).
func TestPanelHeaderButtonsNeverOverlap(t *testing.T) {
	panel := stripWindow(t, 400, "tool", "tool", "tool", "tool", "tool", "tool")
	panel.header.Resize(fyne.NewSize(360, stripHeight))
	check := func(when string) {
		t.Helper()
		inStrip(t, panel)
		end := float32(0)
		for i, object := range panel.header.Objects {
			if !object.Visible() {
				continue
			}
			if x := object.Position().X; x < end {
				t.Fatalf("%s: object %d of the header starts at %v, the one before ends at %v", when, i, x, end)
			}
			end = object.Position().X + object.Size().Width
		}
		if end > 360 {
			t.Fatalf("%s: the header ends at %v", when, end)
		}
	}
	check("six tabs")
	panel.tabs = append(panel.tabs, panelTab{kind: "todo", title: "Tasks", icon: iconCheck, content: spacer(1, 1)})
	panel.choose(len(panel.tabs) - 1)
	check("a seventh")
	for len(panel.tabs) > 1 {
		panel.close(0)
		check(fmt.Sprintf("%d tabs left", len(panel.tabs)))
	}
	if panel.strip.more.Visible() {
		t.Fatal("one tab, and still a list of the others")
	}
}

// The pointer: a click opens a tab, its cross and a middle click close it.
func TestTabClicks(t *testing.T) {
	panel := stripWindow(t, 900, "tool", "terminal", "files")
	view := func(i int) *panelTabFrame { return panel.strip.views[keyOfTab(panel.owner, panel.tabs[i])] }
	at := func(x float32) *fyne.PointEvent { return &fyne.PointEvent{Position: fyne.NewPos(x, 15)} }

	view(1).Tapped(at(view(1).Size().Width - 5)) // no cross there until the pointer is on the tab
	if panel.active != 1 || len(panel.tabs) != 3 {
		t.Fatalf("a click on a tab: %d active of %d", panel.active, len(panel.tabs))
	}
	view(1).Tapped(at(view(1).Size().Width - 5))
	if len(panel.tabs) != 2 || panel.tabs[1].kind != "files" {
		t.Fatalf("the cross of the tab shown left %d tabs", len(panel.tabs))
	}
	view(0).MouseDown(&desktop.MouseEvent{Button: desktop.MouseButtonTertiary})
	if len(panel.tabs) != 1 || panel.tabs[0].kind != "files" {
		t.Fatalf("a middle click left %d tabs", len(panel.tabs))
	}
}

// The wheel and the shortcuts go from tab to tab in the strip's order, round
// its ends; Ctrl+W closes the one shown. Nothing moves in a folded panel.
func TestStepTab(t *testing.T) {
	panel := stripWindow(t, 900, "files", "todo", "terminal") // shown: todo, terminal, files
	press := func(name fyne.KeyName) {
		panel.ui.runShortcut(&desktop.CustomShortcut{KeyName: name, Modifier: fyne.KeyModifierControl})
	}
	for _, want := range []int{1, 2, 0, 1} {
		press(fyne.KeyPageDown)
		if panel.active != want {
			t.Fatalf("Ctrl+PageDown shows %d, want %d", panel.active, want)
		}
	}
	press(fyne.KeyPageUp)
	if panel.active != 0 {
		t.Fatalf("Ctrl+PageUp shows %d", panel.active)
	}
	wheel := func(dy float32) {
		panel.strip.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, dy)})
	}
	wheel(25) // a notch up
	if panel.active != 2 {
		t.Fatalf("the wheel shows %d", panel.active)
	}
	wheel(-4) // a touchpad's small steps add up
	wheel(-4)
	if panel.active != 2 {
		t.Fatal("two small steps already changed the tab")
	}
	wheel(-4)
	if panel.active != 0 {
		t.Fatalf("a touchpad shows %d", panel.active)
	}
	press("W")
	if len(panel.tabs) != 2 || panel.tabs[0].kind != "todo" {
		t.Fatalf("Ctrl+W left %d tabs", len(panel.tabs))
	}
	panel.target, panel.shown = 0, 0
	before := panel.active
	press(fyne.KeyPageDown)
	press("W")
	if panel.active != before || len(panel.tabs) != 2 {
		t.Fatal("the shortcuts changed the tabs of a folded panel")
	}
}

// The list's cross closes a tab and leaves the list open, without the tab:
// the filter does not bring it back. A click elsewhere on a row opens it.
func TestListClosesTabs(t *testing.T) {
	kinds := slices.Repeat([]string{"terminal"}, 14)
	panel := stripWindow(t, 300, kinds...)
	panel.strip.list()
	menu := panel.ui.window.Canvas().Overlays().Top().(*sheet)
	if len(menu.items) != 14 {
		t.Fatalf("the list has %d rows", len(menu.items))
	}
	row := menu.items[3]
	row.Resize(fyne.NewSize(260, 34))
	row.Tapped(&fyne.PointEvent{Position: fyne.NewPos(250, 17)})
	if len(panel.tabs) != 13 || !menu.shown() || slices.Contains(menu.items, row) {
		t.Fatalf("the cross left %d tabs, the list open: %v", len(panel.tabs), menu.shown())
	}
	panel.ui.runShortcut(&desktop.CustomShortcut{KeyName: "W", Modifier: fyne.KeyModifierControl})
	if len(panel.tabs) != 13 {
		t.Fatal("Ctrl+W closed a tab behind the open list")
	}
	field := panel.ui.window.Canvas().Focused().(*keyEntry)
	field.SetText("tab")
	if row.Visible() || len(menu.items) != 13 {
		t.Fatalf("filtered, the closed tab is back: %d rows", len(menu.items))
	}
	field.SetText("number 13")
	if len(menu.items) != 1 {
		t.Fatalf("%d rows match the last tab", len(menu.items))
	}
	menu.items[0].Tapped(&fyne.PointEvent{Position: fyne.NewPos(20, 17)})
	if panel.tabs[panel.active].title != "Tab number 13" {
		t.Fatalf("the list opened %q", panel.tabs[panel.active].title)
	}
}

// The filter's only match closed, the other tabs are still there: so is the
// list.
func TestClosingTheOnlyMatchKeepsTheList(t *testing.T) {
	panel := stripWindow(t, 300, slices.Repeat([]string{"terminal"}, 14)...)
	panel.strip.list()
	menu := panel.ui.window.Canvas().Overlays().Top().(*sheet)
	field := panel.ui.window.Canvas().Focused().(*keyEntry)
	field.SetText("number 13")
	menu.items[0].onBadge()
	if len(panel.tabs) != 13 || !menu.shown() || menu.closing {
		t.Fatalf("%d tabs left, the list open: %v", len(panel.tabs), menu.shown() && !menu.closing)
	}
	field.SetText("")
	if len(menu.items) != 13 {
		t.Fatalf("%d rows without the filter", len(menu.items))
	}
}

// What a tab holds gives the keys back when the tab goes, whichever way: a
// page hidden or closed kept them, and the shortcuts with them.
func TestATabThatGoesReleasesTheKeys(t *testing.T) {
	for name, leave := range map[string]func(*toolPanel){
		"another tab": func(panel *toolPanel) { panel.choose(1) },
		"closed":      func(panel *toolPanel) { panel.close(0) },
		"calls closed": func(panel *toolPanel) {
			panel.tabs[0].kind = "tool"
			panel.closeCalls()
		},
	} {
		for at, where := range []string{"beside", "in what scrolls"} {
			panel := stripWindow(t, 900, "browser", "files")
			entries := []*widget.Entry{widget.NewEntry(), widget.NewEntry()}
			view := &browserView{content: container.NewStack(container.NewVBox(entries[0]), container.NewVScroll(entries[1]))}
			view.ExtendBaseWidget(view)
			panel.tabs[0].content = view
			panel.choose(0)
			panel.ui.window.SetContent(panel.page)
			canvas := panel.ui.window.Canvas()
			canvas.Focus(entries[at])
			if canvas.Focused() != entries[at] {
				t.Fatalf("%s, %s: the page did not get the keys", name, where)
			}
			leave(panel)
			if canvas.Focused() != nil {
				t.Errorf("%s, %s: %T still has the keys", name, where, canvas.Focused())
			}
		}
	}
}

// The tabs' shortcuts do nothing behind the settings or a menu.
func TestTabShortcutsBehindSettings(t *testing.T) {
	panel := stripWindow(t, 900, "files", "terminal", "changes")
	press := func(name fyne.KeyName) {
		panel.ui.runShortcut(&desktop.CustomShortcut{KeyName: name, Modifier: fyne.KeyModifierControl})
	}
	unchanged := func(behind string) {
		t.Helper()
		before := panel.active
		press(fyne.KeyPageDown)
		press("W")
		if panel.active != before || len(panel.tabs) != 3 {
			t.Fatalf("behind %s: tab %d of %d", behind, panel.active, len(panel.tabs))
		}
	}
	prefs := panel.ui.prefs
	panel.ui.prefs = &settingsView{open: true}
	unchanged("the settings")
	panel.ui.prefs = prefs
	panel.strip.list()
	unchanged("a menu")
}

// With no room for a tab beside it, the list's button counts them all and
// stays in the strip.
func TestStripWithRoomForTheButtonOnly(t *testing.T) {
	panel := stripWindow(t, 50, "files", "terminal", "changes")
	strip := panel.strip
	if shown := len(inStrip(t, panel)); !strip.more.Visible() || strip.more.Position().X < 0 || strip.hidden != 3-shown {
		t.Fatalf("%d tabs drawn, %d said hidden, the button at %v", shown, strip.hidden, strip.more.Position())
	}
}

// Closing the tool calls leaves the rest, and the tab shown when it stays.
func TestCloseCalls(t *testing.T) {
	panel := stripWindow(t, 900, "tool", "terminal", "tool", "files", "tool")
	panel.choose(3)
	panel.closeCalls()
	if len(panel.tabs) != 2 || panel.tabs[panel.active].kind != "files" {
		t.Fatalf("%d tabs left, %d shown", len(panel.tabs), panel.active)
	}
}

// A tab names a command by what it does, not by the folder it starts in.
func TestCommandTitle(t *testing.T) {
	for command, want := range map[string]string{
		"cd ~/Documents/app; git status --short": "git status --short",
		`cd "/a b/c" && npm test`:                "npm test",
		"cd /src/app\ngo vet ./...":              "go vet ./...",
		"cd ~/app":                               "cd ~/app",
		"cd a && cd b && make":                   "make",
		"set -e\ncd /src\nmake all\necho done":   "make all …",
		"# Check the build\ngo build ./...":      "go build ./...",
		"FOO=1 BAR='x y' go test ./...":          "go test ./...",
		"export A=1; timeout 60 sudo ls":         "ls",
		"X=$(date) echo hi":                      "X=$(date) echo hi",
		"timeout 5":                              "timeout 5",
		"cdrecord x; ls":                         "cdrecord x; ls",
		"environment --list":                     "environment --list",
		"  ls   -l  ":                            "ls -l",
		"":                                       "",
	} {
		if got := commandTitle(command); got != want {
			t.Errorf("%q is named %q, want %q", command, got, want)
		}
	}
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
