// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestClaudeCommandPhoneToolsNoDuplicate(t *testing.T) {
	keptClaude(t)
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "/bin/true")

	// Normal coding chat on the phone: gets WebSearch, ToolSearch (without it,
	// every MCP tool's schema is in every request) and --disable-slash-commands.
	cmd, err := claudeCommand(context.Background(), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if countFlag(cmd.Args, "--tools") != 1 || !hasFlagPair(cmd.Args, "--tools", "WebSearch,ToolSearch") {
		t.Fatalf("coding chat on phone should get one --tools WebSearch,ToolSearch, got %q", cmd.Args)
	}
	if !slices.Contains(cmd.Args, "--disable-slash-commands") {
		t.Fatalf("coding chat on phone should get --disable-slash-commands, got %q", cmd.Args)
	}

	// Assistant session (Loopy) on the phone: passes --tools WebSearch once, not duplicated.
	cmd, err = claudeCommand(context.Background(), "", t.TempDir(), "--tools", "WebSearch")
	if err != nil {
		t.Fatal(err)
	}
	if countFlag(cmd.Args, "--tools") != 1 || !hasFlagPair(cmd.Args, "--tools", "WebSearch") {
		t.Fatalf("assistant session should have one --tools WebSearch, got %q", cmd.Args)
	}
	if !slices.Contains(cmd.Args, "--disable-slash-commands") {
		t.Fatalf("assistant session on phone should still get --disable-slash-commands, got %q", cmd.Args)
	}
}

func TestClaudeWebSearchAutoApprovedForAssistant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	body := `#!/bin/sh
printf '%s\n' "$@" > "` + dir + `/argv.txt"
while IFS= read -r line; do
  case "$line" in
  *'"type":"user"'*)
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s1","apiKeySource":"none"}'
    printf '%s\n' '{"type":"control_request","request_id":"p1","request":{"subtype":"can_use_tool","tool_name":"WebSearch","input":{"query":"paris weather"}}}'
    ;;
  *'"request_id":"p1"'*)
    printf '%s\n' "$line" > "` + dir + `/resp.json"
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"text","text":"12C in Paris"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"12C in Paris","session_id":"s1"}'
    ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "/bin/true")

	var approvals int
	cfg := Config{
		Provider:     "claudecode",
		ConnectionID: "claude",
		Model:        "default",
		Workspace:    t.TempDir(),
		ContextKey:   "loopy-websearch-test",
		Assistant:    &AssistantTools{Prompt: "You are Loopy."},
	}
	t.Cleanup(func() { DropClaudeProcess(cfg.ContextKey) })
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	err := (&App{}).runClaudeCode(context.Background(), cfg, []Message{{Role: "user", Content: "weather?"}}, inbox, func(kind string, _ any) {
		if kind == "approval" {
			approvals++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if approvals != 0 {
		t.Fatalf("WebSearch raised %d approval event(s), want 0", approvals)
	}
	resp, err := os.ReadFile(filepath.Join(dir, "resp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resp), `"behavior":"allow"`) {
		t.Fatalf("expected WebSearch to be auto-allowed, got %s", resp)
	}
	argv, err := os.ReadFile(filepath.Join(dir, "argv.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), "--tools\nWebSearch\n") {
		t.Fatalf("expected --tools WebSearch in argv, got %q", argv)
	}
}

func hasFlagPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func countFlag(args []string, flag string) int {
	n := 0
	for _, a := range args {
		if a == flag {
			n++
		}
	}
	return n
}
