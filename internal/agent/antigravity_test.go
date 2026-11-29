package agent

import (
	"fmt"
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

func TestAgyACPArgs(t *testing.T) {
	if args := agyACPArgs(Config{}, false); len(args) != 0 {
		t.Fatalf("default args = %q, want empty", args)
	}
	want := []string{"--dangerously-skip-permissions", "--process-per-session"}
	if got := agyACPArgs(Config{ApprovalMode: "yolo"}, true); !reflect.DeepEqual(got, want) {
		t.Fatalf("yolo+mcp args = %q, want %q", got, want)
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
