package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseAgyModels(t *testing.T) {
	output := "Fetching available models...\n" +
		"gemini-4-argon-medium\tGemini 4 Argon (Medium)\n" +
		"gemini-4-argon-high\tGemini 4 Argon (High)\n" +
		"gemini-4-argon-low\tGemini 4 Argon (Low)\n" +
		"gpt-oss-120b-medium\tGPT-OSS 120B (Medium)\n" +
		"plain-model\tPlain\n"
	got := parseAgyModels(output)
	want := []agyModel{
		{ID: "gemini-4-argon", Name: "Gemini 4 Argon", Efforts: []string{"low", "medium", "high"}},
		{ID: "gpt-oss-120b", Name: "GPT-OSS 120B", Efforts: []string{"medium"}},
		{ID: "plain-model", Name: "Plain"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAgyModels:\n got %+v\nwant %+v", got, want)
	}
}

func TestAgyTool(t *testing.T) {
	input := []byte(`{"CommandLine":"echo hi > c.txt && cat c.txt"}`)
	tool, args := agyTool("/work", "run_command", input)
	if tool != "shell" || !strings.Contains(args, "cat c.txt") {
		t.Fatalf("run_command: %s %s", tool, args)
	}
	tool, args = agyTool("/work", "write_file", []byte(`{"Path":"/work/src/a.go"}`))
	if tool != "edit_file" || !strings.Contains(args, `"path":"src/a.go"`) {
		t.Fatalf("write_file: %s %s", tool, args)
	}
	tool, args = agyTool("/work", "search_web", []byte(`{"query":"golang"}`))
	if tool != "WebSearch" || !strings.Contains(args, `"query":"golang"`) {
		t.Fatalf("search_web: %s %s", tool, args)
	}
	tool, args = agyTool("/work", "manage_task", []byte(`{"Action":"status","TaskId":"t-1"}`))
	if tool != "background_task" || !strings.Contains(args, `"action":"output"`) || !strings.Contains(args, `"id":"t-1"`) {
		t.Fatalf("manage_task status: %s %s", tool, args)
	}
	tool, args = agyTool("/work", "manage_task", []byte(`{"Action":"kill","TaskId":"t-2"}`))
	if tool != "background_task" || !strings.Contains(args, `"action":"stop"`) || !strings.Contains(args, `"id":"t-2"`) {
		t.Fatalf("manage_task kill: %s %s", tool, args)
	}
	// call_mcp_tool unwrapping: object Arguments and JSON-string Arguments.
	tool, args = agyTool("/work", "call_mcp_tool", []byte(`{"ServerName":"1loop_todo","ToolName":"read_file","Arguments":{"path":"main.go"}}`))
	if tool != "read_file" || args != `{"path":"main.go"}` {
		t.Fatalf("call_mcp_tool object: %s %s", tool, args)
	}
	tool, args = agyTool("/work", "call_mcp_tool", []byte(`{"serverName":"1loop_todo","toolName":"edit_file","arguments":"{\"path\":\"a.go\"}"}`))
	if tool != "edit_file" || args != `{"path":"a.go"}` {
		t.Fatalf("call_mcp_tool string args: %s %s", tool, args)
	}
	// Another MCP server must not unwrap into a native 1loop tool.
	tool, _ = agyTool("/work", "call_mcp_tool", []byte(`{"ServerName":"other","ToolName":"read_file","Arguments":{}}`))
	if tool != "call_mcp_tool" {
		t.Fatalf("other MCP server unwrapped to %q, want call_mcp_tool", tool)
	}
}

func TestHarnessSession(t *testing.T) {
	claude := Config{Provider: "claudecode", Session: "agy:abc"}
	if HarnessSession(claude) != "" {
		t.Fatal("Claude Code must not resume an Antigravity conversation")
	}
	if HarnessSession(Config{Provider: "antigravity", Session: "agy:abc"}) != "abc" {
		t.Fatal("Antigravity conversation not found")
	}
	if HarnessSession(Config{Provider: "antigravity", Session: "0b1c-claude"}) != "" {
		t.Fatal("Antigravity must not resume a Claude Code session")
	}
}

func TestAgyIsolatedArgsAndProfiles(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")

	if got := agyProfile(Config{Workspace: "/work"}); got != agyProfileLocal {
		t.Fatalf("local workspace profile = %q, want %q", got, agyProfileLocal)
	}
	if got := agyProfile(Config{}); got != agyProfileLocal {
		t.Fatalf("no-workspace profile = %q, want %q (matches Claude Code)", got, agyProfileLocal)
	}
	if got := agyProfile(Config{MachineID: "m1", Machine: noMachine{}}); got != agyProfileRemote {
		t.Fatalf("ssh profile = %q, want %q", got, agyProfileRemote)
	}
	if got := agyProfile(Config{Assistant: &AssistantTools{Prompt: "Loopy"}}); got != agyProfileRemote {
		t.Fatalf("assistant profile = %q, want %q", got, agyProfileRemote)
	}
	if got := agyProfile(Config{ToolAllowed: func(name string) bool { return name != "shell" }}); got != agyProfileRemote {
		t.Fatalf("shell-disabled profile = %q, want %q", got, agyProfileRemote)
	}

	args, err := agyIsolatedArgs(agyProfileLocal)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(configHome, "1loop", "antigravity")
	want := []string{
		"--process-per-session",
		"--include-default-customizations=false",
		"--gemini-dir", wantDir,
		"--agent", agyProfileLocal,
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("isolated args = %q, want %q", args, want)
	}
	for _, flag := range args {
		if flag == "--dangerously-skip-permissions" {
			t.Fatal("isolated args must never include --dangerously-skip-permissions")
		}
	}
	for filename, expected := range agyProfileFiles {
		data, err := os.ReadFile(filepath.Join(wantDir, "config", "agents", filename))
		if err != nil {
			t.Fatalf("missing profile file %s: %v", filename, err)
		}
		if string(data) != expected {
			t.Fatalf("profile %s = %q, want %q", filename, string(data), expected)
		}
	}
	// Second call must be idempotent.
	if _, err := agyIsolatedArgs(agyProfileRemote); err != nil {
		t.Fatalf("second agyIsolatedArgs failed: %v", err)
	}
}

func TestParseAgyUsage(t *testing.T) {
	out := []byte(`{"conversation_id":"","status":"SUCCESS","num_turns":0,"command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.75,"reset_time":"2026-11-09T15:53:11Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":1,"reset_time":"2026-11-03T13:21:55Z"}]},
		{"name":"Claude and GPT models","buckets":[{"id":"3p-5h","window":"5h","remaining_fraction":0.25,"reset_time":"2026-11-03T14:15:57Z"}]},
		{"name":"Gemini 4 Argon","buckets":[{"id":"argon","window":"weekly"}]}]}}}`)
	limits, err := parseAgyUsage(out)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, window := range limits.Windows {
		got = append(got, fmt.Sprintf("%s %.0f%% %s", window.Label, window.Remaining(), window.ResetAt.Format(time.RFC3339)))
	}
	want := []string{
		"Gemini · 5h 100% 2026-11-03T13:21:55Z",
		"Gemini · 7d 75% 2026-11-09T15:53:11Z",
		"Claude/GPT · 5h 25% 2026-11-03T14:15:57Z",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("windows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := parseAgyUsage([]byte(`{"command":{"name":"help"}}`)); err == nil {
		t.Fatal("an answer other than /usage was accepted")
	}
}

// An exhausted model group makes only its own models unavailable as handoff
// summarizers, not the rest of the account (Codex review on #144).
func TestAgyLimitsPerModelGroup(t *testing.T) {
	reset := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	out := []byte(`{"command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0,"reset_time":"` + reset + `"}]},
		{"name":"Claude and GPT models","buckets":[{"window":"5h","remaining_fraction":1,"reset_time":"` + reset + `"}]},
		{"name":"Gemini 4 Argon","buckets":[{"window":"weekly","remaining_fraction":0.5,"reset_time":"` + reset + `"}]}]}}}`)
	limits, err := parseAgyUsage(out)
	if err != nil {
		t.Fatal(err)
	}
	for model, unavailable := range map[string]bool{
		"gemini-3.8-flash":  true,  // its group (Gemini) is exhausted
		"claude-sonnet-5-5": false, // Claude/GPT still has quota
		"gpt-6.1":           false,
		"gemini-4-argon":    false, // a named group of its own, not the family's
		"some-other-model":  true,  // no group names it: every one counts
	} {
		if got := HandoffAvailability("", limits, model) != ""; got != unavailable {
			t.Errorf("%s: unavailable = %v, want %v", model, got, unavailable)
		}
	}
	// A limit without group (other providers) still applies to every model.
	account := AccountLimits{Windows: []AccountLimitWindow{{Label: "5h", used: 100}}}
	if HandoffAvailability("", account, "claude-sonnet-5-5") == "" {
		t.Error("an account-wide exhausted limit was ignored")
	}
}
