// SPDX-License-Identifier: MPL-2.0

package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
)

// Messages sent while a server chat compacts wait where every client shows
// them, and the line under the chat says "Compacting the conversation"
// until the compaction is over: with Claude Code, which compacts its own
// session, and with a model 1loop compacts for.
func TestMessagesSentWhileCompacting(t *testing.T) {
	const compacting = "Compacting the conversation…"
	// check sends messages during the compaction, ends it, and waits for
	// the model to read them.
	check := func(t *testing.T, server *headlessServer, call func(string, string, io.Reader) (int, []byte), body map[string]any, end func(), read func() string) string {
		t.Helper()
		post := func(path string, body map[string]any) []byte {
			t.Helper()
			raw, _ := json.Marshal(body)
			code, data := call("POST", path, bytes.NewReader(raw))
			if code != 200 {
				t.Fatalf("%s %v: %d %s", path, body, code, data)
			}
			return data
		}
		var reply struct{ Chat string }
		json.Unmarshal(post("/api/send", body), &reply)
		chat := func() *serverChat { return server.chatLocked(reply.Chat) }
		waitFor(t, server, "the compaction", func() bool { return server.metaLocked(chat()).Label == compacting })
		post("/api/send", map[string]any{"chat": reply.Chat, "text": "steered one", "mode": "steer"})
		post("/api/send", map[string]any{"chat": reply.Chat, "text": "steered two", "mode": "steer"})
		post("/api/send", map[string]any{"chat": reply.Chat, "text": "queued", "mode": "queue"})
		time.Sleep(700 * time.Millisecond) // the agent looks at its inbox every 200 ms
		server.mu.Lock()
		meta := server.metaLocked(chat())
		server.mu.Unlock()
		if meta.Label != compacting || meta.Mark != "compact" {
			t.Errorf("while compacting, the line says %q (%s)", meta.Label, meta.Mark)
		}
		if !slices.Equal(meta.Steer, []string{"steered one", "steered two"}) || !slices.Equal(meta.Queue, []string{"queued"}) {
			t.Errorf("while compacting: steer %q, queue %q", meta.Steer, meta.Queue)
		}
		end()
		waitFor(t, server, "the end", func() bool { return chat().run == nil })
		for _, text := range []string{"steered one", "steered two", "queued"} {
			if !strings.Contains(read(), text) {
				t.Errorf("the model never read %q", text)
			}
		}
		return reply.Chat
	}

	t.Run("claude", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the fake claude is a shell script")
		}
		bin := t.TempDir()
		gate, input := filepath.Join(bin, "gate"), filepath.Join(bin, "input.jsonl")
		script := `#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' "$line" >> "` + input + `"
  case "$line" in
  *'"get_context_usage"'*)
    printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"1loop-context","response":{}}}' ;;
  *'"type":"user"'*)
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s1","apiKeySource":"none"}'
    if [ ! -e "` + gate + `" ]; then
      printf '%s\n' '{"type":"system","subtype":"status","status":"compacting"}'
      while [ ! -e "` + gate + `" ]; do sleep 0.05; done
      printf '%s\n' '{"type":"system","subtype":"status","status":null,"compact_result":"success"}'
    fi
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"x","content":[{"type":"text","text":"ok"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s1"}' ;;
  esac
done
`
		os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("HOME", t.TempDir())
		server, root, call := testServer(t)
		connection := agent.Connection{ID: "claude", Name: "Claude", Provider: "claudecode", Enabled: true, AllModels: true}
		server.mu.Lock()
		server.cfg = agent.Config{Provider: "claudecode", ConnectionID: "claude", Model: "sonnet", Workspace: root}
		server.choices = map[string]agent.ModelChoice{"sonnet · Claude": {Connection: connection, ID: "sonnet"}}
		server.mu.Unlock()
		read := func() string { data, _ := os.ReadFile(input); return string(data) }
		id := check(t, server, call, map[string]any{"text": "first", "workspace": root}, func() { os.WriteFile(gate, nil, 0o600) }, read)

		// Stop during the next compaction ends the turn; nothing is sent.
		os.Remove(gate)
		send := func(path string, body map[string]any) {
			raw, _ := json.Marshal(body)
			call("POST", path, bytes.NewReader(raw))
		}
		send("/api/send", map[string]any{"chat": id, "text": "again"})
		waitFor(t, server, "the second compaction", func() bool { return server.metaLocked(server.chatLocked(id)).Label == compacting })
		send("/api/send", map[string]any{"chat": id, "text": "never read", "mode": "steer"})
		time.Sleep(400 * time.Millisecond)
		send("/api/stop", map[string]any{"chat": id})
		waitFor(t, server, "the stop", func() bool { return server.chatLocked(id).run == nil })
		if strings.Contains(read(), "never read") {
			t.Error("the message was sent although the compaction was stopped")
		}
	})

	t.Run("compatible", func(t *testing.T) {
		gate := make(chan struct{})
		asked := make(chan string, 20)
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			answer := "ok"
			if strings.Contains(string(body), "Session history:") {
				answer = "Goal: test."
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			} else {
				asked <- string(body)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": answer}, "finish_reason": "stop"}}})
			w.Write([]byte("data: " + string(data) + "\n\ndata: [DONE]\n\n"))
		}))
		defer model.Close()
		server, root, call := testServer(t)
		connection := agent.Connection{ID: "c", Name: "Local", Provider: "compatible", BaseURL: model.URL, Enabled: true, AllModels: true,
			ModelOptions: map[string]agent.ModelPreferences{"m": {CompactAt: 30000}}}
		cfg := agent.Config{Provider: "compatible", ConnectionID: "c", Model: "m", BaseURL: model.URL, Workspace: root}
		chat := &serverChat{ID: "long", Title: "Long", Config: cfg}
		for range 12 {
			chat.History = append(chat.History, agent.Message{Role: "user", Content: "go on"}, agent.Message{Role: "assistant", Content: strings.Repeat("a long answer ", 1200)})
		}
		ran := agent.IdentityOf(cfg)
		chat.Config.RanWith = &ran
		server.mu.Lock()
		server.cfg = cfg
		server.connections = []agent.Connection{connection}
		server.choices = map[string]agent.ModelChoice{"m · Local": {Connection: connection, ID: "m"}}
		server.chats = append(server.chats, chat)
		server.mu.Unlock()
		var all strings.Builder
		check(t, server, call, map[string]any{"chat": "long", "text": "first"}, func() { close(gate) }, func() string {
			for len(asked) > 0 {
				all.WriteString(<-asked)
			}
			return all.String()
		})
	})
}
