//go:build !wayland && !wasm && !test_web_driver && (linux || freebsd || openbsd || netbsd)

package glfw

import (
	"github.com/go-gl/glfw/v3.3/glfw"

	"fyne.io/fyne/v2"
)

// touchpadPixels is zero: X11 gives GLFW a touchpad in whole steps too.
const touchpadPixels = float32(0)

// wheelNotches is how far a mouse wheel turned for the scroll being
// reported, zero for a touchpad. X11 gives GLFW every scroll as presses of
// the wheel's buttons, one per notch.
func wheelNotches(xoff, yoff float64) fyne.Delta {
	if glfw.X11ScrollIsTouchpad() {
		return fyne.Delta{}
	}
	return fyne.NewDelta(float32(xoff), float32(yoff))
}
