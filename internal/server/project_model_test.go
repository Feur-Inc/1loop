// SPDX-License-Identifier: MPL-2.0

package server

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"1loop/internal/agent"
)

// A project's default model: its new chats start on it, the other
// projects' on the model last chosen; an empty one forgets it.
func TestServerProjectModel(t *testing.T) {
	server, call := pairedServer(t)
	add := func(name string) string {
		code, body := call("POST", "/api/projects", map[string]any{"path": name, "create": true}, true)
		if code != 200 {
			t.Fatalf("add %s: %d %s", name, code, body)
		}
		var added struct{ Workspace string }
		json.Unmarshal([]byte(body), &added)
		return added.Workspace
	}
	project, other := add("demo"), add("other")
	local := agent.Connection{ID: "local", Name: "Local", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true}
	server.mu.Lock()
	server.cfg = agent.Config{Provider: "vllm", ConnectionID: "local", BaseURL: local.BaseURL, Model: "small", Workspace: project}
	server.choices = map[string]agent.ModelChoice{
		"small · Local": {Connection: local, ID: "small"},
		"big · Local":   {Connection: local, ID: "big", Efforts: []string{"low", "high"}, DefaultEffort: "low"},
	}
	server.mu.Unlock()

	if code, body := call("POST", "/api/projects/model", map[string]any{"path": project, "account": "local", "model": "gone"}, true); code != 400 {
		t.Fatalf("an unknown model: %d %s", code, body)
	}
	if code, body := call("POST", "/api/projects/model", map[string]any{"path": project, "account": "local", "model": "big", "effort": "max"}, true); code != 400 {
		t.Fatalf("an unknown effort: %d %s", code, body)
	}
	if code, body := call("POST", "/api/projects/model", map[string]any{"path": project, "account": "local", "model": "big", "effort": "high"}, true); code != 200 {
		t.Fatalf("set: %d %s", code, body)
	}
	if code, body := call("GET", "/api/projects/model?path="+project, nil, true); code != 200 || !strings.Contains(body, `"model":"big"`) || !strings.Contains(body, `"effort":"high"`) {
		t.Fatalf("read back: %d %s", code, body)
	}
	// It follows the project renamed (before its chats run: a rename waits for them).
	if code, body := call("POST", "/api/projects/rename", map[string]any{"path": project, "name": "renamed"}, true); code != 200 {
		t.Fatalf("rename: %d %s", code, body)
	}
	renamed := filepath.Join(filepath.Dir(project), "renamed")
	server.mu.Lock()
	moved, left := server.projectModels[renamed], server.projectModels[project]
	server.mu.Unlock()
	if moved.Model != "big" || left.Model != "" {
		t.Fatalf("after a rename: %+v at the new path, %+v at the old one", moved, left)
	}
	project = renamed
	newChat := func(workspace string) agent.Config {
		code, body := call("POST", "/api/send", map[string]any{"text": "hi", "workspace": workspace}, true)
		if code != 200 {
			t.Fatalf("send: %d %s", code, body)
		}
		var reply struct{ Chat string }
		json.Unmarshal([]byte(body), &reply)
		server.mu.Lock()
		defer server.mu.Unlock()
		return server.chatLocked(reply.Chat).Config
	}
	if cfg := newChat(project); cfg.Model != "big" || cfg.Effort != "high" || cfg.Workspace != project {
		t.Errorf("a new chat of the project: model %q effort %q in %q", cfg.Model, cfg.Effort, cfg.Workspace)
	}
	if cfg := newChat(other); cfg.Model != "small" {
		t.Errorf("another project's new chat: model %q, want the one last chosen", cfg.Model)
	}
	if code, body := call("POST", "/api/projects/model", map[string]any{"path": project}, true); code != 200 {
		t.Fatalf("forget: %d %s", code, body)
	}
	if cfg := newChat(project); cfg.Model != "small" {
		t.Errorf("without a default: model %q, want the one last chosen", cfg.Model)
	}
}
