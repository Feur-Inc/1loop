// SPDX-License-Identifier: MPL-2.0

// Package testhome gives a package's tests user folders of their own.
package testhome

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Run points the user folders (XDG on Linux, APPDATA on Windows) at a new
// temporary folder, runs the tests, then removes it. Tests then never read
// or write the settings, credentials or lent browser of whoever runs them:
// a test that drew the GitHub connector read the real one and called GitHub
// with it. HOME stays: the sandbox's tests check that it cannot be written,
// which the temporary folder can. Windows has no sandbox, and its home,
// USERPROFILE, is the temporary folder too.
func Run(m *testing.M) int {
	home, err := os.MkdirTemp("", "1loop-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testhome:", err)
		return 1
	}
	defer os.RemoveAll(home)
	for name, sub := range map[string]string{
		"XDG_CONFIG_HOME": ".config", "XDG_CACHE_HOME": ".cache",
		"XDG_DATA_HOME": ".local/share", "XDG_STATE_HOME": ".local/state",
		"APPDATA": "AppData/Roaming", "LOCALAPPDATA": "AppData/Local",
	} {
		path := filepath.Join(home, sub)
		if err := os.MkdirAll(path, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "testhome:", err)
			return 1
		}
		os.Setenv(name, path)
	}
	if runtime.GOOS == "windows" {
		os.Setenv("USERPROFILE", home)
	}
	return m.Run()
}
