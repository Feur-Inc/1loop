// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestAntigravityThoughtAfterTextUpdatesActivity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "acp-thought-1"
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method, mid = msg.get("method"), msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "hello "}}}})
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_thought_chunk", "content": {"type": "text", "text": "re-thinking"}}}})
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "world"}}}})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	var mu sync.Mutex
	var events []string
	inbox := Inbox{
		Steer: func() []Message { return nil },
		Next:  func() (Message, bool) { return Message{}, false },
	}
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Model: "gemini-test"}
	err := (&App{}).runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, inbox, func(kind string, data any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "delta":
			events = append(events, "delta:"+data.(string))
		case "activity":
			events = append(events, "activity:"+data.(Activity).State)
		}
	})
	if err != nil {
		t.Fatalf("runAntigravity: %v", err)
	}
	joined := strings.Join(events, ",")
	if !strings.Contains(joined, "delta:hello ,activity:think,delta:world") {
		t.Fatalf("expected activity:think between text deltas, got: %s", joined)
	}
}

// Two calls in a row of the same tool on the same target each tell what they
// do: the first one's result put the interface back to waiting (#858).
func TestAntigravitySameToolTwiceUpdatesActivity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "acp-twice-1"
def update(**fields):
    send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": fields}})

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method, mid = msg.get("method"), msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        for call in ("tc-1", "tc-2"):
            update(sessionUpdate="tool_call", toolCallId=call, name="run_command", status="in_progress", rawInput={"CommandLine": "make test"})
            update(sessionUpdate="tool_call_update", toolCallId=call, name="run_command", status="completed", rawOutput={"output": "ok", "exit_code": 0})
        update(sessionUpdate="agent_message_chunk", content={"type": "text", "text": "done"})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	var mu sync.Mutex
	var events []string
	inbox := Inbox{
		Steer: func() []Message { return nil },
		Next:  func() (Message, bool) { return Message{}, false },
	}
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Model: "gemini-test"}
	err := (&App{}).runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, inbox, func(kind string, data any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "tool", "tool_result":
			events = append(events, kind)
		case "activity":
			if activity := data.(Activity); activity.State == "call" {
				events = append(events, activity.Tool+" "+activity.Detail)
			}
		}
	})
	if err != nil {
		t.Fatalf("runAntigravity: %v", err)
	}
	if told := strings.Count(strings.Join(events, "\n"), "shell make test"); told != 2 {
		t.Fatalf("the activity was told %d times for two calls: %q", told, events)
	}
}
