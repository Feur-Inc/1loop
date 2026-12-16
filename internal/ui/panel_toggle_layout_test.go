// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
)

func TestPanelToggleOpaqueSurfaceWhenFolded(t *testing.T) {
	row := newRow("", iconPanel, styleWindow, nil)
	row.surface = true
	r := row.CreateRenderer().(*tapRowRenderer)

	fill, stroke, _ := r.colorsAt(0)
	if fill.A != 0xff {
		t.Fatalf("folded panel toggle fill alpha = %d, want 255 (opaque)", fill.A)
	}
	if stroke.A == 0 {
		t.Fatalf("folded panel toggle stroke alpha = 0, want visible border")
	}

	// Open panel: button sits inside the panel header, so its idle fill is transparent.
	row.SetSelected(true)
	fillOpen, strokeOpen, _ := r.colorsAt(0)
	if fillOpen.A != 0 {
		t.Fatalf("open panel toggle fill alpha = %d, want 0", fillOpen.A)
	}
	if strokeOpen.A != 0 {
		t.Fatalf("open panel toggle stroke alpha = %d, want 0", strokeOpen.A)
	}
}

func TestColumnLayoutReservesRightClearanceForPanelToggle(t *testing.T) {
	toggleWidth := newRow("", iconPanel, styleWindow, nil).MinSize().Width
	clearance := float32(12) + toggleWidth + 8

	folded := true
	lay := columnLayout{
		width: 760,
		inset: 24,
		endInset: func() float32 {
			if folded {
				return clearance
			}
			return 0
		},
	}

	child := canvas.NewRectangle(colSurface)
	box := container.New(lay, child)

	// Narrow and medium chat widths: column right edge must stay left of the folded toggle.
	for _, chatW := range []float32{500, 520, 620, 744, 760, 840} {
		box.Resize(fyne.NewSize(chatW, 600))
		toggleLeft := chatW - 12 - toggleWidth
		colRight := child.Position().X + child.Size().Width
		if colRight > toggleLeft-4 {
			t.Errorf("width %.0f: colRight=%.1f overlaps toggleLeft=%.1f", chatW, colRight, toggleLeft)
		}
		if child.Position().X < 24 {
			t.Errorf("width %.0f: colLeft=%.1f < 24", chatW, child.Position().X)
		}
	}

	// Wide screen: column stays centered at full 760 width.
	box.Resize(fyne.NewSize(1320, 900))
	if child.Size().Width != 760 {
		t.Fatalf("wide width = %.1f, want 760", child.Size().Width)
	}
	if wantX := float32((1320 - 760) / 2); child.Position().X != wantX {
		t.Fatalf("wide X = %.1f, want %.1f (centered)", child.Position().X, wantX)
	}

	// Panel open: right inset reverts to symmetric 24px.
	folded = false
	box.Resize(fyne.NewSize(760, 600))
	if child.Position().X != 24 || child.Size().Width != 760-48 {
		t.Fatalf("open panel: pos=%v size=%v, want x=24 w=712", child.Position(), child.Size())
	}
}
