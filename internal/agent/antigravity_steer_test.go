// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAntigravityMidTurnSteerSentBeforePromptEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	logPath := filepath.Join(bin, "acp.log")
	logJSON, _ := json.Marshal(logPath)
	script := `#!/usr/bin/env python3
import json, sys, threading

log_path = ` + string(logJSON) + `
def log(entry):
    with open(log_path, "a") as f:
        f.write(json.dumps(entry) + "\n")

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "acp-steer-1"
first_prompt_id = None
steered = threading.Event()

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
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        if first_prompt_id is None:
            first_prompt_id = mid
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "tool_call", "toolCallId": "tc-1", "name": "run_command", "status": "in_progress", "rawInput": {"CommandLine": "sleep 1"}}}})
            def finish_when_steered():
                got = steered.wait(timeout=3.0)
                send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "status": "completed", "rawOutput": "ok"}}})
                send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "steered=" + str(got)}}}})
                send({"jsonrpc": "2.0", "id": first_prompt_id, "result": {"stopReason": "end_turn"}})
            threading.Thread(target=finish_when_steered, daemon=True).start()
        else:
            steered.set()
            send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	var mu sync.Mutex
	var steerQueue []Message
	toolStarted := make(chan struct{}, 1)
	var answer strings.Builder

	inbox := Inbox{
		Steer: func() []Message {
			mu.Lock()
			defer mu.Unlock()
			out := steerQueue
			steerQueue = nil
			return out
		},
		Next: func() (Message, bool) { return Message{}, false },
	}
	go func() {
		<-toolStarted
		mu.Lock()
		steerQueue = append(steerQueue, Message{Role: "user", Content: "CHANGE_DIRECTION_NOW"})
		mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Model: "gemini-test"}
	err := (&App{}).runAntigravity(ctx, cfg, []Message{{Role: "user", Content: "start"}}, inbox, func(kind string, data any) {
		if kind == "tool" {
			select {
			case toolStarted <- struct{}{}:
			default:
			}
		}
		if kind == "delta" {
			answer.WriteString(data.(string))
		}
	})
	if err != nil {
		t.Fatalf("runAntigravity: %v", err)
	}
	if !strings.Contains(answer.String(), "steered=True") {
		raw, _ := os.ReadFile(logPath)
		t.Fatalf("mid-turn steer was not sent while first prompt was in flight; answer=%q log=%s", answer.String(), raw)
	}
}

func TestAntigravityMidTurnSteerSupersededPromptCancelled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys, threading

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "acp-steer-cancel-1"
first_prompt_id = None
steered = threading.Event()
second_id_box = []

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
        if first_prompt_id is None:
            first_prompt_id = mid
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "tool_call", "toolCallId": "tc-1", "name": "run_command", "status": "in_progress", "rawInput": {"CommandLine": "sleep 1"}}}})
            def finish_after_steer():
                if not steered.wait(timeout=3.0):
                    send({"jsonrpc": "2.0", "id": first_prompt_id, "result": {"stopReason": "end_turn"}})
                    return
                # First prompt is cancelled as superseded while the second prompt is still in flight.
                send({"jsonrpc": "2.0", "id": first_prompt_id, "result": {"stopReason": "cancelled"}})
                send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "steered answer ok"}}}})
                send({"jsonrpc": "2.0", "id": second_id_box[0], "result": {"stopReason": "end_turn"}})
            threading.Thread(target=finish_after_steer, daemon=True).start()
        else:
            second_id_box.append(mid)
            steered.set()
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	var mu sync.Mutex
	var steerQueue []Message
	toolStarted := make(chan struct{}, 1)
	var answer strings.Builder

	inbox := Inbox{
		Steer: func() []Message {
			mu.Lock()
			defer mu.Unlock()
			out := steerQueue
			steerQueue = nil
			return out
		},
		Next: func() (Message, bool) { return Message{}, false },
	}
	go func() {
		<-toolStarted
		mu.Lock()
		steerQueue = append(steerQueue, Message{Role: "user", Content: "STEER_REPLACE"})
		mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Model: "gemini-test"}
	err := (&App{}).runAntigravity(ctx, cfg, []Message{{Role: "user", Content: "start"}}, inbox, func(kind string, data any) {
		if kind == "tool" {
			select {
			case toolStarted <- struct{}{}:
			default:
			}
		}
		if kind == "delta" {
			answer.WriteString(data.(string))
		}
	})
	if err != nil {
		t.Fatalf("runAntigravity failed when superseded prompt returned cancelled: %v", err)
	}
	if !strings.Contains(answer.String(), "steered answer ok") {
		t.Fatalf("expected steered answer, got %q", answer.String())
	}
}
