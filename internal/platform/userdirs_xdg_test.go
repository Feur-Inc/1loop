// SPDX-License-Identifier: MPL-2.0

//go:build !windows && !darwin && !js

package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestXDGUserDir(t *testing.T) {
	for file, want := range map[string]string{
		"# comment\nXDG_DESKTOP_DIR=\"$HOME/Bureau\"\nXDG_DOWNLOAD_DIR=\"$HOME/Téléchargements\"\n": "/home/me/Téléchargements",
		`XDG_DOWNLOAD_DIR="/mnt/big disk/dl"`:                            "/mnt/big disk/dl",
		`XDG_DOWNLOAD_DIR="$HOME/a \"b\" \$c"`:                           `/home/me/a "b" $c`,
		`XDG_DOWNLOAD_DIR="$HOME/"`:                                      "/home/me", // turned off
		"XDG_DOWNLOAD_DIR=\"$HOME/one\"\nXDG_DOWNLOAD_DIR=\"$HOME/two\"": "/home/me/two",
		`XDG_DOWNLOAD_DIR="relative"`:                                    "",
		`XDG_DOWNLOAD_DIR="$HOMER/x"`:                                    "",
		`#XDG_DOWNLOAD_DIR="$HOME/x"`:                                    "",
		`XDG_DESKTOP_DIR="$HOME/Bureau"`:                                 "",
		"":                                                               "",
	} {
		if got := xdgUserDir(file, "XDG_DOWNLOAD_DIR", "/home/me"); got != want {
			t.Errorf("%q: got %q, want %q", file, got, want)
		}
	}
}

// The folder comes from the desktop's settings, and none is ever made.
func TestDownloadsDir(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".config")
	t.Setenv("HOME", home)
	t.Setenv("HOST_XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "sandbox")) // the Flatpak's: no user-dirs.dirs
	t.Setenv("XDG_DOWNLOAD_DIR", "")
	is := func(want string) {
		t.Helper()
		if got := DownloadsDir(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	is(home)
	english, french := filepath.Join(home, "Downloads"), filepath.Join(home, "Téléchargements")
	if _, err := os.Stat(english); err == nil {
		t.Error("made a Downloads folder")
	}
	os.Mkdir(english, 0o755)
	is(english)
	os.Mkdir(config, 0o755)
	os.WriteFile(filepath.Join(config, "user-dirs.dirs"), []byte("XDG_DOWNLOAD_DIR=\"$HOME/Téléchargements\"\n"), 0o644)
	is(home) // named, but not there
	os.Mkdir(french, 0o755)
	is(french)
}
