// SPDX-License-Identifier: MPL-2.0

//go:build darwin || js

package platform

// systemDownloads: on macOS the folder is always ~/Downloads, which the
// Finder only shows under a translated name. A browser has none to give.
func systemDownloads(string) string { return "" }
