// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package platform

import "testing"

func TestUserDir(t *testing.T) {
	for text, want := range map[string]string{
		"# comment\nXDG_DOCUMENTS_DIR=\"$HOME/Dokumente\"\n": "/home/u/Dokumente",
		"XDG_DOCUMENTS_DIR=\"/data/docs\"":                   "/data/docs",
		"XDG_DOCUMENTS_DIR=\"$HOME/\"":                       "/home/u",
		"XDG_MUSIC_DIR=\"$HOME/Music\"":                      "",
		"XDG_DOCUMENTS_DIR=\"relative\"":                     "",
		"XDG_DOCUMENTS_DIR=\"$HOME_OTHER/docs\"":             "",
	} {
		if got := userDir(text, "XDG_DOCUMENTS_DIR", "/home/u"); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
