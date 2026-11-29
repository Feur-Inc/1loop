// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image"
	"testing"

	"fyne.io/fyne/v2/test"
)

// Both wordmarks have "oop" at the same pixels, inside brandOop: the band
// is drawn once, still, while the rest turns at a switch.
func TestBrandLogosShareOop(t *testing.T) {
	oneloop, loopy := logoArt("1loop-logo.png"), logoArt("loopy-logo.png")
	if oneloop == nil || loopy == nil {
		t.Fatal("a logo's artwork does not decode")
	}
	alpha := func(img image.Image, x, y int) uint32 {
		_, _, _, a := img.At(x, y).RGBA()
		return a >> 8
	}
	for x := brandOop[0]; x < brandOop[1]; x++ {
		for y := 0; y < oneloop.Bounds().Dy(); y += 2 {
			if a, b := alpha(oneloop, x, y), alpha(loopy, x, y); a > b+8 || b > a+8 {
				t.Fatalf("at (%d, %d) 1loop's alpha is %d, Loopy's %d: the band is not shared", x, y, a, b)
			}
		}
	}
}

// The mark fades the logos, never "oop", and the space menu shows both
// spaces' icons as pictures (not tinted line icons).
func TestBrandMarkKeepsOopStill(t *testing.T) {
	test.NewTempApp(t)
	mark := newBrandMark(true)
	for _, step := range []float32{0, 0.3, 0.5, 0.8, 1} {
		mark.set(step)
		if mark.oop.Translucency != 0 {
			t.Fatalf("at %v of the switch \"oop\" is %v translucent", step, mark.oop.Translucency)
		}
	}
	mark.set(0.5)
	if mark.loopy.Translucency != 0.5 || mark.oneloop.Translucency != 0.5 {
		t.Fatalf("half way: Loopy's %v, 1loop's %v", mark.loopy.Translucency, mark.oneloop.Translucency)
	}
	for _, loopy := range []bool{false, true} {
		icon := spaceIcon(loopy)
		if icon == blankIcon || tinted(icon, colText) != icon {
			t.Fatalf("the space icon (Loopy %v) is missing or tinted", loopy)
		}
	}
}
