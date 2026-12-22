// SPDX-License-Identifier: MPL-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"1loop/internal/agent"
)

// A setting that could not be saved is refused and not applied: the client
// shows an error, and the server would forget the change at its next start.
func TestUnsavedSettingsAreNotApplied(t *testing.T) {
	server, _, call := testServer(t)
	server.mu.Lock()
	server.connections = []agent.Connection{{ID: "c", Name: "Box", Provider: "compatible"}}
	server.choices = map[string]agent.ModelChoice{"m · Box": {ID: "m", Connection: server.connections[0]}}
	server.approvalMode = "approval"
	dir := server.dir
	server.dir = filepath.Join(dir, "missing", "folder")
	os.WriteFile(filepath.Join(dir, "missing"), nil, 0600) // a file where the folder should be
	server.mu.Unlock()

	if code, data := call("POST", "/api/approval-mode", strings.NewReader(`{"mode":"yolo"}`)); code != 500 {
		t.Errorf("approval mode: %d %s", code, data)
	}
	if code, data := call("POST", "/api/model/compaction", strings.NewReader(`{"label":"m · Box","limit":5000}`)); code != 500 {
		t.Errorf("context limit: %d %s", code, data)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	server.dir = dir
	if server.approvalMode != "approval" {
		t.Errorf("approval mode %q applied without being saved", server.approvalMode)
	}
	if limit := server.connections[0].ModelOptions["m"].CompactAt; limit != 0 {
		t.Errorf("context limit %d applied without being saved", limit)
	}
}

// The key of -api-key-env is used, never written: the file keeps the one it had.
func TestEnvironmentKeyIsNotSaved(t *testing.T) {
	server, _, _ := testServer(t)
	saved := func() map[string]string {
		server.mu.Lock()
		defer server.mu.Unlock()
		if err := server.saveSettingsLocked(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(server.dir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var settings serverSettings
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		return settings.Keys
	}
	server.mu.Lock()
	server.keys = map[string]string{"c": "from-env", "d": "other"}
	server.envKey = environmentKey{connection: "c", value: "from-env"}
	server.mu.Unlock()
	if keys := saved(); keys["c"] != "" || keys["d"] != "other" || server.keys["c"] != "from-env" {
		t.Fatalf("saved %v, used %v", keys, server.keys)
	}
	server.envKey.saved = "older"
	if keys := saved(); keys["c"] != "older" {
		t.Fatalf("saved %v", keys)
	}
	server.keys["c"] = "typed" // the user gave another one since
	if keys := saved(); keys["c"] != "typed" {
		t.Fatalf("saved %v", keys)
	}
}

// A new server starts on its first connection's first model, always the same.
func TestDefaultModelFollowsTheConnections(t *testing.T) {
	models := func(names ...string) *httptest.Server {
		var data []map[string]string
		for _, name := range names {
			data = append(data, map[string]string{"id": name})
		}
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{"data": data})
		}))
	}
	first, second := models("a1", "a2", "a3"), models("b1", "b2")
	defer first.Close()
	defer second.Close()
	server, _, _ := testServer(t)
	for range 8 {
		server.mu.Lock()
		server.cfg.Model, server.choices = "", nil
		server.connections = []agent.Connection{
			{ID: "a", Name: "First", Provider: "compatible", BaseURL: first.URL, Enabled: true, AllModels: true},
			{ID: "b", Name: "Second", Provider: "compatible", BaseURL: second.URL, Enabled: true, AllModels: true},
		}
		server.mu.Unlock()
		server.loadModels()
		server.mu.Lock()
		model := server.cfg.Model
		server.mu.Unlock()
		if model != "a1" {
			t.Fatalf("default model %q, want a1", model)
		}
	}
}
