// SPDX-License-Identifier: MPL-2.0

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// state.json and its pictures, where earlier versions kept 1loop's data, are
// put aside once the database has it, and deleted a month later.
const (
	aside     = ".before-database"
	asideTime = 30 * 24 * time.Hour
)

// setAside renames a file, or a folder, that the database now holds.
func setAside(path string) error {
	kept := path + aside
	for n := 2; ; n++ {
		if _, err := os.Lstat(kept); err != nil {
			break
		}
		kept = fmt.Sprintf("%s.%d%s", path, n, aside)
	}
	err := os.Rename(path, kept)
	if err == nil {
		now := time.Now()
		os.Chtimes(kept, now, now) // the month starts now
	}
	return err
}

// movedNote stands where state.json was, for an earlier 1loop: it shows the
// sentence as what it could not read, rather than start as if new.
const movedNote = "These chats are now in 1loop.db. Update 1loop to open them."

// Moved says whether the state file at path is only the note RetireState
// leaves.
func Moved(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() > 4096 {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(data), movedNote)
}

// RetireState puts state.json, when there is one, and its pictures (blobs)
// aside once its chats are in the database, and leaves the note in its place.
func RetireState(path string) error {
	if Moved(path) {
		return nil
	}
	if err := setAside(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if blobs := filepath.Join(filepath.Dir(path), "blobs"); isFolder(blobs) {
		if err := setAside(blobs); err != nil {
			return err
		}
	}
	os.Remove(path + ".bak") // the save before that one, which an earlier 1loop would start from
	note, err := json.Marshal(map[string]any{"devices": []any{map[string]string{"added": movedNote}}})
	if err != nil {
		return err
	}
	return os.WriteFile(path, note, 0600)
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// SetBrokenAside renames a database that cannot be read, with its journal,
// and returns its new name.
func SetBrokenAside(path string) (string, error) {
	broken := path + ".unreadable-" + time.Now().Format("20060102-150405")
	if err := os.Rename(path, broken); err != nil {
		return "", err
	}
	for _, end := range []string{"-wal", "-shm"} {
		os.Rename(path+end, broken+end)
	}
	return broken, nil
}

// halfWritten are the names of the temporary files a save of state.json
// left when it was killed (core.WriteFileStreamed).
var halfWritten = regexp.MustCompile(`^\.state\.json-[0-9]+$`)

// Clean deletes from 1loop's folder the state files a killed save left half
// written, and what was put aside more than a month ago.
func Clean(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		name, path := entry.Name(), filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		age := time.Since(info.ModTime())
		switch {
		case !entry.IsDir() && halfWritten.MatchString(name) && age > time.Hour:
			os.Remove(path)
		case strings.HasSuffix(name, aside) && age > asideTime:
			os.RemoveAll(path)
		}
	}
}
