// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

// A row's text is one line: a break in it is a space, not an unknown glyph.
func TestFitTextHasNoLineBreak(t *testing.T) {
	if got := fitText("one\r\ntwo\tthree\n", 14, fyne.TextStyle{}, 1000); got != "one two three " {
		t.Fatalf("got %q", got)
	}
}

// The find bar stays inside a narrow chat, its field giving up its width.
func TestFindBarFitsTheChat(t *testing.T) {
	test.NewApp()
	bar := container.New(findFieldLayout{}, canvas.NewRectangle(colText))
	view := container.New(findBarLayout{&desktopUI{}}, bar)
	for _, width := range []float32{1000, 400, 200, 100} {
		view.Resize(fyne.NewSize(width, 400))
		if left, right := bar.Position().X, bar.Position().X+bar.Size().Width; left < findBarEdge-0.5 || right > width-findBarEdge+0.5 {
			t.Errorf("at %v, the bar is at %v-%v", width, left, right)
		}
	}
}

// A hint never covers the title bar, where the window's buttons are.
func TestTipStaysUnderTheTitleBar(t *testing.T) {
	test.NewApp()
	tips := newTipLayer()
	window := test.NewWindow(tips.layer)
	defer window.Close()
	window.Resize(fyne.NewSize(600, 400))
	for _, y := range []float32{4, 56, 300} {
		tips.placeAt(fyne.NewPos(500, y), fyne.NewSize(30, 30), tipLines("Toggle side panel"))
		top := tips.bg.Position().Y
		if top < tipTop && y > 40 {
			t.Errorf("under a control at %v, the hint is at %v", y, top)
		}
		if y == 300 && top > y {
			t.Errorf("with room above, the hint is at %v, under its control at %v", top, y)
		}
	}
}
