//go:build !wasm && !test_web_driver

package glfw

import (
	"math"
	"time"

	"fyne.io/fyne/v2"
)

// touchpadPixels is what a browser moves for a whole notch, of which a
// touchpad gives parts.
const touchpadPixels = float32(100)

// fineScrollAt is when a scroll by a part of a notch was last reported.
var fineScrollAt time.Time

// wheelNotches is how far a mouse wheel turned for the scroll being
// reported, zero for a touchpad. Windows reports both the same way, but a
// wheel by whole notches and a touchpad by small parts of one: a whole
// notch among them is the touchpad's too.
func wheelNotches(xoff, yoff float64) fyne.Delta {
	now := time.Now()
	if xoff != math.Trunc(xoff) || yoff != math.Trunc(yoff) {
		fineScrollAt = now
	}
	if now.Sub(fineScrollAt) < 300*time.Millisecond {
		return fyne.Delta{}
	}
	return fyne.NewDelta(float32(xoff), float32(yoff))
}
