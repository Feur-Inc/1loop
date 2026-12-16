// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"1loop/internal/agent"
)

func TestAntigravitySessionResumedAcrossTurns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	logPath := filepath.Join(bin, "acp.log")
	logJSON, _ := json.Marshal(logPath)
	script := `#!/usr/bin/env python3
import json, sys

log_path = ` + string(logJSON) + `
def log(entry):
    with open(log_path, "a") as f:
        f.write(json.dumps(entry) + "\n")

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "loopy-agy-42"
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    log(msg)
    method, mid = msg.get("method"), msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method == "session/resume":
        sid = msg["params"]["sessionId"]
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "ok"}}}})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	h := &fakeHost{
		cfg:     agent.Config{Provider: "antigravity", ConnectionID: "agy-conn", Model: "gemini-test", ContextKey: "loopy"},
		backend: &agent.App{},
	}
	e, err := Open(context.Background(), t.TempDir(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)

	e.Send("first turn", nil)
	until(t, "turn 1 done", func() bool { return e.idle() && len(said(e)) == 1 })
	e.Send("second turn", nil)
	until(t, "turn 2 done", func() bool { return e.idle() && len(said(e)) == 2 })

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	if strings.Count(logText, `"session/new"`) != 1 {
		t.Fatalf("expected exactly 1 session/new across two turns, log:\n%s", logText)
	}
	if strings.Contains(logText, "[Earlier conversation in this chat, for context]") {
		t.Fatalf("turn 2 replayed conversation history instead of resuming session, log:\n%s", logText)
	}
}
