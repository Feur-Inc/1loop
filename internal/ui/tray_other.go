// SPDX-License-Identifier: MPL-2.0

//go:build !linux

package ui

// trayAvailable: non-Linux targets do not depend on a D-Bus session bus.
func trayAvailable() bool { return true }

// trayHostPresent: Windows' notification area is always there.
func trayHostPresent() bool { return true }
