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

// Claude Code's artifacts stay off in every session 1loop starts, whatever
// the user's environment says, and the chat's context usage names Claude
// Code's own tools, the MCP ones apart (#808).
func TestClaudeArtifactOffAndOwnToolsListed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	body := `#!/bin/sh
printf '%s\n' "$*" > "` + dir + `/args"
env > "` + dir + `/env"
while IFS= read -r line; do
  case "$line" in
  *'"get_context_usage"'*)
    printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"1loop-context","response":{"totalTokens":9000,"maxTokens":200000,"categories":[{"id":"system_tools","name":"System tools","tokens":7000,"kind":"used"}]}}}' ;;
  *'"type":"user"'*)
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s1","apiKeySource":"none","tools":["Read","Bash","mcp__1loop_todo__update_todo","Edit"]}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m","model":"x","content":[{"type":"text","text":"hi"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"hi","session_id":"s1"}' ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("CLAUDE_CODE_DISABLE_ARTIFACT", "0") // the user's own setting does not turn them back on

	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "sonnet", Workspace: t.TempDir(), ContextKey: "chat-artifact"}
	t.Cleanup(func() { DropClaudeProcess("chat-artifact") })
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	var usage *ContextUsage
	err := (&App{}).runClaudeCode(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, inbox, func(kind string, value any) {
		if got, ok := value.(ContextUsage); ok && kind == "context_usage" {
			usage = &got
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(args), "Artifact,ArtifactComments,ArtifactData") {
		t.Errorf("Artifact tools not disallowed: %s", args)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	var off []string
	for _, line := range strings.Split(string(env), "\n") {
		if strings.HasPrefix(line, "CLAUDE_CODE_DISABLE_ARTIFACT=") {
			off = append(off, line)
		}
	}
	if !slices.Equal(off, []string{"CLAUDE_CODE_DISABLE_ARTIFACT=1"}) {
		t.Errorf("artifact variables %q, want only CLAUDE_CODE_DISABLE_ARTIFACT=1", off)
	}

	if usage == nil {
		t.Fatal("no context usage")
	}
	if want := []string{"Bash", "Edit", "Read"}; !slices.Equal(usage.ClaudeTools, want) {
		t.Errorf("Claude Code tools %q, want %q", usage.ClaudeTools, want)
	}
	if summary := usage.Summary(); !slices.Equal(summary.ClaudeTools, usage.ClaudeTools) {
		t.Errorf("the summary every update carries lost the tools: %q", summary.ClaudeTools)
	}
}
