// SPDX-License-Identifier: MPL-2.0

package update

import (
	"os"
	"path/filepath"
	"strings"
)

// volume is the Docker image's folder for updates, in its data volume
// (ONELOOP_UPDATE_DIR), "" elsewhere: a container cannot change its image, so
// Install puts the new server there, and the image's own starts it.
func volume() string { return os.Getenv("ONELOOP_UPDATE_DIR") }

const volumeName = "1loop-server-" // then the version

// Installed is the newest server in volume, "" when none is newer than this
// one: a newer image takes over again.
func Installed() (newest string) {
	if volume() == "" {
		return ""
	}
	version := Version
	files, _ := filepath.Glob(filepath.Join(volume(), volumeName+"*"))
	for _, file := range files {
		if found := strings.TrimPrefix(filepath.Base(file), volumeName); Newer(found, version) {
			newest, version = file, found
		}
	}
	return newest
}
