// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeAgyQuota is an agy at its usage limit, as agy 1.6.7 answers: a warning
// sent as the model's text, then a normal end of turn. The file it returns
// lifts the limit once it exists; prompts logs what each prompt asked.
func fakeAgyQuota(t *testing.T, warning string) (lift, prompts string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	bin := t.TempDir()
	lift, prompts = filepath.Join(bin, "lifted"), filepath.Join(bin, "prompts.log")
	script := `#!/usr/bin/env python3
import json, os, sys

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

def tool(update):
    send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": "s1", "update": update}})

def say(text):
    tool({"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": text}})

for line in sys.stdin:
    if not line.strip():
        continue
    msg = json.loads(line)
    method, mid = msg.get("method"), msg.get("id")
    if mid is None:
        continue
    result = {}
    if method == "initialize":
        result = {"protocolVersion": 1, "agentCapabilities": {"_meta": {"antigravity": {"systemPrompt": {"append": True}}}}}
    elif method in ("session/new", "session/resume"):
        result = {"sessionId": "s1"}
    elif method == "session/prompt":
        with open(` + "\"" + prompts + "\"" + `, "a") as f:
            f.write(json.dumps(msg["params"]["prompt"]) + "\n")
        if os.path.exists(` + "\"" + lift + "\"" + `):
            say("All done.")
        else:
            say("Half of it. ")
            tool({"sessionUpdate": "tool_call", "toolCallId": "t1", "name": "run_command", "status": "in_progress", "rawInput": {"CommandLine": "make"}})
            say(` + "\"" + warning + "\"" + `)
            tool({"sessionUpdate": "tool_call_update", "toolCallId": "t1", "name": "run_command", "status": "completed", "rawOutput": {"output": "ok", "exit_code": 0}})
        result = {"stopReason": "end_turn"}
    send({"jsonrpc": "2.0", "id": mid, "result": result})
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return lift, prompts
}

// Antigravity's usage limit is waited out as any other one, though agy says
// it as an answer: the chat stopped there, "Continue after a usage limit" on.
func TestAntigravityQuotaIsWaitedOut(t *testing.T) {
	lift, prompts := fakeAgyQuota(t, `\n\u26a0 Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 1s.\n`)
	todo := &TodoState{}
	if _, err := todo.update([]byte(`{"add":["Ship it"],"updates":[],"remove":[],"order":[],"clear":false,"advance":false}`)); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir(), Todo: todo,
		AutoResume: &AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "wait"}}}}
	var shown strings.Builder
	var waits []ChatItem
	var history []Message
	emit := func(kind string, value any) {
		switch kind {
		case "delta":
			shown.WriteString(value.(string))
		case "wait_note":
			waits = append(waits, value.(ChatItem))
			_ = os.WriteFile(lift, nil, 0o600)
		case "history":
			history = value.([]Message)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := (&App{}).runWithResume(ctx, cfg, []Message{{Role: "user", Content: "go"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 1 || time.Until(time.UnixMilli(waits[0].Until)) > 3*time.Second {
		t.Fatalf("waits: %+v", waits)
	}
	if text := shown.String(); !strings.HasPrefix(text, "Half of it. All done.") {
		t.Errorf("the chat shows %q", text)
	}
	kept := ""
	for _, message := range history {
		kept += message.Role + ": " + message.Content + "\n"
	}
	if strings.Contains(kept, "quota") || !strings.Contains(kept, "Half of it.") || !strings.Contains(kept, "All done.") {
		t.Errorf("the conversation keeps:\n%s", kept)
	}
	asked, _ := os.ReadFile(prompts)
	if lines := strings.Split(string(asked), "\n"); len(lines) < 2 || !strings.Contains(lines[1], "Continue the interrupted user request") {
		t.Errorf("after the limit, agy was asked:\n%s", asked)
	}
}

// With nothing to go on with, the limit is an error, with its reset, and not
// an answer. A refusal of another kind stays as agy says it.
func TestAntigravityQuotaIsAnError(t *testing.T) {
	run := func(warning string) (string, error) {
		fakeAgyQuota(t, warning)
		var shown strings.Builder
		cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir()}
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		err := (&App{}).runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "go"}}, inbox, func(kind string, value any) {
			if kind == "delta" {
				shown.WriteString(value.(string))
			}
		})
		return shown.String(), err
	}
	shown, err := run(`\n\u26a0 Third-party quota reached. Resets in 119h3m2s.\n`)
	var limit *RateLimitError
	if !errors.As(err, &limit) || limit.Error() != "Third-party quota reached. Resets in 119h3m2s." || shown != "Half of it. " {
		t.Fatalf("err %v, shown %q", err, shown)
	}
	if left := time.Until(limit.Reset); left < 119*time.Hour || left > 119*time.Hour+4*time.Minute {
		t.Errorf("resets in %v", left)
	}
	if shown, err = run(`\n\u26a0 Request contains an invalid argument.\n`); err != nil || !strings.Contains(shown, "invalid argument") {
		t.Errorf("another refusal: err %v, shown %q", err, shown)
	}
}

// A summary or a chat's name is never agy's refusal.
func TestAntigravityQuotaIsNoSummary(t *testing.T) {
	fakeAgyQuota(t, `\n\u26a0 You have exhausted your quota on this model.\n`)
	note, err := agyHandoffNote(context.Background(), Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir()}, "Sum it up")
	if err == nil || !strings.Contains(err.Error(), "exhausted your quota") {
		t.Errorf("note %q, err %v", note, err)
	}
}

// What agy 1.6.7 sends when Google refuses a request.
func TestAgyLimitWarning(t *testing.T) {
	for _, c := range []struct {
		text  string
		limit bool
		reset time.Duration // 0: not said
	}{
		{"\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 2h36m46s.\n", true, 2*time.Hour + 36*time.Minute + 47*time.Second},
		{"\n⚠ Third-party quota reached. Resets in 4d 3h.\n", true, 99*time.Hour + time.Second},
		{"\n⚠ You have exhausted your quota on this model.\n", true, 0},
		{"\n⚠ Our servers are experiencing high traffic right now, please try again in a minute. (RESOURCE_EXHAUSTED (code 429): Resource has been exhausted (e.g. check quota).)\n", true, time.Minute},
		{"\n⚠ Our servers are experiencing high traffic right now, please try again in a minute. (UNAVAILABLE (code 503): The model is overloaded. Please try again later.)\n", false, 0},
		{"\n⚠ Request contains an invalid argument.\n", false, 0},
		{"⚠ Individual quota reached. Resets in 2h.", false, 0}, // the model's own words
		{"The app says: Individual quota reached.\n", false, 0},
	} {
		message, limit := agyLimitWarning(c.text)
		if limit != c.limit || limit && message != strings.Trim(c.text, "\n⚠ ") {
			t.Errorf("%q: %q, %v", c.text, message, limit)
			continue
		}
		if !limit {
			continue
		}
		reset, _ := agyRateLimit(message)
		if c.reset == 0 {
			if !reset.IsZero() {
				t.Errorf("%q: resets at %v", c.text, reset)
			}
		} else if left := time.Until(reset); left > c.reset || left < c.reset-5*time.Second {
			t.Errorf("%q: resets in %v, want %v", c.text, left, c.reset)
		}
	}
}
