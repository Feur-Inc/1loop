// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"1loop/internal/store"
)

func startServerIn(t *testing.T, dir string) (*headlessServer, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	server, err := newHeadlessServer(ctx, t.TempDir(), dir, "")
	t.Cleanup(func() {
		if err == nil {
			server.close()
		}
		cancel()
	})
	return server, err
}

func chatTitles(server *headlessServer) string {
	var out []string
	for _, chat := range server.chats {
		out = append(out, chat.Title)
	}
	return strings.Join(out, ",")
}

// A server moves an earlier version's state.json into its database at its
// first start; one it cannot read stops it, as before, and stays (#648).
func TestServerStateMovesToTheDatabase(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	old := filepath.Join(dir, "state.json")
	os.WriteFile(old, []byte(`{"chats":[{"id":"a","title":"First","history":[{"role":"user","content":"hello"}],"items":[{"kind":"user","text":"hello"}]},{"id":"b","title":"Second"}],"devices":[{"name":"phone","tokenHash":"x","added":"2026-11-01T10:00:00Z"}]}`), 0600)
	for range 2 { // from state.json, then from the database
		server, err := startServerIn(t, dir)
		if err != nil {
			t.Fatal(err)
		}
		if chatTitles(server) != "First,Second" || server.chats[0].Items[0].Text != "hello" || len(server.devices) != 1 || server.devices[0].Name != "phone" {
			t.Fatalf("read %s, devices %+v", chatTitles(server), server.devices)
		}
		if !store.Moved(old) {
			t.Fatal("state.json is not put aside")
		}
		server.close()
	}
	// An earlier server says why it does not start.
	if _, _, err := readServerState(old); err == nil || !strings.Contains(err.Error(), "Update 1loop") {
		t.Errorf("an earlier server says: %v", err)
	}
	// One ran since, on a state.json of its own.
	os.WriteFile(old, []byte(`{"chats":[{"id":"c","title":"Third"}],"devices":[{"name":"tablet","tokenHash":"y","added":"2026-11-01T10:00:00Z"}]}`), 0600)
	server, err := startServerIn(t, dir)
	if err != nil || chatTitles(server) != "First,Second,Third" || len(server.devices) != 2 {
		t.Fatalf("after an earlier server ran: %v, %+v", err, server)
	}
	server.close()

	os.WriteFile(old, []byte(`{"chats":[`), 0600)
	if _, err := startServerIn(t, dir); err == nil || !strings.Contains(err.Error(), "state.json") {
		t.Errorf("a broken state.json: %v", err)
	}
	if store.Moved(old) {
		t.Error("the broken state.json was replaced")
	}
}
