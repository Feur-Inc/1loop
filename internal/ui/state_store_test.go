// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/store"
)

// startIn is 1loop started on the folder dir: it reads what is saved there.
func startIn(t *testing.T, dir string) *desktopUI {
	t.Helper()
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.statePath = filepath.Join(dir, "state.json")
	ui.chats, ui.projects = nil, nil
	ui.load()
	if ui.saveTimer != nil {
		ui.saveTimer.Stop()
	}
	t.Cleanup(func() { ui.db.Close() })
	return ui
}

func titles(ui *desktopUI) string {
	var out []string
	for _, chat := range ui.chats {
		out = append(out, chat.Title)
	}
	return strings.Join(out, ",")
}

func writeOldState(t *testing.T, path string, chats ...*conversation) {
	t.Helper()
	data, err := json.Marshal(savedState{Chats: chats, Projects: []string{"/a"}, UserInstructions: "Be brief."})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// An earlier version's state.json, its pictures and its half-written files
// move into the database at the first start, once; what an earlier 1loop
// started again adds joins them (#648).
func TestStateMovesToTheDatabase(t *testing.T) {
	dir := t.TempDir()
	path, picture := filepath.Join(dir, "state.json"), strings.Repeat("QUJD", 500)
	hash := strings.Repeat("ab", 32)
	os.Mkdir(filepath.Join(dir, "blobs"), 0o700)
	os.WriteFile(filepath.Join(dir, "blobs", hash), []byte(picture), 0o600)
	writeOldState(t, path,
		&conversation{ID: "a", Title: "First", History: []agent.Message{{Role: "user", Content: "hello"}}, Items: []agent.ChatItem{{ID: "i", Kind: "user", Text: "hello", Images: []core.ImagePart{{Mime: "image/png", Blob: hash}}}}},
		&conversation{ID: "b", Title: "Second"})
	os.WriteFile(path+".bak", []byte(`{}`), 0o600)
	halfWritten, recent := filepath.Join(dir, ".state.json-123"), filepath.Join(dir, ".state.json-456")
	os.WriteFile(halfWritten, []byte("{"), 0o600)
	os.WriteFile(recent, []byte("{"), 0o600)
	os.Chtimes(halfWritten, time.Now(), time.Now().Add(-2*time.Hour))

	ui := startIn(t, dir)
	if titles(ui) != "First,Second" || ui.chats[0].Items[0].Images[0].Base64() != picture || ui.stateProblem != "" {
		t.Fatalf("read from state.json: %s, %q", titles(ui), ui.stateProblem)
	}
	if exists(halfWritten) || !exists(recent) {
		t.Error("the half-written files: only the old one goes")
	}
	ui.persist(true)
	if !store.Moved(path) || exists(path+".bak") || exists(filepath.Join(dir, "blobs")) || !exists(path+".before-database") || !exists(filepath.Join(dir, "blobs.before-database")) {
		t.Fatal("state.json is not put aside")
	}
	if _, err := readSavedState(path); err == nil || !strings.Contains(err.Error(), "Update 1loop") {
		t.Errorf("an earlier 1loop says: %v", err)
	}
	ui.db.Close()

	ui = startIn(t, dir)
	if titles(ui) != "First,Second" || ui.chats[0].Items[0].Images[0].Base64() != picture || ui.userInstructions != "Be brief." || ui.projects[0] != "/a" {
		t.Fatalf("read from the database: %s, %q, %v", titles(ui), ui.userInstructions, ui.projects)
	}
	ui.persist(true)
	ui.db.Close()

	writeOldState(t, path, &conversation{ID: "c", Title: "Third"}, &conversation{ID: "a", Title: "Not this one"})
	ui = startIn(t, dir)
	ui.persist(true)
	if titles(ui) != "First,Second,Third" || !store.Moved(path) {
		t.Fatalf("after an earlier 1loop ran: %s", titles(ui))
	}
	ui.db.Close()
	if ui = startIn(t, dir); titles(ui) != "First,Second,Third" {
		t.Fatalf("read again: %s", titles(ui))
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A database that is broken is put aside and 1loop starts empty; one that a
// newer 1loop wrote is left alone, and nothing is saved.
func TestUnreadableDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, store.FileName)
	os.WriteFile(path, []byte(strings.Repeat("not a database", 1000)), 0o600)
	ui := startIn(t, dir)
	broken, _ := filepath.Glob(path + ".unreadable-*")
	if len(broken) != 1 || ui.stateBlocked || !strings.Contains(ui.stateProblem, broken[0]) {
		t.Fatalf("broken: %v, blocked %v, %q", broken, ui.stateBlocked, ui.stateProblem)
	}
	ui.chats = []*conversation{{ID: "a", Title: "New"}}
	ui.persist(true)
	if ui.saveError != "" {
		t.Fatal(ui.saveError)
	}
	if err := ui.db.Read(nil, "PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	ui.db.Close()
	ui = startIn(t, dir)
	if !ui.stateBlocked || !strings.Contains(ui.stateProblem, "newer 1loop") {
		t.Fatalf("newer: blocked %v, %q", ui.stateBlocked, ui.stateProblem)
	}
	ui.persist(true)
	if ui.db != nil || !exists(path) {
		t.Fatal("written over a newer 1loop's database")
	}
}
