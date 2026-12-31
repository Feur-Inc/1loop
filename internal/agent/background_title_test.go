// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A task is named by the agent's title, else by what its command does, and
// never by an empty line.
func TestTaskTitle(t *testing.T) {
	long := strings.Repeat("word ", 40)
	for _, c := range []struct{ title, command, want string }{
		{"Dev server", "cd ~/shop && npm run dev", "Dev server"},
		{"  Run\nthe  tests ", "npm test", "Run the tests"},
		{"", "cd ~/projects/shop; npm test", "npm test"},
		{"cd ~/projects/shop; npm test", "cd ~/projects/shop; npm test", "npm test"},
		{" \n", "set -e\ncd /src\nmake all\necho done", "make all …"},
		{"", `cd "/a b/c" && FOO=1 timeout 60 go test ./...`, "go test ./..."},
		{"", "# Check the build\ngo build ./...", "go build ./..."},
		{"", "X=$(date) echo hi", "X=$(date) echo hi"},
		{"", "cd ~/app", "cd ~/app"},
		{"", " \n ", "Background task"},
		{"Dev\x00server\a \u202eexe.cod\u200b", "make", "Dev server exe.cod"},
		{"\x00\a\u200b", "cd /x && make", "make"},
	} {
		if got := TaskTitle(c.title, c.command); got != c.want {
			t.Errorf("%q, %q: %q, want %q", c.title, c.command, got, c.want)
		}
	}
	if got := TaskTitle(long, "x"); len([]rune(got)) > taskTitleMost || !strings.HasSuffix(got, "…") {
		t.Errorf("a long title: %q", got)
	}
	// From an older server, or saved before there were titles.
	if got := (BackgroundTaskInfo{Command: "cd /x && make"}).Name(); got != "make" {
		t.Errorf("without a title: %q", got)
	}
	if got := (BackgroundTaskInfo{Command: "time the build", Described: true}).Name(); got != "time the build" {
		t.Errorf("a described task: %q", got)
	}
}

// The conversation says a background command by its title, from every
// agent's arguments, and any other command as before.
func TestBackgroundCallDescribed(t *testing.T) {
	_, claude := claudeTool("/w", "Bash", json.RawMessage(`{"command":"cd /w && npm run dev","description":"Start the dev server","run_in_background":true}`))
	_, bare := claudeTool("/w", "Bash", json.RawMessage(`{"command":"cd /w && npm run dev","run_in_background":true}`))
	_, foreground := claudeTool("/w", "Bash", json.RawMessage(`{"command":"npm test","description":"Run the tests"}`))
	for args, want := range map[string]string{
		`{"command":"npm run dev","run_in_background":true,"title":"Dev server"}`: "Ran in the background: Dev server",
		`{"command":"cd a; npm run dev","run_in_background":true,"title":null}`:   "Ran in the background: npm run dev",
		claude:     "Ran in the background: Start the dev server",
		bare:       "Ran in the background: npm run dev",
		foreground: "Ran npm test",
		`{"command":"cd a; npm test","run_in_background":null,"title":"Tests"}`: "Ran cd a; npm test",
	} {
		verb, target, mono := DescribeTool(ChatItem{Tool: "shell", Args: args}, false)
		if got := verb + " " + target; got != want || mono == strings.HasPrefix(want, "Ran in the background") {
			t.Errorf("%s: %q (mono %v), want %q", args, got, mono, want)
		}
	}
	if _, command, _ := ToolArgs(claude); command != "cd /w && npm run dev" {
		t.Errorf("the whole command is lost: %q", command)
	}
}

// The shell tool's title names the task in the list and in the note that
// tells its end; the command stays whole.
func TestShellTitle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash commands")
	}
	woken := make(chan Message, 1)
	tasks := &BackgroundTasks{OnFinish: func(_ BackgroundTaskInfo, wake Message) { woken <- wake }}
	yolo := context.WithValue(context.Background(), approvalContextKey{}, approvalPolicy{yolo: true})
	ctx := context.WithValue(yolo, tasksContextKey{}, tasks)
	dir := t.TempDir()
	if _, err := runShell(t, ctx, dir, map[string]any{"command": "cd . && echo built", "run_in_background": true, "title": "Build the site"}); err != nil {
		t.Fatal(err)
	}
	if info := tasks.Snapshot()[0]; info.Title != "Build the site" || info.Command != "cd . && echo built" {
		t.Errorf("listed as %+v", info)
	}
	select {
	case wake := <-woken:
		if got := WakeSummary(wake); !strings.HasPrefix(got, "Background task 1 “Build the site” exited with code 0") {
			t.Errorf("its end: %q", got)
		}
		if !strings.Contains(wake.Content, "$ cd . && echo built") {
			t.Errorf("the model is not told the command: %q", wake.Content)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no wake")
	}
}

// What a harness says of a task in several times makes one title.
func TestAdoptedTitle(t *testing.T) {
	tasks := &BackgroundTasks{}
	title := func(id string) string {
		info, _, _ := tasks.Output(id, 10)
		return info.Title
	}
	tasks.Adopt(BackgroundTaskInfo{ID: "a", Title: "Start the server", Command: "Start the server", Described: true}, func() {})
	tasks.Adopt(BackgroundTaskInfo{ID: "a", Command: "cd /x && npm run dev"}, nil)
	if got := title("a"); got != "Start the server" {
		t.Errorf("its command said later: %q", got)
	}
	command := "cd /x && npm run dev"
	tasks.Adopt(BackgroundTaskInfo{ID: "b", Title: command, Command: command, Described: true}, func() {})
	tasks.Adopt(BackgroundTaskInfo{ID: "b", Command: command}, nil)
	if got := title("b"); got != "npm run dev" {
		t.Errorf("the command given as its description: %q", got)
	}
	if got := agySummary(json.RawMessage(`{"CommandLine":"x","toolSummary":"\"Dev server\"","toolAction":"Starting"}`)); got != "Dev server" {
		t.Errorf("agy's summary: %q", got)
	}
}
