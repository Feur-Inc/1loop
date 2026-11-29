// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeAgyACP puts a Python-backed fake `agy` on PATH that implements the
// ACP v1 stdio JSON-RPC handshake, session/new, session/resume,
// session/set_config_option, session/set_mode, session/prompt, and
// session/request_permission, logging every JSON-RPC method it receives.
func fakeAgyACP(t *testing.T) (logPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	logPath = filepath.Join(bin, "acp.log")
	script := `#!/usr/bin/env python3
import json, sys

log_path = ` + `"` + logPath + `"` + `
def log(entry):
    with open(log_path, "a") as f:
        f.write(json.dumps(entry) + "\n")

log({"argv": sys.argv[1:]})

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

pending_prompt_id = None
sid = "acp-sess-1"

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    log(msg)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({
            "jsonrpc": "2.0",
            "id": mid,
            "result": {
                "protocolVersion": 1,
                "agentCapabilities": {
                    "_meta": {"antigravity": {"systemPrompt": {"append": True}}}
                },
            },
        })
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method == "session/resume":
        sid = msg["params"]["sessionId"]
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        pending_prompt_id = mid
        send({
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_thought_chunk", "content": {"type": "text", "text": "thinking"}}},
        })
        send({
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {
                "sessionId": sid,
                "update": {
                    "sessionUpdate": "tool_call",
                    "toolCallId": "tc-1",
                    "name": "run_command",
                    "status": "in_progress",
                    "rawInput": {"CommandLine": "ls"},
                },
            },
        })
        send({
            "jsonrpc": "2.0",
            "id": "perm-1",
            "method": "session/request_permission",
            "params": {
                "sessionId": sid,
                "toolCall": {
                    "toolCallId": "tc-1",
                    "name": "run_command",
                    "title": "ls",
                    "rawInput": {"CommandLine": "ls"},
                },
                "options": [
                    {"optionId": "allow", "name": "Allow", "kind": "allow_once"},
                    {"optionId": "deny", "name": "Deny", "kind": "reject_once"},
                ],
            },
        })
    elif method is None and mid == "perm-1":
        outcome = msg.get("result", {}).get("outcome", {})
        opt = outcome.get("optionId", "")
        if opt == "allow":
            send({
                "jsonrpc": "2.0",
                "method": "session/update",
                "params": {
                    "sessionId": sid,
                    "update": {
                        "sessionUpdate": "tool_call_update",
                        "toolCallId": "tc-1",
                        "name": "run_command",
                        "status": "completed",
                        "rawOutput": {"output": "a.txt", "exit_code": 0},
                    },
                },
            })
            send({
                "jsonrpc": "2.0",
                "method": "session/update",
                "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Found a.txt"}}},
            })
        else:
            send({
                "jsonrpc": "2.0",
                "method": "session/update",
                "params": {
                    "sessionId": sid,
                    "update": {
                        "sessionUpdate": "tool_call_update",
                        "toolCallId": "tc-1",
                        "name": "run_command",
                        "status": "failed",
                        "rawOutput": {"error": "Permission denied"},
                    },
                },
            })
            send({
                "jsonrpc": "2.0",
                "method": "session/update",
                "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Denied"}}},
            })
        send({
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {"sessionId": sid, "update": {"sessionUpdate": "usage_update", "used": 42}},
        })
        send({
            "jsonrpc": "2.0",
            "id": pending_prompt_id,
            "result": {"stopReason": "end_turn", "usage": {"inputTokens": 42, "outputTokens": 5, "cachedReadTokens": 10}},
        })
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	return logPath
}

func TestRunAntigravityACPApprovesInSession(t *testing.T) {
	logPath := fakeAgyACP(t)
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	var events []string
	var session, delta string
	var usage int
	emit := func(kind string, value any) {
		events = append(events, kind)
		switch kind {
		case "approval":
			go backend.Approve(value.(map[string]any)["id"].(string), true)
		case "session":
			session = value.(string)
		case "delta":
			delta += value.(string)
		case "usage":
			usage = value.(int)
		}
	}
	cfg := Config{
		Provider:         "antigravity",
		Model:            "gemini-4-neon",
		Effort:           "medium",
		Workspace:        t.TempDir(),
		UserInstructions: "Be concise.",
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "list"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if session != "agy:acp-sess-1" {
		t.Fatalf("session = %q, want agy:acp-sess-1", session)
	}
	if delta != "Found a.txt" {
		t.Fatalf("delta = %q, want Found a.txt", delta)
	}
	if usage != 42 {
		t.Fatalf("usage = %d, want 42", usage)
	}
	raw, _ := os.ReadFile(logPath)
	logText := string(raw)
	if strings.Count(logText, `"argv"`) != 1 {
		t.Fatalf("expected a single agy acp process (in-session approval without restart), log:\n%s", logText)
	}
	for _, want := range []string{`"acp"`, `"initialize"`, `"session/new"`, `"Be concise."`, `"thought_level"`, `"optionId": "allow"`} {
		if !strings.Contains(logText, want) {
			t.Fatalf("ACP log missing %s:\n%s", want, logText)
		}
	}
	joined := strings.Join(events, " ")
	for _, want := range []string{"approval", "tool_result", "delta", "message_end", "session_synced"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing event %s in %s", want, joined)
		}
	}
}

func TestRunAntigravityACPDeniesInSession(t *testing.T) {
	logPath := fakeAgyACP(t)
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	var toolFailed bool
	emit := func(kind string, value any) {
		switch kind {
		case "approval":
			go backend.Approve(value.(map[string]any)["id"].(string), false)
		case "tool_result":
			if out, ok := value.(ToolOutcome); ok && out.Err != nil {
				toolFailed = true
			}
		}
	}
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Session: "agy:resumed-99"}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "list"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if !toolFailed {
		t.Fatal("expected denied tool_result to carry an error")
	}
	raw, _ := os.ReadFile(logPath)
	logText := string(raw)
	if !strings.Contains(logText, `"session/resume"`) || !strings.Contains(logText, `"resumed-99"`) {
		t.Fatalf("expected session/resume for resumed-99, log:\n%s", logText)
	}
	if !strings.Contains(logText, `"optionId": "deny"`) {
		t.Fatalf("expected deny reply, log:\n%s", logText)
	}
}

func TestAntigravityMCPToolListHasNoDuplicates(t *testing.T) {
	cfg := Config{
		Provider:    "antigravity",
		Todo:        &TodoState{},
		Goal:        &GoalState{},
		Preferences: func(context.Context, func(string) (string, error)) error { return nil },
		Subchats:    &SubchatAccess{},
		Chats:       &ChatAccess{},
		Settings:    &SettingsAccess{},
	}
	tools := claudeMCPToolList(claudeMCPDefinitions(cfg))
	seen := map[string]bool{}
	for _, raw := range tools {
		name := raw.(map[string]any)["name"].(string)
		if seen[name] {
			t.Fatalf("duplicate MCP tool %q in Antigravity tools/list", name)
		}
		seen[name] = true
	}
	for _, want := range []string{"update_todo", "memory", "subchat", "chats"} {
		if !seen[want] {
			t.Fatalf("expected %q in Antigravity MCP tools/list, got %v", want, seen)
		}
	}
}

func TestAntigravityACPAssistantSupport(t *testing.T) {
	cfg := Config{
		Provider: "antigravity",
		Assistant: &AssistantTools{
			Prompt: "You are Loopy.",
			Definitions: []map[string]any{
				{"type": "function", "function": map[string]any{"name": "loopy_note", "description": "note", "parameters": map[string]any{"type": "object"}}},
			},
		},
	}
	if !acpAutoApproveMCP(cfg, "mcp_1loop_todo_loopy_note") {
		t.Fatal("expected Loopy assistant MCP tool to be auto-approved")
	}
	if !acpAutoApproveMCP(cfg, "mcp_1loop_todo_subchat") {
		t.Fatal("expected 1loop_todo subchat MCP tool to be auto-approved")
	}
	if acpAutoApproveMCP(cfg, "run_command") {
		t.Fatal("run_command must not be auto-approved by acpAutoApproveMCP")
	}
}
