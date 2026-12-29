// SPDX-License-Identifier: MPL-2.0

package update

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// volume is the Docker image's folder for updates, in its data volume
// (ONELOOP_UPDATE_DIR), "" elsewhere: a container cannot change its image, so
// Install puts the new server there, and the image's own starts it.
func volume() string { return os.Getenv("ONELOOP_UPDATE_DIR") }

const (
	volumeName     = "1loop-server-" // then the version
	volumeManifest = ".json"         // after a server's name: the signed manifest it came with
)

// Installed is the newest server in volume, "" when none is newer than this
// one: a newer image takes over again. The commands of the chats can write in
// volume, so only a server its release's signature vouches for is started.
func Installed() string { return installed(publicKey) }

func installed(keyPEM string) (newest string) {
	if volume() == "" || inVolume() {
		return ""
	}
	version := Version
	files, _ := filepath.Glob(filepath.Join(volume(), volumeName+"*"))
	for _, file := range files {
		if found := strings.TrimPrefix(filepath.Base(file), volumeName); Newer(found, version) && released(file, found, keyPEM) {
			newest, version = file, found
		}
	}
	return newest
}

// inVolume says whether this server was itself started from volume: it then
// goes on, whatever version it says it is, rather than start itself forever.
func inVolume() bool {
	exe, err := running()
	if err != nil {
		return false
	}
	own, err := os.Stat(filepath.Dir(exe))
	if err != nil {
		return false
	}
	dir, err := os.Stat(volume())
	return err == nil && os.SameFile(own, dir)
}

// released says whether file is the server of version, as signed.
func released(file, version, keyPEM string) bool {
	data, err := os.ReadFile(file + volumeManifest)
	if err != nil {
		return false
	}
	manifest, err := Verify(data, keyPEM)
	expected, ok := manifest.Files[Platform("server")]
	if err != nil || !ok || manifest.Version != version {
		return false
	}
	server, err := os.Open(file)
	if err != nil {
		return false
	}
	defer server.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, server)
	return err == nil && size == expected.Size && hex.EncodeToString(hasher.Sum(nil)) == strings.ToLower(expected.SHA256)
}
