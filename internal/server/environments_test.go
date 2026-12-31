// SPDX-License-Identifier: MPL-2.0

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/testenv"
)

// environmentModel is a scripted model: each line of the user's message is
// a call of test_environment, made one after the other; told that its turn
// came, it runs a command there and returns it.
func environmentModel(t *testing.T) *httptest.Server {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		var request struct {
			Messages []struct{ Role, Content string }
		}
		_ = json.Unmarshal(body, &request)
		script, done := "", 0
		for i := len(request.Messages) - 1; i >= 0; i-- {
			if message := request.Messages[i]; message.Role == "user" && (strings.HasPrefix(message.Content, "{") || strings.HasPrefix(message.Content, "[Test environment")) {
				script = message.Content
				break
			} else if message.Role == "tool" {
				done++
			}
		}
		if strings.HasPrefix(script, "[Test environment") {
			yours := strings.Contains(script, "it is yours")
			script = ""
			if yours {
				script = `{"action":"run","environment":"Box","command":"echo tested in $PWD"}` + "\n" + `{"action":"release","environment":"Box"}`
			}
		}
		var steps []string
		for _, line := range strings.Split(script, "\n") {
			if strings.HasPrefix(line, "{") {
				steps = append(steps, line)
			}
		}
		delta, reason := map[string]any{"content": "Done."}, "stop"
		if done < len(steps) {
			delta, reason = map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("c%d-%d", len(request.Messages), done), "type": "function",
				"function": map[string]string{"name": "test_environment", "arguments": steps[done]}}}}, "tool_calls"
		}
		for _, choice := range []map[string]any{{"index": 0, "delta": delta}, {"index": 0, "delta": map[string]any{}, "finish_reason": reason}} {
			data, _ := json.Marshal(map[string]any{"choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	return model
}

// Two chats share a machine: the second waits, is started when its turn
// comes, and every client sees where each stands.
func TestEnvironmentsOnTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	model := environmentModel(t)
	server, root, call := testServer(t)
	server.cfg = agent.Config{Provider: "compatible", ConnectionID: "c", Model: "m", BaseURL: model.URL + "/v1", Workspace: root}
	server.approvalMode = "yolo"
	server.startEnvironments()
	post := func(path string, body, reply any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		code, data := call("POST", path, bytes.NewReader(raw))
		if code != 200 {
			t.Fatalf("%s: %d %s", path, code, data)
		}
		if reply != nil {
			_ = json.Unmarshal([]byte(data), reply)
		}
	}
	var overview testenv.Overview
	post("/api/environments/save", testenv.Input{Environment: testenv.Environment{Name: "Box", Kind: testenv.Command, Command: "env"}}, &overview)
	if len(overview.Environments) != 1 || len(overview.Environments[0].Projects) != 0 {
		t.Fatalf("%+v", overview)
	}
	send := func(text string) *serverChat {
		t.Helper()
		var reply struct{ Chat string }
		post("/api/send", map[string]any{"text": text}, &reply)
		server.mu.Lock()
		defer server.mu.Unlock()
		return server.chatLocked(reply.Chat)
	}
	texts := func(chat *serverChat) string {
		server.mu.Lock()
		defer server.mu.Unlock()
		var out []string
		for _, item := range chat.Items {
			out = append(out, item.Kind+": "+item.Text+item.Failed)
		}
		return strings.Join(out, "\n")
	}
	const request = `{"action":"request","environment":"Box","task":"check the build"}`

	refused := send(request)
	waitIdle(t, server, refused)
	if text := texts(refused); !strings.Contains(text, "unavailable") {
		t.Fatalf("a project without the user's choice used it:\n%s", text)
	}

	path := "/api/projects/environments?path=" + url.QueryEscape(root)
	if code, _ := call("POST", "/api/projects/environments?path=/not/a/project", strings.NewReader(`{"environments":[]}`)); code != 404 {
		t.Fatalf("a folder that is no project: %d", code)
	}
	var access testenv.ProjectAccess
	post(path, testenv.ProjectAccess{Environments: []string{overview.Environments[0].ID, "unknown"}}, &access)
	if len(access.Environments) != 1 {
		t.Fatalf("%+v", access)
	}

	first := send(request)
	waitIdle(t, server, first)
	second := send(request)
	waitIdle(t, server, second)
	meta := func(chat *serverChat) remoteapi.Meta {
		server.mu.Lock()
		defer server.mu.Unlock()
		return server.metaLocked(chat)
	}
	if got := meta(first).Environments; len(got) != 1 || got[0].State != testenv.Active || got[0].Task != "check the build" {
		t.Fatalf("first: %+v\n%s", got, texts(first))
	}
	if got := meta(second).Environments; len(got) != 1 || got[0].State != testenv.Waiting || got[0].Position != 1 || !strings.Contains(got[0].Ahead, first.Title) {
		t.Fatalf("second: %+v\n%s", got, texts(second))
	}
	post("/api/environments/end", map[string]string{"ticket": meta(first).Environments[0].Ticket}, nil)
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(texts(second), "returned and clean") {
		if time.Now().After(deadline) {
			t.Fatalf("the second chat was not started for its turn:\n%s", texts(second))
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitIdle(t, server, second)
	if text := texts(second); !strings.Contains(text, "note: Test environment “Box”: it is yours") || !strings.Contains(text, "tested in "+filepath.Join(home, ".1loop-tests", "1loop-")) {
		t.Fatalf("second:\n%s", text)
	}
	if !strings.Contains(texts(first), "the user took it back") || len(meta(second).Environments) != 0 {
		t.Fatalf("first:\n%s", texts(first))
	}

	if code, data := call("GET", "/api/environments", nil); code != 200 || !strings.Contains(string(data), `"projects":["`) {
		t.Fatalf("%d %s", code, data)
	}
	post("/api/environments/delete", map[string]string{"id": overview.Environments[0].ID}, &overview)
	if len(overview.Environments) != 0 {
		t.Fatalf("%+v", overview)
	}
}
