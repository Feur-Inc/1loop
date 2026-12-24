// SPDX-License-Identifier: MPL-2.0

package server

import (
	"encoding/json"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

func TestTaskOutputRoute(t *testing.T) {
	server, _, call := testServer(t)
	chat := &serverChat{ID: "c1", tasks: &agent.BackgroundTasks{}}
	server.mu.Lock()
	server.chats = append(server.chats, chat)
	server.mu.Unlock()
	chat.tasks.Adopt(agent.BackgroundTaskInfo{ID: "b1", Command: "make"}, nil)
	chat.tasks.EndAdopted("b1", 0, false, "built\n")
	code, body := call("GET", "/api/chats/c1/tasks/b1", nil)
	var got remoteapi.TaskOutput
	if err := json.Unmarshal(body, &got); err != nil || code != 200 || got.Output != "built\n" {
		t.Errorf("%d %s", code, body)
	}
	for _, path := range []string{"/api/chats/c1/tasks/none", "/api/chats/none/tasks/b1"} {
		if code, _ := call("GET", path, nil); code != 404 {
			t.Errorf("%s: %d", path, code)
		}
	}
}
