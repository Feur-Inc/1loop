// SPDX-License-Identifier: MPL-2.0

package platform

import (
	"os"
	"path/filepath"
)

// DownloadsDir is the user's downloads folder as their system names and
// places it: ~/Téléchargements on a French Linux desktop, the drive it was
// moved to on Windows. It is asked for each time, as the user can change it,
// and never made: without one, it is the home folder ("" in a browser).
func DownloadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := systemDownloads(home)
	if dir == "" { // the system names none
		dir = filepath.Join(home, "Downloads")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return home
	}
	return dir
}
