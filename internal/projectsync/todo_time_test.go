// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"bytes"
	"encoding/json"
	"testing"

	"1loop/internal/agent"
)

// A task list's total time travels with its chat, and does not make another
// revision of it.
func TestTodoTotalTravels(t *testing.T) {
	todo := &agent.TodoState{}
	if err := json.Unmarshal([]byte(`[{"id":"a","text":"One","status":"completed","startedAt":"2026-12-31T10:00:00Z","completedAt":"2026-12-31T11:00:00Z"}]`), todo); err != nil {
		t.Fatal(err)
	}
	untimed := Chat{ID: "c", Todo: todo.Copy()}.Revision()
	todo.SetSeconds(751)
	sent := Chat{ID: "c", Todo: todo}
	if sent.Revision() != untimed {
		t.Fatal("the total changes the chat's revision")
	}
	var wire bytes.Buffer
	if _, err := sent.Portable().writeJSON(&wire); err != nil {
		t.Fatal(err)
	}
	var got Chat
	if err := json.Unmarshal(wire.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if seconds := got.AtWorkspace(agent.Config{Workspace: "/w"}).Todo.Seconds(); seconds != 751 {
		t.Fatalf("total on the other device: %v s", seconds)
	}
}
