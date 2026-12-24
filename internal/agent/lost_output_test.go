// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var noInbox = Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}

func streamServer(t *testing.T, chunks ...string) Config {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	return Config{Provider: "compatible", BaseURL: server.URL, Model: "m", Workspace: t.TempDir(), ApprovalMode: "yolo"}
}

// Calls without an index, or all at index 0, stay apart.
func TestParallelCallsWithoutIndex(t *testing.T) {
	for name, chunks := range map[string][]string{
		"no index": {`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"shell","arguments":"{\"command\""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":":\"ls\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"b","function":{"name":"read_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`},
		"index 0": {`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"shell","arguments":"{\"command\":\"ls\"}"}},{"index":0,"id":"b","function":{"name":"read_file","arguments":"{"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`},
		"repeated id": {`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"shell","arguments":"{\"command\""}},{"index":1,"id":"b","function":{"name":"read_file","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"arguments":":\"ls\"}"}}]},"finish_reason":"tool_calls"}]}`},
	} {
		out, err := completion(context.Background(), streamServer(t, chunks...), []Message{{Role: "user", Content: "x"}}, false, func(string, any) {})
		if err != nil || len(out.ToolCalls) != 2 {
			t.Errorf("%s: %+v, %v", name, out.ToolCalls, err)
			continue
		}
		first, second := out.ToolCalls[0], out.ToolCalls[1]
		if first.ID != "a" || first.Function.Name != "shell" || first.Function.Arguments != `{"command":"ls"}` || second.ID != "b" || second.Function.Name != "read_file" || second.Function.Arguments != "{}" {
			t.Errorf("%s: %+v", name, out.ToolCalls)
		}
	}
}

// An answer the token limit cuts is what the model said: it stays in the history.
func TestTokenLimitKeepsTheAnswer(t *testing.T) {
	cfg := streamServer(t, `{"choices":[{"delta":{"content":"a long "}}]}`, `{"choices":[{"delta":{"content":"answer"},"finish_reason":"length"}]}`)
	var history []Message
	err := (&App{Approvals: map[string]chan ApprovalAnswer{}}).Run(context.Background(), cfg, []Message{{Role: "user", Content: "x"}}, noInbox, func(kind string, value any) {
		if kind == "history" {
			history = value.([]Message)
		}
	})
	if !errors.Is(err, errTokenLimit) {
		t.Fatalf("error = %v", err)
	}
	if len(history) == 0 || history[len(history)-1].Role != "assistant" || history[len(history)-1].Content != "a long answer" {
		t.Fatalf("history = %+v", history)
	}
}

// Stop in the middle of a batch: what ran is in the history, and every call
// has a result.
func TestStopInABatchKeepsWhatRan(t *testing.T) {
	edit, _ := json.Marshal(`{"path":"a.txt","old_text":"one","new_text":"CHANGED"}`)
	cfg := streamServer(t, fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"edit_file","arguments":%s}},{"index":1,"id":"b","function":{"name":"shell","arguments":"{}"}},{"index":2,"id":"c","function":{"name":"shell","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, edit))
	os.WriteFile(filepath.Join(cfg.Workspace, "a.txt"), []byte("one\n"), 0644)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var history []Message
	err := (&App{Approvals: map[string]chan ApprovalAnswer{}}).Run(ctx, cfg, []Message{{Role: "user", Content: "x"}}, noInbox, func(kind string, value any) {
		switch kind {
		case "history":
			history = value.([]Message)
		case "tool_result":
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	results := map[string]string{}
	for _, message := range history {
		if message.Role == "tool" {
			results[message.ToolCallID] = message.Content
		}
	}
	if len(results) != 3 || !strings.Contains(results["b"], "Not run") || !strings.Contains(results["c"], "Not run") || strings.Contains(results["a"], "Not run") {
		t.Fatalf("results = %v", results)
	}
}

// Thousands of updates at once, and an interface slower than they come: the
// answer is whole.
func TestAntigravityBurstIsWhole(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	bin := filepath.Join(filepath.Dir(fakeAgyACP(t)), "agy")
	raw, _ := os.ReadFile(bin)
	script := string(raw)
	from := strings.Index(script, "        pending_prompt_id = mid\n")
	to := strings.Index(script, "    elif method is None and mid == \"perm-1\":")
	if from < 0 || to < from {
		t.Fatal("the fake agy changed: adapt this test")
	}
	script = script[:from] + `        out = [json.dumps({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "w%d " % n}}}}) for n in range(3000)]
        out.append(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}}))
        sys.stdout.write("\n".join(out) + "\n")
        sys.stdout.flush()
` + script[to:]
	os.WriteFile(bin, []byte(script), 0755)
	received := 0
	err := (&App{Approvals: map[string]chan ApprovalAnswer{}}).runAntigravity(context.Background(), Config{Provider: "antigravity", Model: "m", Workspace: t.TempDir()}, []Message{{Role: "user", Content: "x"}}, noInbox, func(kind string, _ any) {
		if kind == "delta" {
			received++
			time.Sleep(50 * time.Microsecond)
		}
	})
	if err != nil || received != 3000 {
		t.Fatalf("%d chunks of 3000, %v", received, err)
	}
}
