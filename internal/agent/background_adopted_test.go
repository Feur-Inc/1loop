// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitTask waits until the list has a task that suits.
func waitTask(t *testing.T, tasks *BackgroundTasks, what string, suits func(BackgroundTaskInfo) bool) BackgroundTaskInfo {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		for _, info := range tasks.Shown() {
			if suits(info) {
				return info
			}
		}
	}
	t.Fatalf("no task %s in %+v", what, tasks.Shown())
	return BackgroundTaskInfo{}
}

// Claude Code's own background tasks (events as 2.1.354 sends them): listed
// with their command and output while they run, stopped through Claude Code.
func TestClaudeBackgroundTasksListed(t *testing.T) {
	output := filepath.Join(t.TempDir(), "b1.output")
	if err := os.WriteFile(output, []byte("ready on 3000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	end := `printf '%s\n' '{"type":"assistant","message":{"id":"m2","model":"x","content":[{"type":"text","text":"Done."}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"Done.","session_id":"s-bg"}'`
	dir := fakeClaude(t, `    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-bg","apiKeySource":"none"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"npm run dev","run_in_background":true,"description":"Start the dev server"}}]}}'
    printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Start the dev server"},{"task_id":"a1","task_type":"local_agent","description":"Review the change"}]}'
    printf '%s\n' '{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","description":"Start the dev server","is_backgrounded":true,"task_type":"local_bash"}'
    printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Command running in background with ID: b1. Output is being written to: `+output+`"}]},"tool_use_result":{"backgroundTaskId":"b1","backgroundOutputPath":"`+output+`"}}'
    ;;
  *'"stop_task"'*)
    printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"b1","status":"stopped","output_file":"`+output+`","summary":"Start the dev server was stopped"}'
    printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent","description":"Review the change"}]}'
    printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"a1","status":"completed","summary":"Review the change completed"}'
    printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
    `+end)
	tasks := &BackgroundTasks{}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "default", Workspace: t.TempDir(), Tasks: tasks}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		ended <- (&App{}).runClaudeCode(ctx, cfg, []Message{{Role: "user", Content: "start"}}, inbox, func(string, any) {})
	}()

	waitTask(t, tasks, "for the command", func(info BackgroundTaskInfo) bool {
		_, text, _ := tasks.Output(info.ID, 1000)
		return info.ID == "b1" && info.Running && info.Title == "Start the dev server" && info.Command == "npm run dev" && !info.Described && !info.Silent && text == "ready on 3000\n"
	})
	waitTask(t, tasks, "for the subagent", func(info BackgroundTaskInfo) bool {
		return info.ID == "a1" && info.Running && info.Command == "Review the change" && info.Described
	})
	if got := ListedTask(tasks.Shown(), "shell", `{"command":"npm run dev"}`, "Command running in background with ID: b1. Output is being written to: x"); got != "b1" {
		t.Errorf("the call opens %q", got)
	}
	if !tasks.Stop("b1") {
		t.Error("Stop refused")
	}
	waitTask(t, tasks, "stopped", func(info BackgroundTaskInfo) bool { return info.ID == "b1" && !info.Running && info.Stopped })
	waitTask(t, tasks, "completed", func(info BackgroundTaskInfo) bool {
		return info.ID == "a1" && !info.Running && !info.Stopped && info.ExitCode == 0
	})
	_ = os.Remove(output)
	if _, text, _ := tasks.Output("b1", 1000); text != "ready on 3000\n" {
		t.Errorf("output after its end: %q", text)
	}
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if input, _ := os.ReadFile(filepath.Join(dir, "input.jsonl")); !strings.Contains(string(input), `"task_id":"b1"`) {
		t.Errorf("Claude Code was not asked to stop it: %s", input)
	}
}

// A command agy goes on without is listed until it ends; one it waits for
// is not, nor the time an approval takes.
func TestAntigravityBackgroundCommandListed(t *testing.T) {
	for _, test := range []struct {
		wait, first string // the call's first status: "pending" waits for the approval
		end         string
	}{
		{"100", "in_progress", `"status": "completed"`}, {"60000", "in_progress", `"status": "completed"`},
		{"100", "pending", `"status": "completed"`}, {"100", "pending", `"status": "failed"`},
	} {
		wait := test.wait
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
		agy := filepath.Join(filepath.Dir(fakeAgyACP(t)), "agy")
		script, _ := os.ReadFile(agy)
		body := strings.Replace(string(script), `"rawInput": {"CommandLine": "ls"}`, `"rawInput": {"CommandLine": "ls", "toolSummary": "List the files", "WaitMsBeforeAsync": `+wait+`}`, 1)
		body = strings.Replace(body, `        if opt == "allow":
`, `        if opt == "allow":
            import time
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "name": "run_command", "status": "in_progress"}}})
            time.sleep(2)
`, 1)
		body = strings.Replace(body, `"status": "in_progress",
                    "rawInput"`, `"status": "`+test.first+`",
                    "rawInput"`, 1)
		code, exit := 3, `"exit_code": 3`
		if strings.Contains(test.end, "failed") { // with no exit code
			code, exit = 1, `"x": 0`
			body = strings.Replace(body, `"status": "completed"`, test.end, 1)
		}
		body = strings.Replace(body, `"exit_code": 0`, exit, 1)
		if err := os.WriteFile(agy, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
		tasks := &BackgroundTasks{}
		emit := func(kind string, value any) {
			if kind == "approval" {
				go backend.Approve(value.(map[string]any)["id"].(string), true)
			}
		}
		cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Effort: "medium", Workspace: t.TempDir(), Tasks: tasks}
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		ended := make(chan error, 1)
		go func() {
			ended <- backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "list"}}, inbox, emit)
		}()
		if wait == "100" {
			waitTask(t, tasks, "running", func(info BackgroundTaskInfo) bool {
				return info.Running && info.Command == "ls" && info.Silent
			})
			if tasks.Stop("tc-1") {
				t.Error("agy has no way to stop one")
			}
			if got := ListedTask(tasks.Shown(), "shell", `{"command":"ls"}`, ""); got != "tc-1" {
				t.Errorf("the call opens %q", got)
			}
		}
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
		shown := tasks.Shown()
		if wait == "60000" {
			if len(shown) != 0 {
				t.Errorf("a command in the foreground is listed: %+v", shown)
			}
			continue
		}
		if len(shown) != 1 || shown[0].Running || shown[0].ExitCode != code {
			t.Fatalf("%+v at the end: %+v", test, shown)
		}
		if _, text, _ := tasks.Output(shown[0].ID, 1000); text != "a.txt" {
			t.Errorf("output %q", text)
		}
	}
}

// An ended task leaves the list after a while; the model still reads one of
// 1loop's own.
func TestEndedTasksLeaveTheList(t *testing.T) {
	tasks := &BackgroundTasks{shownFor: 300 * time.Millisecond}
	tasks.Adopt(BackgroundTaskInfo{ID: "own", Command: "x"}, nil)
	dir := t.TempDir()
	if _, err := startBackground(context.Background(), tasks, dir, dir, "", "echo hello", false); err != nil {
		t.Fatal(err)
	}
	info := tasks.Snapshot()[1]
	tasks.EndAdopted("own", 0, false, "")
	waitTask(t, tasks, "ended", func(task BackgroundTaskInfo) bool { return task.ID == info.ID && !task.Running })
	for deadline := time.Now().Add(5 * time.Second); len(tasks.Shown()) > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still listed: %+v", tasks.Shown())
		}
	}
	if _, text, found := tasks.Output(info.ID, 1000); !found || strings.TrimSpace(text) != "hello" {
		t.Errorf("1loop's own: %v %q", found, text)
	}
	if _, _, found := tasks.Output("own", 1000); found {
		t.Error("the harness's is kept")
	}
}

// A file whose end has no line break is still shown: a progress line, JSON.
func TestAdoptedOutputWithoutLineBreak(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output")
	tasks := &BackgroundTasks{}
	tasks.Adopt(BackgroundTaskInfo{ID: "b1", Command: "x"}, nil)
	tasks.AdoptedFile("b1", path)
	for text, want := range map[string]string{
		strings.Repeat("x", 50):          strings.Repeat("x", 20),
		strings.Repeat("x", 50) + "\n":   strings.Repeat("x", 19) + "\n",
		strings.Repeat("x", 50) + "\nab": "ab",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, got, _ := tasks.Output("b1", 20); got != want {
			t.Errorf("%q gives %q, want %q", text, got, want)
		}
	}
}

// Claude Code's events come in any order: the file before the task is
// listed, or it goes from the list before its end is told.
func TestClaudeTaskEventsInAnyOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := []byte(`{"backgroundTaskId":"b1","backgroundOutputPath":"` + path + `"}`)
	listed := []claudeTask{{ID: "b1", Type: "local_bash"}}
	track := func() (*BackgroundTasks, *claudeTasks) {
		tasks := &BackgroundTasks{}
		return tasks, &claudeTasks{tasks: tasks, starts: map[string]string{}, files: map[string]string{}, stops: make(chan string, 1)}
	}

	tasks, tracked := track()
	tracked.result(result)
	tracked.changed(listed)
	if _, text, _ := tasks.Output("b1", 100); text != "one\n" {
		t.Errorf("the file said before the task is listed: %q", text)
	}

	tasks, tracked = track()
	tracked.changed(listed)
	tracked.changed(nil)
	tracked.result(result)
	tracked.ended(claudeEvent{TaskID: "b1", Status: "failed", Summary: "x failed with exit code 3", OutputFile: path})
	_ = os.Remove(path) // Claude Code ends
	info, text, _ := tasks.Output("b1", 100)
	if text != "one\n" || info.Running || info.ExitCode != 3 {
		t.Errorf("gone from the list first: %+v %q", info, text)
	}
	tracked.ended(claudeEvent{TaskID: "b1", Status: "completed"}) // said once
	if info, _, _ := tasks.Output("b1", 100); info.ExitCode != 3 {
		t.Errorf("ended twice: %+v", info)
	}
}
