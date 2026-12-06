// SPDX-License-Identifier: MPL-2.0

//go:build !windows && !js

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// OpenExternal opens a URL or file with the desktop's default handler.
func OpenExternal(target string) error {
	tool := "xdg-open"
	if runtime.GOOS == "darwin" {
		tool = "open"
	}
	return exec.Command(tool, target).Start()
}

// RevealPath opens the file manager on path (selecting the file on macOS, or
// opening its containing folder on Linux).
func RevealPath(path string) error {
	clean := filepath.Clean(path)
	if runtime.GOOS == "darwin" {
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			return exec.Command("open", clean).Start()
		}
		return exec.Command("open", "-R", clean).Start()
	}
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		return OpenExternal(clean)
	}
	return OpenExternal(filepath.Dir(clean))
}
