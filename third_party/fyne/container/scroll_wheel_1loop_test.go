package container_test

import (
	"image/color"
	"runtime"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

func wheelScroll(t *testing.T, view, content float32) *container.Scroll {
	test.NewTempApp(t)
	tall := canvas.NewRectangle(color.Black)
	tall.SetMinSize(fyne.NewSize(100, content))
	scroll := container.NewVScroll(tall)
	window := test.NewTempWindow(t, scroll)
	window.SetPadded(false)
	window.Resize(fyne.NewSize(200, view))
	return scroll
}

// A notch of a wheel goes as far as in a browser, whatever distance the
// event gives, and a touchpad's event by its own distance.
func TestScrollWheelNotch(t *testing.T) {
	step := float32(120)
	if runtime.GOOS == "windows" {
		step = 100
	}
	scroll := wheelScroll(t, 500, 5000)
	scroll.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -25), Notches: fyne.NewDelta(0, -1)})
	if scroll.Offset.Y != step {
		t.Errorf("a notch moved to %v, want %v", scroll.Offset.Y, step)
	}
	scroll.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -7)})
	if scroll.Offset.Y != step+7 {
		t.Errorf("a touchpad step moved to %v, want %v", scroll.Offset.Y, step+7)
	}
	scroll.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -7), Pixels: fyne.NewDelta(0, -11)})
	if scroll.Offset.Y != step+18 {
		t.Errorf("a touchpad step of 11 px moved to %v, want %v", scroll.Offset.Y, step+18)
	}
	scroll.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, 250), Notches: fyne.NewDelta(0, 10)})
	if scroll.Offset.Y != 0 {
		t.Errorf("past the top: at %v", scroll.Offset.Y)
	}
}

// In a view shorter than a notch nothing is skipped.
func TestScrollWheelNotchInASmallView(t *testing.T) {
	scroll := wheelScroll(t, 60, 5000)
	scroll.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -25), Notches: fyne.NewDelta(0, -1)})
	if scroll.Offset.Y != 48 {
		t.Errorf("a notch moved a 60 px view by %v, want 48", scroll.Offset.Y)
	}
}
