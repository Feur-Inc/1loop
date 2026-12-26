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
	"time"
)

// fakeAgyAsking gives up on a call after 3 seconds, as Antigravity does after
// 3 minutes, and calls again as the answer tells it to.
const fakeAgyAsking = `#!/usr/bin/env python3
import json, sys, urllib.request

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

def update(value):
    send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": "s", "update": value}})

def ask(number, arguments):
    raw = {"ServerName": "1loop_todo", "ToolName": "request_user_input", "Arguments": arguments}
    call = {"toolCallId": "ask-%d" % number, "name": "call_mcp_tool", "rawInput": raw}
    update({**call, "sessionUpdate": "tool_call", "status": "in_progress"})
    body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "request_user_input", "arguments": arguments}}).encode()
    request = urllib.request.Request(url, data=body, headers={"Content-Type": "application/json", "Authorization": auth}, method="POST")
    try:
        with urllib.request.urlopen(request, timeout=3) as answer:
            text, status = json.loads(answer.read())["result"]["content"][0]["text"], "completed"
    except OSError as error:
        text, status = "the call timed out: %s" % error, "failed"
    update({**call, "sessionUpdate": "tool_call_update", "status": status, "rawOutput": text})
    return text

for line in sys.stdin:
    message = json.loads(line)
    method, result = message.get("method"), {}
    if method == "session/new":
        server = message["params"]["mcpServers"][0]
        url, auth = server["url"], server["headers"][0]["value"]
        result = {"sessionId": "s"}
    elif method == "initialize":
        result = {"protocolVersion": 1, "agentCapabilities": {}}
    elif method == "session/prompt":
        text = ask(0, {"questions": [{"id": "colour", "header": "Colour", "question": "Which colour?", "options": [{"label": "Red", "description": ""}]}]})
        for number in range(1, 20):
            if "not answered yet" not in text:
                break
            text = ask(number, {"questions": []})
        update({"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Got " + text}})
        result = {"stopReason": "end_turn"}
    if method and "id" in message:
        send({"jsonrpc": "2.0", "id": message["id"], "result": result})
`

// The user takes longer than a call may last: the questions stay the same on
// screen and the answer reaches Antigravity through a later call.
func TestAntigravityWaitsForALateAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("ONELOOP_FLATPAK", "")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(fakeAgyAsking), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	limit := agyQuestionCall
	defer func() { agyQuestionCall = limit }()
	agyQuestionCall = 300 * time.Millisecond

	backend := &App{}
	var mu sync.Mutex
	var shown []string
	var text strings.Builder
	calls := 0
	emit := func(kind string, value any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "question":
			id := value.(QuestionRequest).ID
			shown = append(shown, id)
			time.AfterFunc(3500*time.Millisecond, func() { backend.Answer(id, map[string]string{"colour": "Red"}) })
		case "tool_result":
			calls++
			if outcome := value.(ToolOutcome); outcome.Err != nil {
				t.Errorf("a call failed: %v", outcome.Err)
			}
		case "delta":
			text.WriteString(value.(string))
		}
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := backend.runAntigravity(context.Background(), Config{Provider: "antigravity", Workspace: t.TempDir()}, []Message{{Role: "user", Content: "ask me"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if len(shown) != 1 || calls < 3 || !strings.Contains(text.String(), `"colour":"Red"`) {
		t.Fatalf("shown %d times, %d calls, the model got %q", len(shown), calls, text.String())
	}
	if backend.Asking(shown[0]) {
		t.Error("the questions stay open after the run")
	}
}
