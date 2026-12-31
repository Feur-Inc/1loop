// SPDX-License-Identifier: MPL-2.0

//go:build !windows && !darwin && !js

package platform

import (
	"os"
	"path/filepath"
	"strings"
)

// systemDownloads reads the desktop's user-dirs.dirs, as xdg-user-dir does,
// which not every system has. The Flatpak's own configuration folder may
// hold none: the host's is read too.
func systemDownloads(home string) string {
	const name = "XDG_DOWNLOAD_DIR"
	for _, config := range []string{os.Getenv("HOST_XDG_CONFIG_HOME"), os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")} {
		if !filepath.IsAbs(config) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(config, "user-dirs.dirs"))
		if err != nil {
			continue
		}
		if dir := xdgUserDir(string(data), name, home); dir != "" {
			return dir
		}
	}
	if dir := os.Getenv(name); filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return ""
}

// xdgUserDir is a folder of a user-dirs.dirs file, whose lines are
// NAME="$HOME/folder" or NAME="/folder", shell-escaped; "" without it.
func xdgUserDir(file, name, home string) string {
	dir := ""
	for _, line := range strings.Split(file, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != name {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
			continue
		}
		value = value[1 : len(value)-1]
		rest, inHome := strings.CutPrefix(value, "$HOME")
		if inHome && rest != "" && rest[0] != '/' || !inHome && !strings.HasPrefix(value, "/") {
			continue
		}
		var path strings.Builder
		for i := 0; i < len(rest); i++ {
			if rest[i] == '\\' && i+1 < len(rest) {
				i++
			}
			path.WriteByte(rest[i])
		}
		if dir = filepath.Clean(path.String()); inHome {
			dir = filepath.Join(home, path.String())
		}
	}
	return dir // the last one counts, as in a shell
}
