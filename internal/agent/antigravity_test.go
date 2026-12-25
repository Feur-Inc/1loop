package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"1loop/internal/usage"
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

func TestEnsureAgyAppDataLinksHostAuthDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks require elevated privileges on Windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := filepath.Join(home, ".gemini", "antigravity-cli")

	// Without ~/.gemini/antigravity-cli, ensureAgyProfiles still succeeds,
	// writes .migrated, and creates no broken symlink.
	geminiMissingSrc := filepath.Join(t.TempDir(), "antigravity")
	if err := ensureAgyProfiles(geminiMissingSrc); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(geminiMissingSrc, "config", ".migrated")); err != nil {
		t.Fatalf("missing .migrated marker: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(geminiMissingSrc, "antigravity-cli")); !os.IsNotExist(err) {
		t.Fatalf("expected no antigravity-cli entry when source does not exist, got err=%v", err)
	}

	// Create ~/.gemini/antigravity-cli as if the user signed in via `agy`.
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}

	// Fresh isolated dir gets symlinked to ~/.gemini/antigravity-cli.
	fresh := filepath.Join(t.TempDir(), "antigravity")
	if err := ensureAgyProfiles(fresh); err != nil {
		t.Fatal(err)
	}
	gotTarget, err := os.Readlink(filepath.Join(fresh, "antigravity-cli"))
	if err != nil {
		t.Fatalf("expected antigravity-cli symlink: %v", err)
	}
	if gotTarget != src {
		t.Fatalf("symlink target = %q, want %q", gotTarget, src)
	}

	// Upgrade path: an empty antigravity-cli dir left behind by failed headless
	// auth is replaced with the symlink.
	stale := filepath.Join(t.TempDir(), "antigravity")
	staleApp := filepath.Join(stale, "antigravity-cli")
	for _, sub := range []string{"conversations", "brain", "log"} {
		if err := os.MkdirAll(filepath.Join(staleApp, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(staleApp, "installation_id"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureAgyProfiles(stale); err != nil {
		t.Fatal(err)
	}
	gotTarget, err = os.Readlink(filepath.Join(stale, "antigravity-cli"))
	if err != nil || gotTarget != src {
		t.Fatalf("stale empty dir not replaced with symlink: target=%q err=%v", gotTarget, err)
	}

	// Non-empty dir with saved conversations is preserved untouched.
	withConv := filepath.Join(t.TempDir(), "antigravity")
	convFile := filepath.Join(withConv, "antigravity-cli", "conversations", "sess-1.pb")
	if err := os.MkdirAll(filepath.Dir(convFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(convFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureAgyProfiles(withConv); err != nil {
		t.Fatal(err)
	}
	if linfo, err := os.Lstat(filepath.Join(withConv, "antigravity-cli")); err != nil || linfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("non-empty dir with conversations should not be replaced: err=%v mode=%v", err, linfo)
	}
	if _, err := os.Stat(convFile); err != nil {
		t.Fatalf("conversation file was lost: %v", err)
	}

	// Non-empty dir with its own token is also preserved untouched.
	withToken := filepath.Join(t.TempDir(), "antigravity")
	tokenFile := filepath.Join(withToken, "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(tokenFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenFile, []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureAgyProfiles(withToken); err != nil {
		t.Fatal(err)
	}
	if linfo, err := os.Lstat(filepath.Join(withToken, "antigravity-cli")); err != nil || linfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("dir with own token should not be replaced: err=%v mode=%v", err, linfo)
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

func resetAgyLimitsCache(t *testing.T) {
	t.Helper()
	clear := func() {
		agyLimitsCache.Lock()
		agyLimitsCache.at = time.Time{}
		agyLimitsCache.limits = AccountLimits{}
		agyLimitsCache.err = nil
		agyLimitsCache.inflight = nil
		agyLimitsCache.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

func installFakeAgy(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake agy test runs on Unix")
	}
	dir := t.TempDir()
	agyPath := filepath.Join(dir, "agy")
	if err := os.WriteFile(agyPath, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	return dir
}

func TestAgyProcessDisablesAutoUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake agy test runs on Unix")
	}
	installFakeAgy(t, "exit 0\n")

	t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "")
	os.Unsetenv("AGY_CLI_DISABLE_AUTO_UPDATE")
	cmd, err := agyProcess(context.Background(), t.TempDir(), "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	foundDefault := false
	for _, pair := range cmd.Env {
		if pair == "AGY_CLI_DISABLE_AUTO_UPDATE=1" {
			foundDefault = true
			break
		}
	}
	if !foundDefault {
		t.Fatalf("expected AGY_CLI_DISABLE_AUTO_UPDATE=1 in default env, got %v", cmd.Env)
	}

	// Explicit user override must be preserved, not overwritten.
	t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "0")
	cmd, err = agyProcess(context.Background(), t.TempDir(), "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var gotVals []string
	for _, pair := range cmd.Env {
		if v, ok := strings.CutPrefix(pair, "AGY_CLI_DISABLE_AUTO_UPDATE="); ok {
			gotVals = append(gotVals, v)
		}
	}
	if !reflect.DeepEqual(gotVals, []string{"0"}) {
		t.Fatalf("explicit AGY_CLI_DISABLE_AUTO_UPDATE override = %v, want [0]", gotVals)
	}
}

func TestAgyLimitsUsageCommandFallbackAndAntiSpam(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	validJSON := fmt.Sprintf(`{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.4,"reset_time":"%s"},{"window":"5h","remaining_fraction":0.8,"reset_time":"%s"}]}]}}}`, reset, reset)

	t.Run("prefers agy usage --json and caches for anti-spam TTL", func(t *testing.T) {
		resetAgyLimitsCache(t)
		t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "")
		os.Unsetenv("AGY_CLI_DISABLE_AUTO_UPDATE")
		logPath := filepath.Join(t.TempDir(), "calls.log")
		installFakeAgy(t, fmt.Sprintf(`
printf '%%s|%%s\n' "$*" "$AGY_CLI_DISABLE_AUTO_UPDATE" >> %q
if [ "$1" = "usage" ] && [ "$2" = "--json" ]; then
  printf '%%s\n' '%s'
  exit 0
fi
exit 1
`, logPath, validJSON))

		first, err := agyLimits(context.Background())
		if err != nil {
			t.Fatalf("first agyLimits: %v", err)
		}
		if len(first.Windows) != 2 || first.Checked.IsZero() {
			t.Fatalf("unexpected first limits: %+v", first)
		}
		// Second immediate call must hit the anti-spam cache without running agy again.
		second, err := agyLimits(context.Background())
		if err != nil {
			t.Fatalf("second agyLimits: %v", err)
		}
		if !second.Checked.Equal(first.Checked) {
			t.Fatalf("cached Checked = %v, want %v", second.Checked, first.Checked)
		}

		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != 1 || lines[0] != "usage --json|1" {
			t.Fatalf("calls = %q, want single `usage --json|1`", lines)
		}
	})

	t.Run("falls back to -p=/usage on older agy without usage subcommand", func(t *testing.T) {
		resetAgyLimitsCache(t)
		logPath := filepath.Join(t.TempDir(), "calls.log")
		installFakeAgy(t, fmt.Sprintf(`
printf '%%s\n' "$*" >> %q
if [ "$1" = "usage" ]; then
  echo 'Error: unexpected argument "usage".' >&2
  exit 2
fi
if [ "$1" = "--output-format" ] && [ "$2" = "json" ] && [ "$3" = "-p=/usage" ]; then
  printf '%%s\n' '%s'
  exit 0
fi
exit 1
`, logPath, validJSON))

		limits, err := agyLimits(context.Background())
		if err != nil {
			t.Fatalf("fallback agyLimits: %v", err)
		}
		if len(limits.Windows) != 2 {
			t.Fatalf("unexpected fallback limits: %+v", limits)
		}
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		want := []string{"usage --json", "--output-format json -p=/usage"}
		if !reflect.DeepEqual(lines, want) {
			t.Fatalf("calls = %q, want %q", lines, want)
		}
	})

	t.Run("does not fall back on runtime or auth error", func(t *testing.T) {
		resetAgyLimitsCache(t)
		logPath := filepath.Join(t.TempDir(), "calls.log")
		installFakeAgy(t, fmt.Sprintf(`
printf '%%s\n' "$*" >> %q
echo 'authentication required' >&2
exit 1
`, logPath))

		if _, err := agyLimits(context.Background()); err == nil {
			t.Fatal("expected error from failing agy usage")
		}
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != 1 || lines[0] != "usage --json" {
			t.Fatalf("calls = %q, want single `usage --json` without fallback", lines)
		}
	})
}

func TestNoteLimitsAntigravityMinInterval(t *testing.T) {
	if got := TurnLimitsInterval("antigravity"); got != 5*time.Minute {
		t.Fatalf("TurnLimitsInterval(antigravity) = %v, want 5m", got)
	}
	if got := TurnLimitsInterval("claudecode"); got != 10*time.Minute {
		t.Fatalf("TurnLimitsInterval(claudecode) = %v, want 10m", got)
	}

	resetAgyLimitsCache(t)
	reset := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	validJSON := fmt.Sprintf(`{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.8,"reset_time":"%s"}]}]}}}`, reset)
	logPath := filepath.Join(t.TempDir(), "calls.log")
	installFakeAgy(t, fmt.Sprintf(`
printf '%%s\n' "$*" >> %q
printf '%%s\n' '%s'
`, logPath, validJSON))

	ledger := usage.Open(filepath.Join(t.TempDir(), "usage.jsonl"))
	conn := Connection{ID: "agy-1", Provider: "antigravity", Enabled: true}
	now := time.Now()
	ledger.NoteLimits(conn.ID, []usage.LimitWindow{{Label: "Gemini · 5h", Left: 90, Reset: now.Add(time.Hour)}}, now.Add(-3*time.Minute))

	// Even when caller asks for 2 minutes (e.g. Usage page), Antigravity is
	// clamped to 5 minutes so a 3-minute-old reading is not re-probed.
	if _, ok := (&App{}).NoteLimits(context.Background(), conn, "", ledger, 2*time.Minute); ok {
		t.Fatal("expected Antigravity NoteLimits to skip 3-minute-old reading")
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatal("agy should not have been executed within the 5-minute floor")
	}

	// Once older than 5 minutes, NoteLimits reads fresh limits.
	ledgerOld := usage.Open(filepath.Join(t.TempDir(), "usage-old.jsonl"))
	ledgerOld.NoteLimits(conn.ID, []usage.LimitWindow{{Label: "Gemini · 5h", Left: 90, Reset: now.Add(time.Hour)}}, now.Add(-6*time.Minute))
	if limits, ok := (&App{}).NoteLimits(context.Background(), conn, "", ledgerOld, 2*time.Minute); !ok || len(limits.Windows) != 1 {
		t.Fatalf("expected Antigravity NoteLimits to refresh after 6 minutes, got ok=%v limits=%+v", ok, limits)
	}
}

// A failed agy says why, not the step it had reached.
func TestAgyModelsFailureSaysWhy(t *testing.T) {
	for script, want := range map[string]string{
		"echo 'Fetching available models...' >&2; echo 'Error: Please sign in to view available models.' >&2; exit 1": "Antigravity CLI: Please sign in to view available models.",
		"echo 'Fetching available models...' >&2; echo 'no network' >&2; exit 1":                                      "Antigravity CLI: no network",
		"echo 'Fetching available models...' >&2; exit 1":                                                             "Antigravity CLI: no answer, try again",
	} {
		installFakeAgy(t, script)
		if _, err := agyModels(context.Background()); err == nil || err.Error() != want {
			t.Errorf("%s\n got %v\nwant %s", script, err, want)
		}
	}
}
