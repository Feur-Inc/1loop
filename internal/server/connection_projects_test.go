// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// A connection limited to a project is used there only: by new chats, the
// model menu, subchats, automatic resumption and a run (#613).
func TestServerConnectionLimitedToAProject(t *testing.T) {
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
	work, other := add("work"), add("other")
	job := agent.Connection{ID: "job", Name: "Job", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true, Projects: []string{work}}
	own := agent.Connection{ID: "own", Name: "Own", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true}
	server.mu.Lock()
	server.connections = []agent.Connection{job, own}
	server.cfg = agent.Config{Provider: "vllm", ConnectionID: "job", BaseURL: job.BaseURL, Model: "big", Workspace: work}
	server.choices = map[string]agent.ModelChoice{"big · Job": {Connection: job, ID: "big"}, "small · Own": {Connection: own, ID: "small"}}
	server.mu.Unlock()

	newChat := func(workspace string) *serverChat {
		code, body := call("POST", "/api/send", map[string]any{"text": "hi", "workspace": workspace}, true)
		if code != 200 {
			t.Fatalf("send: %d %s", code, body)
		}
		var reply struct{ Chat string }
		json.Unmarshal([]byte(body), &reply)
		server.mu.Lock()
		defer server.mu.Unlock()
		return server.chatLocked(reply.Chat)
	}
	inside, outside := newChat(work), newChat(other)
	if inside.Config.Model != "big" || outside.Config.Model != "small" || outside.Config.Workspace != other {
		t.Fatalf("new chats: %q in the project, %q outside", inside.Config.Model, outside.Config.Model)
	}
	call("POST", "/api/stop", map[string]any{"chat": outside.ID}, true)
	waitFor(t, server, "the runs to end", func() bool { return outside.run == nil && inside.run == nil })
	if code, body := call("POST", "/api/model", map[string]any{"chat": outside.ID, "label": "big · Job"}, true); code != 400 || !strings.Contains(body, "limited to other projects") {
		t.Errorf("choosing it outside: %d %s", code, body)
	}

	server.mu.Lock()
	access, cfg := server.subchatAccess(outside), server.runConfigLocked(outside, nil)
	server.mu.Unlock()
	if _, err := access.Model(context.Background(), "big"); err == nil {
		t.Error("a subchat may use it outside its project")
	}
	step := agent.ResumeStep{Action: "switch", ConnectionID: "job", Model: "big"}
	if _, err := cfg.ResumeModel(context.Background(), step); err == nil {
		t.Error("automatic resumption switches to it outside its project")
	}
	server.mu.Lock()
	cfg = server.runConfigLocked(inside, nil)
	server.mu.Unlock()
	if _, err := cfg.ResumeModel(context.Background(), step); err != nil {
		t.Errorf("in its project: %v", err)
	}
	// A chat already on it when the limit came refuses to run.
	server.mu.Lock()
	outside.Config.ConnectionID, outside.Config.Model = "job", "big"
	cfg = server.runConfigLocked(outside, nil)
	server.mu.Unlock()
	if err := server.backend.Run(context.Background(), cfg, []agent.Message{{Role: "user", Content: "hi"}}, agent.Inbox{}, func(string, any) {}); err == nil || !strings.Contains(err.Error(), "limited to other projects") {
		t.Errorf("a run outside: %v", err)
	}

	// A client that does not know the limit leaves it; the limit follows a
	// renamed project, and stays when the project is deleted.
	job.Projects = nil
	if code, body := call("POST", "/api/connections", map[string]any{"connection": job}, true); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	limits := func() []string {
		server.mu.Lock()
		defer server.mu.Unlock()
		connection, _ := server.connectionLocked("job")
		return connection.Projects
	}
	if got := limits(); !slices.Equal(got, []string{work}) {
		t.Errorf("after an older client saved it: %q", got)
	}
	if code, body := call("POST", "/api/projects/rename", map[string]any{"path": work, "name": "renamed"}, true); code != 200 {
		t.Fatalf("rename: %d %s", code, body)
	}
	if got := limits(); !slices.Equal(got, []string{filepath.Join(filepath.Dir(work), "renamed")}) {
		t.Errorf("after a rename: %q", got)
	}
	if code, _ := call("POST", "/api/connections", map[string]any{"connection": job, "projects": []string{}}, true); code != 200 || limits() != nil && len(limits()) > 0 {
		t.Errorf("the limit is not lifted: %d %q", code, limits())
	}
}

// With several accounts left, a new chat takes the first model the clients
// list: the one the phone shows before it starts.
func TestLimitedModelGivesWayToTheFirstListed(t *testing.T) {
	server, _ := pairedServer(t)
	job := agent.Connection{ID: "job", Name: "Job", Provider: "vllm", Enabled: true, AllModels: true, Projects: []string{"/work"}}
	a := agent.Connection{ID: "a", Name: "A", Provider: "vllm", Enabled: true, AllModels: true}
	b := agent.Connection{ID: "b", Name: "B", Provider: "vllm", Enabled: true, AllModels: true}
	server.mu.Lock()
	defer server.mu.Unlock()
	server.connections = []agent.Connection{b, job, a}
	server.choices = map[string]agent.ModelChoice{"big · Job": {Connection: job, ID: "big"}, "claude-opus-5-6 · B": {Connection: b, ID: "claude-opus-5-6"}, "zeta · A": {Connection: a, ID: "zeta"}}
	cfg := server.leaveLimitedModelLocked(agent.Config{Provider: "vllm", ConnectionID: "job", Model: "big", Workspace: "/other"})
	listed := ""
	for _, model := range server.settingsLocked()["models"].([]remoteapi.Model) {
		if model.Account != "job" {
			listed = model.ID
			break
		}
	}
	if cfg.Model != listed || cfg.Model != "zeta" || cfg.Workspace != "/other" {
		t.Errorf("the chat starts on %q in %q, the list begins with %q", cfg.Model, cfg.Workspace, listed)
	}
}
