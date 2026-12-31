// SPDX-License-Identifier: MPL-2.0

package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"1loop/internal/agent"
)

// Another reasoning level is not another model: a chat a usage limit moved
// still goes back to its own account, as on the desktop.
func TestSameModelKeepsTheWayHome(t *testing.T) {
	connection := agent.Connection{ID: "b", Provider: "claudecode", Enabled: true}
	opus := agent.ModelChoice{Connection: connection, ID: "opus", Name: "Opus", Efforts: []string{"low", "high"}, DefaultEffort: "high"}
	haiku := agent.ModelChoice{Connection: connection, ID: "haiku", Name: "Haiku"}
	chat := &serverChat{ID: "c", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}, Config: agent.Config{ConnectionID: "b", Provider: "claudecode", Model: "opus", Effort: "high",
		Workspace: t.TempDir(), Home: &agent.ResumeHome{ConnectionID: "a", Model: "opus", At: "b", AtModel: "opus"}}}
	server, _, _ := testServer(t)
	server.mu.Lock()
	server.connections, server.chats = []agent.Connection{connection}, []*serverChat{chat}
	server.choices = map[string]agent.ModelChoice{"Opus": opus, "Haiku": haiku}
	server.mu.Unlock()
	choose := func(body string) {
		t.Helper()
		answer := httptest.NewRecorder()
		if server.setModel(answer, httptest.NewRequest("POST", "/api/model", strings.NewReader(body))); answer.Code != 200 {
			t.Fatalf("%d %s", answer.Code, answer.Body)
		}
	}
	if choose(`{"chat":"c","label":"Opus","effort":"low"}`); chat.Config.Home == nil || chat.Config.Effort != "low" {
		t.Errorf("the same model: home %+v, reasoning %q", chat.Config.Home, chat.Config.Effort)
	}
	if choose(`{"chat":"c","label":"Haiku"}`); chat.Config.Home != nil {
		t.Errorf("another model keeps home %+v", chat.Config.Home)
	}
}
