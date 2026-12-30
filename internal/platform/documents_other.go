// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DocumentsDir is the user's Documents folder. A Linux desktop names it in
// the user's language and writes where it is in user-dirs.dirs. "" when
// there is no home folder.
func DocumentsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if runtime.GOOS != "darwin" {
		config, _ := os.UserConfigDir()
		for _, dir := range []string{config, filepath.Join(home, ".config")} { // a Flatpak has a config folder of its own
			if data, err := os.ReadFile(filepath.Join(dir, "user-dirs.dirs")); err == nil {
				if dir := userDir(string(data), "XDG_DOCUMENTS_DIR", home); dir != "" {
					return dir
				}
			}
		}
	}
	return filepath.Join(home, "Documents")
}

// userDir reads a folder of user-dirs.dirs: XDG_X_DIR="$HOME/yyy", or an
// absolute path.
func userDir(text, name, home string) string {
	for _, line := range strings.Split(text, "\n") {
		value, found := strings.CutPrefix(strings.TrimSpace(line), name+"=")
		if !found {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if rest, found := strings.CutPrefix(value, "$HOME"); found && (rest == "" || rest[0] == '/') {
			return filepath.Join(home, rest)
		}
		if filepath.IsAbs(value) {
			return filepath.Clean(value)
		}
	}
	return ""
}
