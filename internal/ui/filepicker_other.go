// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package ui

// Elsewhere the dialogs are the portal's, zenity's, kdialog's or
// AppleScript's (filepicker.go).
func windowsPick(string, pickRequest) ([]string, error) { return nil, errNoNativePicker }
