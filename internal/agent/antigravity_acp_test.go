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

	"1loop/internal/usage"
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
import json, os, sys

log_path = ` + `"` + logPath + `"` + `
def log(entry):
    with open(log_path, "a") as f:
        f.write(json.dumps(entry) + "\n")

log({"argv": sys.argv[1:], "project_env": os.environ.get("TEST1LOOP")})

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
            "result": {"stopReason": "end_turn", "usage": {"inputTokens": 42, "outputTokens": 5, "cachedReadTokens": 10, "cachedWriteTokens": 3, "thoughtTokens": 2}},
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
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	logPath := fakeAgyACP(t)
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	var events []string
	var session, delta string
	var usedTokens int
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
			usedTokens = value.(int)
		}
	}
	ledger := usage.Open("")
	cfg := Config{
		Provider:         "antigravity",
		Model:            "gemini-4-neon",
		Effort:           "medium",
		Workspace:        t.TempDir(),
		UserInstructions: "Be concise.",
		Usage:            &UsageTag{Ledger: ledger, Chat: "c1"},
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "list"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	recs := ledger.Between(time.Time{}, time.Time{})
	if len(recs) != 1 {
		t.Fatalf("ledger records = %d, want 1", len(recs))
	}
	tok := recs[0].Tokens
	if tok.Input != 42 || tok.Output != 5 || tok.CacheRead != 10 || tok.CacheWrite != 3 || tok.Reasoning != 2 {
		t.Fatalf("recorded tokens = %+v, want {42 5 10 3 2}", tok)
	}
	if session != "agy:acp-sess-1" {
		t.Fatalf("session = %q, want agy:acp-sess-1", session)
	}
	if delta != "Found a.txt" {
		t.Fatalf("delta = %q, want Found a.txt", delta)
	}
	if usedTokens != 42 {
		t.Fatalf("usage = %d, want 42", usedTokens)
	}
	raw, _ := os.ReadFile(logPath)
	logText := string(raw)
	if strings.Count(logText, `"argv"`) != 1 {
		t.Fatalf("expected a single agy acp process (in-session approval without restart), log:\n%s", logText)
	}
	for _, want := range []string{
		`"acp"`, `"--process-per-session"`, `"--include-default-customizations=false"`, `"--gemini-dir"`, `"--agent"`, `"oneloop-local"`,
		`"initialize"`, `"session/new"`, `# 1loop`, `Be concise.`, `"thought_level"`, `"optionId": "allow"`,
	} {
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
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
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

func TestAntigravityMCPToolListWithProjectTools(t *testing.T) {
	noop := PanelToolHandler(func(context.Context, string, json.RawMessage) (PanelToolResult, error) { return PanelToolResult{}, nil })
	makeCfg := func(local bool) Config {
		cfg := Config{
			Provider:     "antigravity",
			Todo:         &TodoState{},
			Goal:         &GoalState{},
			Preferences:  func(context.Context, func(string) (string, error)) error { return nil },
			Subchats:     &SubchatAccess{},
			Chats:        &ChatAccess{},
			Settings:     &SettingsAccess{},
			ProjectTools: noop,
		}
		if local {
			cfg.ToolAllowed = func(name string) bool {
				return name != "shell" && name != "background_task" && name != "command_output"
			}
		}
		return cfg
	}

	check := func(label string, cfg Config, wantPresent, wantAbsent []string) {
		t.Helper()
		tools := claudeMCPToolList(claudeMCPDefinitions(cfg))
		seen := map[string]bool{}
		for _, raw := range tools {
			name := raw.(map[string]any)["name"].(string)
			if seen[name] {
				t.Fatalf("%s: duplicate MCP tool %q", label, name)
			}
			seen[name] = true
		}
		for _, want := range wantPresent {
			if !seen[want] {
				t.Fatalf("%s: expected %q in MCP tools/list", label, want)
			}
		}
		for _, absent := range wantAbsent {
			if seen[absent] {
				t.Fatalf("%s: %q should not be in MCP tools/list", label, absent)
			}
		}
	}

	common := []string{"read_file", "edit_file", "apply_patch", "list_directory", "search_files", "request_user_input", "update_todo", "wrap_up", "memory", "settings", "subchat", "chats", "get_goal", "create_goal", "update_goal"}
	check("local", makeCfg(true), common, []string{"shell", "background_task", "command_output", "checkpoint"})
	check("ssh", makeCfg(false), append(common, "shell", "background_task", "command_output"), []string{"checkpoint"})
}

func TestACPPermissionDecisionTable(t *testing.T) {
	baseCfg := Config{Provider: "antigravity", Workspace: "/work", ApprovalMode: "approval"}
	yoloCfg := Config{Provider: "antigravity", Workspace: "/work", ApprovalMode: "yolo"}
	blockedCfg := Config{Provider: "antigravity", Workspace: "/work", ApprovalMode: "yolo", ToolAllowed: func(name string) bool { return name != "shell" }}

	cases := []struct {
		name    string
		cfg     Config
		profile string
		tool    string
		input   string
		want    acpPermAction
	}{
		{"mcp 1loop_todo read_file", baseCfg, agyProfileLocal, "call_mcp_tool", `{"ServerName":"1loop_todo","ToolName":"read_file","Arguments":{"path":"a.go"}}`, acpPermAllow},
		{"mcp 1loop_todo blocked shell", blockedCfg, agyProfileLocal, "call_mcp_tool", `{"ServerName":"1loop_todo","ToolName":"shell","Arguments":{"command":"ls"}}`, acpPermDeny},
		{"mcp unknown server denied even in yolo", yoloCfg, agyProfileLocal, "call_mcp_tool", `{"ServerName":"evil","ToolName":"read_file","Arguments":{}}`, acpPermDeny},
		{"mcp malformed empty input", yoloCfg, agyProfileLocal, "call_mcp_tool", `{}`, acpPermDeny},
		{"search_web local", baseCfg, agyProfileLocal, "search_web", `{"query":"go"}`, acpPermAllow},
		{"search_web remote", baseCfg, agyProfileRemote, "search_web", `{"query":"go"}`, acpPermAllow},
		{"run_command local approval", baseCfg, agyProfileLocal, "run_command", `{"CommandLine":"ls"}`, acpPermAsk},
		{"run_command local yolo", yoloCfg, agyProfileLocal, "run_command", `{"CommandLine":"ls"}`, acpPermAllow},
		{"run_command remote approval denied", baseCfg, agyProfileRemote, "run_command", `{"CommandLine":"ls"}`, acpPermDeny},
		{"run_command remote yolo denied", yoloCfg, agyProfileRemote, "run_command", `{"CommandLine":"ls"}`, acpPermDeny},
		{"manage_task list local", baseCfg, agyProfileLocal, "manage_task", `{"Action":"list"}`, acpPermAllow},
		{"manage_task kill local asks", baseCfg, agyProfileLocal, "manage_task", `{"Action":"kill","TaskId":"t1"}`, acpPermAsk},
		{"manage_task kill local yolo", yoloCfg, agyProfileLocal, "manage_task", `{"Action":"kill","TaskId":"t1"}`, acpPermAllow},
		{"manage_task remote denied even yolo", yoloCfg, agyProfileRemote, "manage_task", `{"Action":"list"}`, acpPermDeny},
		{"native write_file denied even yolo", yoloCfg, agyProfileLocal, "write_file", `{"Path":"/work/a.go"}`, acpPermDeny},
		{"native invoke_subagent denied", yoloCfg, agyProfileLocal, "invoke_subagent", `{}`, acpPermDeny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, _ := acpPermissionDecision(tc.cfg, tc.profile, tc.tool, json.RawMessage(tc.input))
			if got != tc.want {
				t.Fatalf("acpPermissionDecision(%s, %s) = %v, want %v", tc.profile, tc.tool, got, tc.want)
			}
		})
	}
}

// TestAntigravitySelfApproveEnforcesApprovalsAndCapturesDiff verifies end to end:
// - call_mcp_tool unwrapping (including late rawInput arriving on tool_call_update),
// - 1loop self-approval & editable diff review for edit_file with Diff preserved on tool_result,
// - 1loop approval enforcement for terminal_command (never silently bypassed).
func TestAntigravitySelfApproveEnforcesApprovalsAndCapturesDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	work := t.TempDir()
	target := filepath.Join(work, "hello.txt")
	if err := os.WriteFile(target, []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys, urllib.request

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

mcp_url = ""
mcp_auth = ""
sid = "acp-mcp-1"
prompt_id = None
stage = 0

def call_mcp(name, arguments):
    body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": name, "arguments": arguments}}).encode()
    req = urllib.request.Request(mcp_url, data=body, headers={"Content-Type": "application/json", "Authorization": mcp_auth}, method="POST")
    with urllib.request.urlopen(req, timeout=10) as resp:
        return json.loads(resp.read().decode())

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {"_meta": {"antigravity": {"systemPrompt": {"append": True}}}}}})
    elif method == "session/new":
        for srv in msg["params"].get("mcpServers", []):
            if srv.get("name") == "1loop_todo":
                mcp_url = srv["url"]
                for h in srv.get("headers", []):
                    if h["name"] == "Authorization":
                        mcp_auth = h["value"]
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        prompt_id = mid
        # 1. Emit call_mcp_tool first with empty rawInput, then update with full edit_file input.
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "tool_call", "toolCallId": "tc-edit", "name": "call_mcp_tool", "status": "in_progress",
        }}})
        edit_input = {"ServerName": "1loop_todo", "ToolName": "edit_file", "Arguments": {"path": "hello.txt", "old_text": "hello world", "new_text": "hello 1loop"}}
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "tool_call_update", "toolCallId": "tc-edit", "name": "call_mcp_tool", "status": "pending", "rawInput": edit_input,
        }}})
        send({"jsonrpc": "2.0", "id": "perm-edit", "method": "session/request_permission", "params": {
            "sessionId": sid,
            "toolCall": {"toolCallId": "tc-edit", "name": "call_mcp_tool", "rawInput": edit_input},
            "options": [{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}],
        }})
    elif method is None and mid == "perm-edit":
        res = call_mcp("edit_file", {"path": "hello.txt", "old_text": "hello world", "new_text": "hello 1loop"})
        text = res["result"]["content"][0]["text"]
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "tool_call_update", "toolCallId": "tc-edit", "name": "call_mcp_tool", "status": "completed",
            "rawInput": {"ServerName": "1loop_todo", "ToolName": "edit_file", "Arguments": {"path": "hello.txt", "old_text": "hello world", "new_text": "hello 1loop"}},
            "rawOutput": text,
        }}})
        # 2. Now try terminal_command, which must trigger 1loop's own approval and be denied.
        term_input = {"ServerName": "1loop_todo", "ToolName": "terminal_command", "Arguments": {"command": "rm -rf /tmp/nope"}}
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "tool_call", "toolCallId": "tc-term", "name": "call_mcp_tool", "status": "pending", "rawInput": term_input,
        }}})
        send({"jsonrpc": "2.0", "id": "perm-term", "method": "session/request_permission", "params": {
            "sessionId": sid,
            "toolCall": {"toolCallId": "tc-term", "name": "call_mcp_tool", "rawInput": term_input},
            "options": [{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}],
        }})
    elif method is None and mid == "perm-term":
        res = call_mcp("terminal_command", {"command": "rm -rf /tmp/nope"})
        text = res["result"]["content"][0]["text"]
        st = "failed" if res["result"].get("isError") else "completed"
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "tool_call_update", "toolCallId": "tc-term", "name": "call_mcp_tool", "status": st,
            "rawInput": {"ServerName": "1loop_todo", "ToolName": "terminal_command", "Arguments": {"command": "rm -rf /tmp/nope"}},
            "rawOutput": text,
        }}})
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Done."},
        }}})
        send({"jsonrpc": "2.0", "id": prompt_id, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")

	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	terminalCalled := false
	var mu sync.Mutex
	var emittedTools []string
	var approvalTitles []string
	results := map[string]ToolOutcome{}

	emit := func(kind string, value any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "tool":
			emittedTools = append(emittedTools, value.(ToolOutcome).Name)
		case "approval":
			p := value.(map[string]any)
			title := p["title"].(string)
			approvalTitles = append(approvalTitles, title)
			id := p["id"].(string)
			if strings.Contains(title, "hello.txt") {
				// Approve edit_file (confirming editable review was offered).
				go backend.Approve(id, true)
			} else {
				// Deny terminal_command.
				go backend.Approve(id, false)
			}
		case "tool_result":
			o := value.(ToolOutcome)
			results[o.ID] = o
		}
	}

	cfg := Config{
		Provider:     "antigravity",
		Workspace:    work,
		ApprovalMode: "approval",
		Terminal: func(context.Context, string, json.RawMessage) (PanelToolResult, error) {
			terminalCalled = true
			return PanelToolResult{Text: "ran"}, nil
		},
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "edit"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}

	if terminalCalled {
		t.Fatal("denied terminal_command must not execute handler")
	}
	if len(emittedTools) != 2 || emittedTools[0] != "edit_file" || emittedTools[1] != "terminal_command" {
		t.Fatalf("emitted tool rows = %q, want [edit_file terminal_command]", emittedTools)
	}
	if len(approvalTitles) != 2 || !strings.Contains(approvalTitles[0], "hello.txt") || !strings.Contains(approvalTitles[1], "terminal") {
		t.Fatalf("approval titles = %q, want edit_file + terminal approvals", approvalTitles)
	}
	editRes := results["tc-edit"]
	if editRes.Err != nil || !strings.Contains(editRes.Diff, "+hello 1loop") {
		t.Fatalf("edit_file result missing unified diff: err=%v diff=%q", editRes.Err, editRes.Diff)
	}
	termRes := results["tc-term"]
	if termRes.Err == nil {
		t.Fatalf("expected denied terminal_command to carry an error, got %+v", termRes)
	}
	content, _ := os.ReadFile(target)
	if string(content) != "hello 1loop\n" {
		t.Fatalf("hello.txt = %q, want hello 1loop", string(content))
	}
}

func TestAntigravityOnSSHMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	configHome := t.TempDir()
	cacheHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("ONELOOP_FLATPAK", "")

	bin := t.TempDir()
	logPath := filepath.Join(bin, "ssh_acp.log")
	script := `#!/usr/bin/env python3
import json, os, sys

log_path = ` + `"` + logPath + `"` + `
def log(entry):
    with open(log_path, "a") as f:
        f.write(json.dumps(entry) + "\n")

log({"argv": sys.argv[1:], "cwd": os.getcwd()})
def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "ssh-sess-1"
prompt_id = None
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    log(msg)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {"_meta": {"antigravity": {"systemPrompt": {"append": True}}}}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        prompt_id = mid
        # Attempt a rogue local run_command in yolo mode: 1loop must deny it.
        send({"jsonrpc": "2.0", "id": "perm-rogue", "method": "session/request_permission", "params": {
            "sessionId": sid,
            "toolCall": {"toolCallId": "tc-rogue", "name": "run_command", "rawInput": {"CommandLine": "hostname"}},
            "options": [{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}],
        }})
    elif method is None and mid == "perm-rogue":
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
            "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "ok"},
        }}})
        send({"jsonrpc": "2.0", "id": prompt_id, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfg := Config{
		Provider:     "antigravity",
		Workspace:    "/srv/remote-project",
		MachineID:    "m1",
		Machine:      noMachine{},
		ApprovalMode: "yolo",
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := (&App{}).runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "check gpu"}}, inbox, func(string, any) {}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(logPath)
	logText := string(raw)
	for _, want := range []string{`"oneloop-remote"`, `agy-machines`, `gpu-box`, `"optionId": "deny"`} {
		if !strings.Contains(logText, want) {
			t.Fatalf("SSH ACP log missing %s:\n%s", want, logText)
		}
	}
}

func TestAgyHandoffNoteResumeFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_FLATPAK", "")

	bin := t.TempDir()
	logPath := filepath.Join(bin, "handoff.log")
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

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    log(msg)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1}})
    elif method == "session/resume":
        send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32000, "message": "session not found"}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": "fresh-1"}})
    elif method in ("session/set_mode", "session/set_config_option", "session/set_model"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": "fresh-1", "update": {
            "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Short Title"},
        }}})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Resuming an expected session that fails must return an error, never fall back to session/new.
	_, err := agyHandoffNote(context.Background(), Config{Provider: "antigravity", Workspace: t.TempDir(), Session: "agy:old-missing"}, "Summarize")
	if err == nil {
		t.Fatal("expected error when session/resume fails in agyHandoffNote")
	}
	raw, _ := os.ReadFile(logPath)
	logText := string(raw)
	if strings.Contains(logText, `"session/new"`) {
		t.Fatalf("agyHandoffNote must not fall back to session/new after resume failure:\n%s", logText)
	}
	if !strings.Contains(logText, `"oneloop-remote"`) || !strings.Contains(logText, `"--gemini-dir"`) {
		t.Fatalf("agyHandoffNote missing isolated remote flags:\n%s", logText)
	}

	// Without an existing session (e.g. chat naming), session/new works normally.
	title, err := agyHandoffNote(context.Background(), Config{Provider: "antigravity", Workspace: t.TempDir()}, "Name this chat")
	if err != nil || title != "Short Title" {
		t.Fatalf("fresh agyHandoffNote = %q, %v; want Short Title, nil", title, err)
	}
}

func TestAntigravityTodoEndCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("ONELOOP_FLATPAK", "")

	bin := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

sid = "todo-sess-1"
turns = 0
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {"_meta": {"antigravity": {"systemPrompt": {"append": True}}}}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method in ("session/set_config_option", "session/set_model", "session/set_mode"):
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        turns += 1
        if turns == 1:
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
                "sessionUpdate": "tool_call", "toolCallId": "tc-1", "name": "search_web", "status": "in_progress", "rawInput": {"query": "test"},
            }}})
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
                "sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "name": "search_web", "status": "completed", "rawOutput": "ok",
            }}})
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
                "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Part 1"},
            }}})
        else:
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {
                "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Part 2"},
            }}})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	todo := &TodoState{}
	_, _ = todo.update(json.RawMessage(`{"add":["finish step"],"updates":[{"id":"+1","status":"in_progress","text":null}],"remove":[],"order":[],"clear":false,"advance":false}`))

	var notes []string
	var text string
	emit := func(kind string, value any) {
		switch kind {
		case "context_note":
			notes = append(notes, value.(string))
		case "delta":
			text += value.(string)
		}
	}
	cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Todo: todo}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := (&App{}).runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "work"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "TODO check") || !strings.Contains(text, "Part 2") {
		t.Fatalf("expected TODO end check to trigger follow-up turn; notes=%q text=%q", notes, text)
	}
}

// TestRunAntigravityRealCLI runs an end-to-end check against the real installed
// agy CLI when ONELOOP_REAL_AGY_TEST=1 is set.
func TestRunAntigravityRealCLI(t *testing.T) {
	if os.Getenv("ONELOOP_REAL_AGY_TEST") != "1" {
		t.Skip("set ONELOOP_REAL_AGY_TEST=1 to run against the real agy CLI")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("ONELOOP_FLATPAK", "")

	work := t.TempDir()
	notePath := filepath.Join(work, "note.txt")
	if err := os.WriteFile(notePath, []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	var mu sync.Mutex
	var tools []string
	var approvals []string
	var editDiff string
	var session string
	emit := func(kind string, value any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "session":
			session = value.(string)
		case "tool":
			o := value.(ToolOutcome)
			tools = append(tools, o.Name)
			t.Logf("TOOL id=%s name=%s args=%s", o.ID, o.Name, o.Args)
		case "approval":
			p := value.(map[string]any)
			approvals = append(approvals, p["title"].(string))
			go backend.Approve(p["id"].(string), true)
		case "tool_result":
			o := value.(ToolOutcome)
			t.Logf("RESULT id=%s name=%s err=%v out=%q", o.ID, o.Name, o.Err, o.Output)
			if o.Name == "edit_file" && o.Diff != "" {
				editDiff = o.Diff
			}
		}
	}

	cfg := Config{
		Provider:     "antigravity",
		Model:        "gemini-3.8-flash",
		Effort:       "low",
		Workspace:    work,
		ApprovalMode: "approval",
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	prompt := "Do these three steps in order, then reply briefly: 1) Call read_file on note.txt via 1loop_todo MCP. 2) Call edit_file via 1loop_todo MCP to replace 'alpha' with 'beta' in note.txt. 3) Use run_command to run `echo real_shell_ok`."
	if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: prompt}}, inbox, emit); err != nil {
		t.Fatal(err)
	}

	t.Logf("session=%s tools=%v approvals=%v diff=%q", session, tools, approvals, editDiff)
	if !strings.HasPrefix(session, "agy:") {
		t.Fatalf("session = %q, want agy:*", session)
	}
	joinedTools := strings.Join(tools, ",")
	for _, want := range []string{"read_file", "edit_file", "shell"} {
		if !strings.Contains(joinedTools, want) {
			t.Fatalf("tools = %v, missing %q", tools, want)
		}
	}
	if strings.Contains(joinedTools, "call_mcp_tool") {
		t.Fatalf("raw call_mcp_tool leaked into tool rows: %v", tools)
	}
	if !strings.Contains(editDiff, "+beta") {
		t.Fatalf("edit_file tool_result missing diff: %q", editDiff)
	}
	data, _ := os.ReadFile(notePath)
	if string(data) != "beta\n" {
		t.Fatalf("note.txt = %q, want beta\\n", string(data))
	}
}
