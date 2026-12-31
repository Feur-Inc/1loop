// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"1loop/internal/testenv"
)

// environmentRig is a chat whose project may use “Box”: this computer's own
// shell, in a home of its own.
type environmentRig struct {
	t       *testing.T
	backend *App
	cfg     Config
	manager *testenv.Manager
	asked   []string // the approvals asked, answered by allow
	allow   bool
	mu      sync.Mutex
	told    []string
}

func newEnvironmentRig(t *testing.T, change func(*testenv.Environment)) *environmentRig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	t.Setenv("HOME", t.TempDir())
	rig := &environmentRig{t: t, backend: &App{}, manager: testenv.Open(""), allow: true}
	env := testenv.Environment{Name: "Box", Kind: testenv.Command, Command: "env"}
	if change != nil {
		change(&env)
	}
	saved, err := rig.manager.Save(env, testenv.Secrets{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.manager.SetAccess("project", []string{saved.ID}); err != nil {
		t.Fatal(err)
	}
	rig.manager.Start(testenv.Host{Chats: func(ids []string) map[string]testenv.ChatState {
		out := map[string]testenv.ChatState{}
		for _, id := range ids {
			out[id] = testenv.ChatState{Title: "Chat " + id, Project: "project", Busy: true}
		}
		return out
	}, Tell: func(chat string, message testenv.Message) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		rig.told = append(rig.told, chat+": "+message.Text)
	}})
	t.Cleanup(rig.manager.Close)
	rig.cfg = Config{Provider: "openai", Workspace: t.TempDir(), Tasks: &BackgroundTasks{}, Environments: &EnvironmentAccess{Manager: rig.manager, Chat: "a", Project: "project"}}
	t.Cleanup(rig.cfg.Tasks.StopAll)
	return rig
}

func (rig *environmentRig) context() context.Context {
	return context.WithValue(toolContext(rig.t.Context(), rig.cfg), approvalContextKey{}, approvalPolicy{review: func(_ context.Context, _ emitter, title, preview string) (bool, string) {
		rig.asked = append(rig.asked, title+" "+preview)
		return rig.allow, ""
	}})
}

func (rig *environmentRig) call(arguments string) ToolOutcome {
	rig.t.Helper()
	call := ToolCall{ID: "x"}
	call.Function.Name, call.Function.Arguments = environmentTool, arguments
	if !rig.allow { // a refusal of the reviewer goes to the user, who is not there
		ctx, cancel := context.WithTimeout(rig.context(), 200*time.Millisecond)
		defer cancel()
		return rig.backend.executeTool(ctx, rig.cfg.Workspace, call, func(string, any) {})
	}
	return rig.backend.executeTool(rig.context(), rig.cfg.Workspace, call, func(string, any) {})
}

func (rig *environmentRig) must(arguments, want string) string {
	rig.t.Helper()
	outcome := rig.call(arguments)
	if outcome.Err != nil || !strings.Contains(outcome.Output, want) {
		rig.t.Fatalf("%s\n= %q %v\nwant %q", arguments, outcome.Output, outcome.Err, want)
	}
	return outcome.Output
}

func TestEnvironmentToolOnlyWhereTheUserChose(t *testing.T) {
	rig := newEnvironmentRig(t, nil)
	offered := func(cfg Config) bool {
		for _, group := range availableToolGroups(cfg) {
			if hasTool(group.tools(), environmentTool) {
				return true
			}
		}
		return false
	}
	if !offered(rig.cfg) || !hasTool(claudeMCPDefinitions(rig.cfg), environmentTool) {
		t.Fatal("not offered to a project that has one")
	}
	if text := systemInstructions(rig.cfg); !strings.Contains(text, "“Box”") {
		t.Fatal("the prompt does not name it")
	}
	for _, cfg := range []Config{{Provider: "openai"}, {Provider: "claudecode"}, {Provider: "openai", Environments: &EnvironmentAccess{Manager: rig.manager, Chat: "a", Project: "other"}}} {
		if offered(cfg) || hasTool(claudeMCPDefinitions(cfg), environmentTool) || strings.Contains(systemInstructions(cfg), "Test environments") || cfg.toolAvailable(environmentTool) {
			t.Fatalf("offered without the user's choice: %+v", cfg)
		}
	}
	_ = rig.manager.SetAccess("project", nil)
	if outcome := rig.call(`{"action":"list"}`); outcome.Err == nil {
		t.Fatal("still usable once taken away")
	}
}

func TestEnvironmentToolThroughATurn(t *testing.T) {
	rig := newEnvironmentRig(t, nil)
	rig.must(`{"action":"list"}`, "“Box”")
	if outcome := rig.call(`{"action":"run","environment":"Box","command":"ls"}`); outcome.Err == nil || !strings.Contains(outcome.Err.Error(), "Request “Box” first") || len(rig.asked) > 0 {
		t.Fatalf("ran without a turn: %v, asked %v", outcome.Err, rig.asked)
	}
	rig.must(`{"action":"request","environment":"box","task":"try","minutes":null}`, "it is yours for 30 minutes")
	rig.mu.Lock()
	if len(rig.told) != 0 {
		t.Errorf("told twice: %v", rig.told)
	}
	rig.mu.Unlock()

	if err := os.WriteFile(filepath.Join(rig.cfg.Workspace, "build.txt"), []byte("built\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rig.must(`{"action":"send","environment":"Box","local_path":"build.txt","remote_path":null}`, "is now")
	if len(rig.asked) != 0 {
		t.Fatalf("asked to fill its own folder: %v", rig.asked)
	}
	output := rig.must(`{"action":"run","environment":"Box","command":"cat build.txt; echo oops >&2; touch made"}`, "exit 0 · completed · cwd ")
	if !strings.Contains(output, "built") || !strings.Contains(output, "[stderr]\noops") {
		t.Fatalf("%q", output)
	}
	if len(rig.asked) != 1 || !strings.Contains(rig.asked[0], "Run on “Box”?") || !strings.Contains(rig.asked[0], "$ cat build.txt") {
		t.Fatalf("asked %q", rig.asked)
	}
	rig.must(`{"action":"run","environment":"Box","command":"ls"}`, "made")
	if len(rig.asked) != 1 {
		t.Fatalf("asked for a plain read: %q", rig.asked)
	}
	if outcome := rig.call(`{"action":"run","environment":"Box","command":"exit 3"}`); outcome.Err == nil || !strings.HasPrefix(outcome.modelText(), "exit 3 · failed") {
		t.Fatalf("%q %v", outcome.modelText(), outcome.Err)
	}
	if outcome := rig.call(`{"action":"run","environment":"Box","command":"sleep 60","timeout_ms":1000}`); !strings.Contains(outcome.Output, "timed_out") {
		t.Fatalf("%q %v", outcome.Output, outcome.Err)
	}
	rig.must(`{"action":"fetch","environment":"Box","remote_path":"build.txt","local_path":"out/back.txt"}`, "is now")
	if data, _ := os.ReadFile(filepath.Join(rig.cfg.Workspace, "out/back.txt")); string(data) != "built\n" {
		t.Fatalf("fetched %q", data)
	}
	for _, outside := range []string{`{"action":"fetch","environment":"Box","remote_path":"build.txt","local_path":"/etc/x"}`, `{"action":"send","environment":"Box","local_path":"/etc/passwd"}`, `{"action":"send","environment":"Box","local_path":"../x"}`} {
		if outcome := rig.call(outside); outcome.Err == nil {
			t.Errorf("left the workspace: %s", outside)
		}
	}
	asked := len(rig.asked)
	rig.allow = false
	if outcome := rig.call(`{"action":"send","environment":"Box","local_path":"build.txt","remote_path":"/tmp/elsewhere-1loop"}`); outcome.Err == nil || len(rig.asked) != asked+1 {
		t.Fatalf("wrote out of its folder there without asking: %v", outcome.Err)
	}
	if outcome := rig.call(`{"action":"run","environment":"Box","command":"rm -rf x"}`); outcome.Err == nil {
		t.Fatal("ran what was refused")
	}
	rig.allow = true

	rig.must(`{"action":"run","environment":"Box","command":"sleep 60","run_in_background":true}`, "Started background task 1")
	rig.must(`{"action":"renew","environment":"Box","minutes":45}`, "is yours until")
	rig.must(`{"action":"release","environment":"Box"}`, "returned and clean")
	ended := time.Now().Add(5 * time.Second)
	for rig.cfg.Tasks.Snapshot()[0].Running && time.Now().Before(ended) {
		time.Sleep(5 * time.Millisecond)
	}
	if rig.cfg.Tasks.Snapshot()[0].Running {
		t.Fatal("the background command outlived the turn")
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".1loop-tests", "*")); len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestEnvironmentToolInLine(t *testing.T) {
	rig := newEnvironmentRig(t, func(env *testenv.Environment) { env.NoApproval = true })
	if _, err := rig.manager.Ask(t.Context(), "other", "project", "Box", "", 0); err != nil {
		t.Fatal(err)
	}
	rig.must(`{"action":"request","environment":"Box"}`, "number 1 in line, after the chat “Chat other”")
	if _, err := rig.manager.Release(t.Context(), "other", "project", "Box"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		rig.mu.Lock()
		told := slices.Clone(rig.told)
		rig.mu.Unlock()
		if len(told) > 0 {
			if !strings.HasPrefix(told[0], "a: [Test environment “Box”: it is yours") {
				t.Fatalf("%q", told)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never told")
		}
		time.Sleep(5 * time.Millisecond)
	}
	rig.must(`{"action":"run","environment":"Box","command":"rm -rf nothing"}`, "exit 0")
	if len(rig.asked) != 0 {
		t.Fatalf("asked although the user turned it off: %v", rig.asked)
	}
}

func TestEnvironmentToolOverMCP(t *testing.T) {
	for _, selfApprove := range []bool{false, true} { // Claude Code, Antigravity
		rig := newEnvironmentRig(t, nil)
		rig.cfg.Provider = "claudecode"
		rig.cfg.ApprovalMode = "yolo"
		binding := newTodoMCPBinding(toolContext(t.Context(), rig.cfg), rig.cfg, func(string, any) {})
		binding.selfApprove = selfApprove
		endpoint, token, stop, err := rig.backend.startTodoMCPServer(binding)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		call := func(tool, arguments string) string {
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments + `}}`
			request, _ := http.NewRequest("POST", endpoint, bytes.NewBufferString(body))
			request.Header.Set("Authorization", "Bearer "+token)
			answer, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer answer.Body.Close()
			var reply struct {
				Result struct{ Content []struct{ Text string } }
				Error  any
			}
			if err := json.NewDecoder(answer.Body).Decode(&reply); err != nil || len(reply.Result.Content) == 0 {
				t.Fatalf("%s: %v %+v", arguments, err, reply)
			}
			return reply.Result.Content[0].Text
		}
		for _, step := range []struct{ tool, arguments, want string }{
			{environmentTool, `{"action":"request","environment":"Box"}`, "it is yours"},
			{environmentTool, `{"action":"run","environment":"Box","command":"echo $((40+2))"}`, "\n42"},
			{environmentTool, `{"action":"run","environment":"Box","command":"echo later","run_in_background":true}`, "background task 1"},
			{"background_task", `{"action":"wait","id":"1","max_output_tokens":null,"wait_seconds":10}`, "later"},
			{environmentTool, `{"action":"release","environment":"Box"}`, "clean"},
		} {
			if text := call(step.tool, step.arguments); !strings.Contains(text, step.want) {
				t.Errorf("%s: %q, want %q", step.arguments, text, step.want)
			}
		}
		rig.manager.Close()
	}
}

func TestEnvironmentApprovalsUnderClaudeCode(t *testing.T) {
	rig := newEnvironmentRig(t, nil)
	for arguments, want := range map[string]bool{
		`{"action":"list"}`:                                                           false,
		`{"action":"request","environment":"Box"}`:                                    false,
		`{"action":"release","environment":"Box"}`:                                    false,
		`{"action":"run","environment":"Box"}`:                                        true,
		`{"action":"adb","environment":"Box"}`:                                        true,
		`{"action":"run","environment":"Elsewhere"}`:                                  true,
		`{"action":"send","environment":"Box","local_path":"a","remote_path":"b"}`:    false,
		`{"action":"send","environment":"Box","local_path":"a","remote_path":"/etc"}`: true,
	} {
		if environmentAsks(rig.cfg.Environments, environmentCall(json.RawMessage(arguments))) != want {
			t.Errorf("%s asks: %v", arguments, !want)
		}
	}
	title, preview := claudeApproval("/w", "mcp__1loop_todo__"+environmentTool, json.RawMessage(`{"action":"run","environment":"Box","command":"make test"}`))
	if title != "Run on “Box”?" || !strings.Contains(preview, "$ make test") {
		t.Errorf("%q %q", title, preview)
	}
	verb, target, mono := DescribeTool(ChatItem{Tool: "mcp__1loop_todo__" + environmentTool, Args: `{"action":"run","environment":"Box","command":"make test"}`}, true)
	if verb != "Running on Box:" || target != "make test" || !mono {
		t.Errorf("%q %q", verb, target)
	}
}

func TestAdbInstallReadsOnlyTheWorkspace(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "app.apk"), nil, 0o644)
	words, remove, err := adbFiles(t.Context(), Config{}, root, []string{"install", "-r", "app.apk"})
	if err != nil || words[1] != "-r" || !filepath.IsAbs(words[2]) {
		t.Fatalf("%q %v", words, err)
	}
	remove()
	if _, _, err := adbFiles(t.Context(), Config{}, root, []string{"install", "/etc/passwd"}); err == nil {
		t.Fatal("installed a file from outside the workspace")
	}
	if words, _, err := adbFiles(t.Context(), Config{}, root, []string{"uninstall", "com.example"}); err != nil || words[1] != "com.example" {
		t.Fatalf("%q %v", words, err)
	}
}
