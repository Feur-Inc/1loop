// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// A code block 400 wide in a 300-wide column, with its bar above the text.
func codeBarFixture(t *testing.T) (*codeBar, *sideScroll) {
	test.NewTempApp(t)
	code := canvas.NewRectangle(nil)
	code.SetMinSize(fyne.NewSize(400, 60))
	side := newSideScroll(code)
	bar := newCodeBar(side, false)
	hidden := container.NewThemeOverride(side, chatScrollTheme{flatScrollTheme{loopTheme{theme.DefaultTheme()}}})
	window := test.NewTempWindow(t, container.NewBorder(bar, nil, nil, nil, hidden))
	window.Resize(fyne.NewSize(300, 300))
	return bar, side
}

func TestCodeBarIsThereOnlyWhenTheCodeIsWide(t *testing.T) {
	bar, side := codeBarFixture(t)
	if bar.MinSize().Height != codeBarThickness {
		t.Fatalf("a wide block has no bar strip: height %v", bar.MinSize().Height)
	}
	side.Content.(*canvas.Rectangle).SetMinSize(fyne.NewSize(200, 60))
	if bar.MinSize().Height != 0 {
		t.Fatalf("a block that fits still reserves a strip: height %v", bar.MinSize().Height)
	}
}

// A press past the thumb pages right, and then left to the start.
func TestCodeBarTapPagesToTheEnd(t *testing.T) {
	bar, side := codeBarFixture(t)
	bar.Tapped(&fyne.PointEvent{Position: fyne.NewPos(290, 4)})
	if end := side.Content.MinSize().Width - side.Size().Width; side.Offset.X != end {
		t.Fatalf("the code is at %v after a page right, want its end at %v", side.Offset.X, end)
	}
	bar.Tapped(&fyne.PointEvent{Position: fyne.NewPos(0, 4)})
	if side.Offset.X != 0 {
		t.Fatalf("the code is at %v after a page left, want 0", side.Offset.X)
	}
}

func TestCodeBarDragMovesTheCode(t *testing.T) {
	bar, side := codeBarFixture(t)
	// The thumb is 225 long at the start; dragging it to the end of the
	// track reaches the code's end.
	bar.Dragged(&fyne.DragEvent{PointEvent: fyne.PointEvent{Position: fyne.NewPos(100, 4)}, Dragged: fyne.NewDelta(0, 0)})
	bar.Dragged(&fyne.DragEvent{PointEvent: fyne.PointEvent{Position: fyne.NewPos(300, 4)}, Dragged: fyne.NewDelta(200, 0)})
	bar.DragEnd()
	if end := side.Content.MinSize().Width - side.Size().Width; side.Offset.X != end {
		t.Fatalf("the code is at %v after dragging the thumb to the end, want %v", side.Offset.X, end)
	}
}

// A block taller than codeMaxHeight takes that height, and the wheel scrolls
// it from inside until it reaches its end.
func TestCodeBlockScrollsInsideItselfWhenTall(t *testing.T) {
	test.NewTempApp(t)
	code := canvas.NewRectangle(nil)
	code.SetMinSize(fyne.NewSize(200, 1000))
	side := newSideScroll(code)
	frame := container.New(&codeFrame{scroll: side}, side)
	window := test.NewTempWindow(t, container.NewVBox(frame))
	window.Resize(fyne.NewSize(300, 500))
	if h := frame.MinSize().Height; h != codeMaxHeight {
		t.Fatalf("a tall block is %v high, want the cap %v", h, codeMaxHeight)
	}
	side.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.Delta{DY: -50}})
	if side.Offset.Y <= 0 {
		t.Fatal("the wheel did not scroll the block's own text")
	}
	side.ScrollToOffset(fyne.NewPos(0, 1000))
	side.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.Delta{DY: -50}})
	if side.Offset.Y != 1000-side.Size().Height {
		t.Fatalf("the block moved past its end: offset %v", side.Offset.Y)
	}
}

// A block taller than its cap gets an upright bar at its right, which pages
// the block's text down.
func TestCodeBlockHasAnUprightBarWhenTall(t *testing.T) {
	test.NewTempApp(t)
	code := canvas.NewRectangle(nil)
	code.SetMinSize(fyne.NewSize(200, 1000))
	side := newSideScroll(code)
	upright := newCodeBar(side, true)
	frame := container.New(&codeFrame{scroll: side}, side)
	window := test.NewTempWindow(t, container.NewVBox(container.NewBorder(nil, nil, nil, upright, frame)))
	window.Resize(fyne.NewSize(300, 500))
	if upright.MinSize().Width != codeBarThickness {
		t.Fatalf("a tall block has no upright bar: width %v", upright.MinSize().Width)
	}
	upright.Tapped(&fyne.PointEvent{Position: fyne.NewPos(4, upright.Size().Height-2)})
	if side.Offset.Y <= 0 {
		t.Fatal("a tap below the thumb did not page the block down")
	}
}

// A block that fits has no upright bar.
func TestCodeBlockUprightBarIsAbsentWhenShort(t *testing.T) {
	test.NewTempApp(t)
	code := canvas.NewRectangle(nil)
	code.SetMinSize(fyne.NewSize(200, 40))
	side := newSideScroll(code)
	upright := newCodeBar(side, true)
	frame := container.New(&codeFrame{scroll: side}, side)
	window := test.NewTempWindow(t, container.NewVBox(container.NewBorder(nil, nil, nil, upright, frame)))
	window.Resize(fyne.NewSize(300, 500))
	if upright.MinSize().Width != 0 {
		t.Fatalf("a short block reserves room for an upright bar: width %v", upright.MinSize().Width)
	}
}

// Measured once out of sight, as when a chat is opened, a block has the
// height it has on screen: also when its text fits only without its bars.
func TestCodeBlockMeasuredOnceHasItsHeight(t *testing.T) {
	test.NewTempApp(t)
	for _, lines := range []int{1, 3, 40} {
		for columns := 20; columns < 50; columns++ {
			text := "```\n" + strings.Repeat(strings.Repeat("a", columns)+"\n", lines) + "```"
			box := newMarkdownView(text).box
			box.Hide()
			once := measureRow(box, 312).Height
			box.Show()
			for range 4 {
				measureRow(box, 312)
			}
			if shown := measureRow(box, 312).Height; once != shown {
				t.Errorf("%d lines of %d columns: %v high out of sight, %v on screen", lines, columns, once, shown)
			}
		}
	}
}
