//go:build darwin || wasm || test_web_driver

package glfw

import "fyne.io/fyne/v2"

// wheelNotches is zero where a wheel and a touchpad cannot be told apart.
func wheelNotches(_, _ float64) fyne.Delta { return fyne.Delta{} }
