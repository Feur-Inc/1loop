//go:build wayland && (linux || freebsd || openbsd || netbsd)

package glfw

import (
	"github.com/go-gl/glfw/v3.3/glfw"

	"fyne.io/fyne/v2"
)

// wheelNotches is how far a mouse wheel turned for the scroll being
// reported, zero for a touchpad: the compositor says which it is.
func wheelNotches(_, _ float64) fyne.Delta {
	x, y, ok := glfw.GetWaylandScrollNotches()
	if !ok {
		return fyne.Delta{}
	}
	return fyne.NewDelta(float32(x), float32(y))
}
