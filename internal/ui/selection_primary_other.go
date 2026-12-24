// SPDX-License-Identifier: MPL-2.0

//go:build !linux || !cgo

package ui

import "fyne.io/fyne/v2"

// setPrimarySelection does nothing: only X11 and Wayland have a primary
// selection (selection_primary_x11.go, selection_primary_wayland.go).
func setPrimarySelection(fyne.Window, string) {}

// ownsClipboardText is only known to GLFW's X11 build
// (selection_primary_x11.go). Without cgo there is no window to have copied
// from: the clipboard is always asked.
func ownsClipboardText() bool { return false }
