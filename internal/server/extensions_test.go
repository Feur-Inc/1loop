// SPDX-License-Identifier: MPL-2.0

package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/extensions"
)

// An installer agent's project is registered on the server, once, with its
// chats.
func TestInstallerProjectOnAServer(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	server, _ := pairedServer(t)
	host := server.extensionHost()
	folder := filepath.Join(host.Projects(), extensions.InstallerProject)
	mkdir(t, folder)
	if _, _, err := host.StartChat(folder, "Install o/tool", "Install it"); err == nil {
		t.Fatal("a chat started without a model")
	}
	connection := agent.Connection{ID: "c", Name: "Local", Provider: "compatible", BaseURL: model.URL + "/v1", Enabled: true, AllModels: true}
	server.mu.Lock()
	server.connections = []agent.Connection{connection}
	server.cfg = connection.Config(server.root)
	server.cfg.Model = "mock"
	server.mu.Unlock()
	project, id, err := host.StartChat(folder, "Install o/tool", "Install it")
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	chat := server.chatLocked(id)
	if chat == nil || chat.Config.Workspace != project || chat.Title != "Install o/tool" {
		t.Fatalf("chat: %+v", chat)
	}
	if count := len(slices.DeleteFunc(slices.Clone(server.projects), func(path string) bool { return path != project })); count != 1 {
		t.Fatalf("projects: %v", server.projects)
	}
	if _, _, err := host.StartChat(filepath.Dir(server.root), "x", "x"); err == nil {
		t.Fatal("a project out of the projects folder was accepted")
	}
}
