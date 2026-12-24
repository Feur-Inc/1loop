//go:build wayland && (linux || freebsd || openbsd || netbsd)

package glfw

import (
	"github.com/go-gl/glfw/v3.3/glfw"

	"fyne.io/fyne/v2"
)

// touchpadPixels is what a browser moves for a unit of GLFW's, 10 px of the
// fingers: Firefox's 4 px for each (apz.gtk.pangesture).
const touchpadPixels = float32(40)

// wheelNotches is how far a mouse wheel turned for the scroll being
// reported, zero for a touchpad: the compositor says which it is.
func wheelNotches(_, _ float64) fyne.Delta {
	x, y, ok := glfw.GetWaylandScrollNotches()
	if !ok {
		return fyne.Delta{}
	}
	return fyne.NewDelta(float32(x), float32(y))
}
