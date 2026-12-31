// SPDX-License-Identifier: MPL-2.0

package agent

// Background tasks: shell commands started with run_in_background. They
// have no time limit and outlive the turn that started them; their output
// is kept (start and end, as for any command). When one ends, the host
// wakes the model with WakeMessage: a new turn, or a message joining the
// running one. Each has its own Stop, apart from the chat's.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
)

// BackgroundTaskInfo is a task as the panels and the phone show it.
type BackgroundTaskInfo struct {
	ID       string    `json:"id"`
	Title    string    `json:"title,omitempty"` // what it is called (background_title.go), never empty
	Command  string    `json:"command"`
	Running  bool      `json:"running"`
	Stopped  bool      `json:"stopped,omitempty"` // ended by Stop
	ExitCode int       `json:"exitCode"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitempty"`
	// For a task the CLI harness runs itself (background_adopted.go): whether
	// Command only describes it (a subagent, a monitor), and whether the
	// harness gives neither its output while it runs nor a way to stop it.
	Described bool `json:"described,omitempty"`
	Silent    bool `json:"silent,omitempty"`
}

type backgroundTask struct {
	info   BackgroundTaskInfo
	output lockedOutput
	cancel context.CancelFunc
	kill   func() // ends the task's process tree at once, when cancel alone would be late
	done   chan struct{}
	// waiters are background_task waits on it: a task that ends during one
	// answers it, rather than waking the model with a message of its own.
	waiters int
	read    int    // output bytes when the model last read it
	adopted bool   // the harness's own
	guessed bool   // ended with no word of how (AdoptedGone)
	file    string // where the harness writes its output, while it runs
}

// lockedOutput is an outputBuffer the command writes while the model reads.
type lockedOutput struct {
	mu     sync.Mutex
	buffer outputBuffer
}

func (out *lockedOutput) empty() bool {
	out.mu.Lock()
	defer out.mu.Unlock()
	return out.buffer.total == 0
}

func (out *lockedOutput) Write(p []byte) (int, error) {
	out.mu.Lock()
	defer out.mu.Unlock()
	return out.buffer.Write(p)
}

func (out *lockedOutput) Total() int {
	out.mu.Lock()
	defer out.mu.Unlock()
	return out.buffer.total
}

func (out *lockedOutput) String() string {
	out.mu.Lock()
	defer out.mu.Unlock()
	return out.buffer.String()
}

// BackgroundTasks are one chat's. OnFinish (wake the model) and OnChange
// (draw the panel again) are the host's; they run on the task's goroutine.
type BackgroundTasks struct {
	mu       sync.Mutex
	tasks    []*backgroundTask
	next     int
	OnFinish func(info BackgroundTaskInfo, wake Message)
	OnChange func()
	logs     []savedCommandOutput
	listed   bool // in everyTasks while a task runs
	// shownFor is how long an ended task stays listed, 0 for EndedTaskShown.
	shownFor time.Duration
}

// every registry with a running task, for StopEveryTask. A registry leaves
// it when its last task ends: kept forever, it held deleted chats in memory.
var everyTasks struct {
	mu   sync.Mutex
	list []*BackgroundTasks
}

// StopEveryTask ends every background task of the process: 1loop is told
// to stop by a signal, with no time to close its chats one by one.
func StopEveryTask() {
	everyTasks.mu.Lock()
	list := append([]*BackgroundTasks{}, everyTasks.list...)
	everyTasks.mu.Unlock()
	for _, tasks := range list {
		tasks.StopAll()
	}
}

func (tasks *BackgroundTasks) changed() {
	if tasks.OnChange != nil {
		tasks.OnChange()
	}
}

// maxRunningTasks bounds a chat's running tasks: a model starting one
// after another in a loop must not fill the machine with processes.
const maxRunningTasks = 16

// maxEndedTasks bounds the ended tasks a chat keeps, output included: a long
// chat that runs many commands must not hold every output until it closes.
const maxEndedTasks = 16

// start runs a command (already approved and prepared: workspace, sandbox)
// without waiting for it: begin starts it writing to the task's output and
// returns how to wait for its exit code.
func (tasks *BackgroundTasks) start(begin func(io.Writer) (func() (int, error), error), kill func(), title, text string, cancel context.CancelFunc) (string, error) {
	tasks.mu.Lock()
	running := 0
	for _, task := range tasks.tasks {
		if task.info.Running && !task.adopted {
			running++
		}
	}
	if running >= maxRunningTasks {
		tasks.mu.Unlock()
		cancel()
		return "", fmt.Errorf("%d background tasks are already running; stop one (background_task) or wait for one to end", running)
	}
	tasks.next++
	task := &backgroundTask{info: BackgroundTaskInfo{ID: fmt.Sprint(tasks.next), Title: TaskTitle(title, text), Command: text, Running: true, Started: time.Now()}, cancel: cancel, kill: kill, done: make(chan struct{})}
	tasks.mu.Unlock()
	wait, err := begin(&task.output)
	if err != nil {
		cancel()
		return "", err
	}
	tasks.mu.Lock()
	tasks.tasks = append(tasks.tasks, task)
	if !tasks.listed {
		tasks.listed = true
		everyTasks.mu.Lock()
		everyTasks.list = append(everyTasks.list, tasks)
		everyTasks.mu.Unlock()
	}
	tasks.mu.Unlock()
	tasks.changed()
	go func() {
		code, err := wait()
		cancel()
		tasks.mu.Lock()
		task.info.Running, task.info.Ended = false, time.Now()
		task.info.ExitCode = code
		if err != nil && task.info.ExitCode == 0 {
			task.info.ExitCode = -1
		}
		info := task.info
		awaited := task.waiters > 0
		tasks.forgetEndedLocked()
		if tasks.listed && !slices.ContainsFunc(tasks.tasks, func(other *backgroundTask) bool { return other.info.Running && !other.adopted }) {
			tasks.listed = false
			everyTasks.mu.Lock()
			everyTasks.list = slices.DeleteFunc(everyTasks.list, func(other *BackgroundTasks) bool { return other == tasks })
			everyTasks.mu.Unlock()
		}
		tasks.mu.Unlock()
		close(task.done)
		tasks.changed()
		tasks.leaveLater(task)
		if tasks.OnFinish != nil && !awaited {
			tasks.OnFinish(info, WakeMessage(info, headAndTail(task.output.String(), 2000)))
		}
	}()
	return task.info.ID, nil
}

// forgetEndedLocked drops the oldest ended tasks beyond maxEndedTasks.
func (tasks *BackgroundTasks) forgetEndedLocked() {
	ended := 0
	for _, task := range tasks.tasks {
		if !task.info.Running && !task.adopted {
			ended++
		}
	}
	tasks.tasks = slices.DeleteFunc(tasks.tasks, func(task *backgroundTask) bool {
		if ended <= maxEndedTasks || task.info.Running || task.adopted {
			return false
		}
		ended--
		return true
	})
}

// Snapshot is every task of the chat, oldest first.
func (tasks *BackgroundTasks) Snapshot() []BackgroundTaskInfo {
	if tasks == nil {
		return nil
	}
	tasks.mu.Lock()
	defer tasks.mu.Unlock()
	out := make([]BackgroundTaskInfo, 0, len(tasks.tasks))
	for _, task := range tasks.tasks {
		out = append(out, task.info)
	}
	return out
}

func (tasks *BackgroundTasks) find(id string) *backgroundTask {
	for _, task := range tasks.tasks {
		if task.info.ID == id {
			return task
		}
	}
	return nil
}

// Stop ends a running task and everything it started.
func (tasks *BackgroundTasks) Stop(id string) bool {
	if tasks == nil {
		return false
	}
	tasks.mu.Lock()
	task := tasks.find(id)
	running := task != nil && task.info.Running && !task.info.Silent
	if running {
		task.info.Stopped = true
	}
	tasks.mu.Unlock()
	if running {
		// Killed now, not when the context's goroutine gets to it: a signal
		// handler exits right after StopEveryTask.
		if task.kill != nil {
			task.kill()
		}
		if task.cancel != nil {
			task.cancel()
		}
	}
	return running
}

// StopAll ends every running task: the chat is deleted, or 1loop quits.
func (tasks *BackgroundTasks) StopAll() {
	if tasks == nil {
		return
	}
	for _, info := range tasks.Snapshot() {
		if info.Running {
			tasks.Stop(info.ID)
		}
	}
}

// WakeMessage tells the model a task ended, with the end of its output.
func WakeMessage(info BackgroundTaskInfo, output string) Message {
	ended := fmt.Sprintf("exited with code %d", info.ExitCode)
	if info.Stopped {
		ended = "was stopped by the user"
	}
	return Message{Role: "user", Internal: true, Content: fmt.Sprintf("[Background task %s “%s” %s after %s]\n$ %s\n%s",
		info.ID, info.Name(), ended, info.Ended.Sub(info.Started).Round(time.Second), info.Command, strings.TrimSpace(output))}
}

// WakeSummary is the line a chat shows for a wake message.
func WakeSummary(m Message) string {
	first, _, _ := strings.Cut(m.Content, "\n")
	return strings.Trim(first, "[]")
}

func backgroundToolDefinition() map[string]any {
	return map[string]any{"type": "function", "function": map[string]any{
		"name":        "background_task",
		"description": "Look after commands started with shell's run_in_background. wait blocks until task id ends (or wait_seconds pass; null: 300, up to 600) and returns its end: use it rather than polling output or running sleep. output reads a task's output so far (start and end, up to max_output_tokens; null: 10000). list lists them; stop stops one. A task that ends while you do something else is reported to you.",
		"parameters": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action", "id", "max_output_tokens", "wait_seconds"}, "properties": map[string]any{
			"action":            map[string]any{"type": "string", "enum": []string{"wait", "output", "list", "stop"}},
			"id":                map[string]any{"type": []string{"string", "null"}},
			"max_output_tokens": map[string]any{"type": []string{"integer", "null"}},
			"wait_seconds":      map[string]any{"type": []string{"integer", "null"}},
		}},
	}}
}

// backgroundTool answers background_task.
func backgroundTool(ctx context.Context, tasks *BackgroundTasks, arguments string) (string, error) {
	if tasks == nil {
		return "", fmt.Errorf("Background tasks are not attached to this conversation")
	}
	var args struct {
		Action      string
		ID          *string
		MaxTokens   *int `json:"max_output_tokens"`
		WaitSeconds *int `json:"wait_seconds"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return "", err
	}
	describe := func(info BackgroundTaskInfo) string {
		state := "running for " + time.Since(info.Started).Round(time.Second).String()
		if !info.Running {
			state = fmt.Sprintf("ended with code %d after %s", info.ExitCode, info.Ended.Sub(info.Started).Round(time.Second))
			if info.Stopped {
				state = "stopped"
			}
		}
		return fmt.Sprintf("%s · %s · $ %s", info.ID, state, info.Command)
	}
	if args.Action == "list" {
		var lines []string
		adopted := tasks.adoptedIDs() // the harness's own: it has its own tool for them
		for _, info := range tasks.Snapshot() {
			if slices.Contains(adopted, info.ID) {
				continue
			}
			lines = append(lines, describe(info))
		}
		if len(lines) == 0 {
			return "No background task.", nil
		}
		return strings.Join(lines, "\n"), nil
	}
	if args.ID == nil {
		return "", fmt.Errorf("Give the task's id")
	}
	tasks.mu.Lock()
	task := tasks.find(*args.ID)
	tasks.mu.Unlock()
	if task == nil {
		return "", fmt.Errorf("No background task %s (only the last %d ended tasks are kept)", *args.ID, maxEndedTasks)
	}
	tokens := 10000
	if args.MaxTokens != nil {
		tokens = min(50000, max(1000, *args.MaxTokens))
	}
	// read is the task's state and output, remembered as read.
	read := func() string {
		tasks.mu.Lock()
		info := task.info
		task.read = task.output.Total()
		tasks.mu.Unlock()
		return describe(info) + "\n" + headAndTail(task.output.String(), tokens)
	}
	switch args.Action {
	case "wait":
		seconds := 300
		if args.WaitSeconds != nil {
			seconds = min(600, max(1, *args.WaitSeconds))
		}
		tasks.mu.Lock()
		running := task.info.Running
		if running {
			task.waiters++
		}
		tasks.mu.Unlock()
		if !running {
			return read(), nil
		}
		timer := time.NewTimer(time.Duration(seconds) * time.Second)
		defer timer.Stop()
		select {
		case <-task.done:
			return read(), nil
		case <-ctx.Done():
		case <-timer.C:
		}
		tasks.mu.Lock()
		task.waiters--
		ended := !task.info.Running
		tasks.mu.Unlock()
		if ended { // it ended as the wait gave up: its end is here, not in a wake
			return read(), nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return fmt.Sprintf("Still running after %ds of waiting.\n", seconds) + read(), nil
	case "output":
		tasks.mu.Lock()
		unchanged := task.info.Running && task.read > 0 && task.output.Total() == task.read
		info := task.info
		tasks.mu.Unlock()
		if unchanged {
			return describe(info) + "\nNo new output since your last read. Use action wait to block until it ends instead of reading again.", nil
		}
		return read(), nil
	case "stop":
		if !tasks.Stop(*args.ID) {
			return "Task " + *args.ID + " was not running.", nil
		}
		return "Stopping task " + *args.ID + ".", nil
	}
	return "", fmt.Errorf("Unknown action %q", args.Action)
}

// shellTimeout is the shell tool's limit: 60 seconds unless the model sets
// timeout_ms, up to 10 minutes; longer work runs in the background.
func shellTimeout(milliseconds *int) time.Duration {
	if milliseconds == nil {
		return 60 * time.Second
	}
	return time.Duration(min(600000, max(1000, *milliseconds))) * time.Millisecond
}

// startBackground prepares and starts an approved command as a task.
func startBackground(ctx context.Context, tasks *BackgroundTasks, root, dir, title, command string, sandboxed bool) (string, error) {
	if tasks == nil {
		return "", fmt.Errorf("Background tasks are not attached to this conversation")
	}
	// The task outlives the turn: its context is not the turn's.
	taskCtx, cancel := context.WithCancel(context.Background())
	cmd := platform.ShellCommand(taskCtx, command)
	platform.WorkspaceCommandIn(cmd, root, dir, platform.WorkspaceYOLO(ctx))
	platform.ApplyProjectEnv(ctx, cmd)
	if sandboxed {
		if err := platform.SandboxCommand(cmd, root); err != nil {
			cancel()
			return "", err
		}
	}
	platform.PrepareProcess(cmd)
	cmd.Cancel = func() error { return platform.KillProcessTree(cmd) }
	cmd.WaitDelay = 2 * time.Second
	begin := func(output io.Writer) (func() (int, error), error) {
		cmd.Stdout, cmd.Stderr = output, output
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		platform.OOMFirst(cmd)
		return func() (int, error) {
			err := cmd.Wait()
			return cmd.ProcessState.ExitCode(), err
		}, nil
	}
	id, err := tasks.start(begin, func() { platform.KillProcessTree(cmd) }, title, command, cancel)
	if err != nil {
		return "", err
	}
	return backgroundStarted(id, command) + "\nWorking directory: " + dir, nil
}

func backgroundStarted(id, command string) string {
	return "Started background task " + id + ": $ " + command + "\nIt has no time limit. To wait for it, call background_task with action wait (not sleep, not repeated output reads); you are also told when it ends while you do something else. Read it meanwhile with action output, stop it with action stop."
}

// startMachineBackground starts an approved command on the machine as a
// task: stopping it ends the command and what it started there.
func startMachineBackground(ctx context.Context, tasks *BackgroundTasks, machine Machine, root, title, command string) (string, error) {
	if tasks == nil {
		return "", fmt.Errorf("Background tasks are not attached to this conversation")
	}
	// The task outlives the turn, but keeps the project's variables.
	taskCtx, cancel := context.WithCancel(context.Background())
	taskCtx = platform.WithProjectEnvPairs(taskCtx, platform.ProjectEnv(ctx))
	begin := func(output io.Writer) (func() (int, error), error) {
		return machine.Start(taskCtx, root, command, output)
	}
	id, err := tasks.start(begin, nil, title, command, cancel)
	if err != nil {
		return "", err
	}
	return backgroundStarted(id, command), nil
}

// Output is a task's state and the end of its output, at most limit bytes
// cut at a line start, for the task's own tab.
func (tasks *BackgroundTasks) Output(id string, limit int) (BackgroundTaskInfo, string, bool) {
	if tasks == nil {
		return BackgroundTaskInfo{}, "", false
	}
	tasks.mu.Lock()
	task := tasks.find(id)
	tasks.mu.Unlock()
	if task == nil {
		return BackgroundTaskInfo{}, "", false
	}
	tasks.mu.Lock()
	info, file := task.info, task.file
	tasks.mu.Unlock()
	if file != "" {
		text := fileTail(file, int64(limit))
		if len(text) >= limit {
			text = fromLineStart(text)
		}
		return info, strings.ToValidUTF8(text, ""), true
	}
	task.output.mu.Lock()
	text := ""
	if task.output.buffer.total <= limit {
		text = task.output.buffer.String()
	} else {
		text = fromLineStart(task.output.buffer.last(limit)) // without making the whole of it
	}
	task.output.mu.Unlock()
	text = strings.ToValidUTF8(text, "")
	return info, text, true
}

// fromLineStart drops a cut text's first, partial line, unless it is all
// there is.
func fromLineStart(text string) string {
	if cut := strings.IndexByte(text, '\n'); cut >= 0 && cut < len(text)-1 {
		return text[cut+1:]
	}
	return text
}

// BackgroundTaskOf is the background task a tool call is about: the one a
// command started (its result says "Started background task N"), or the
// one background_task followed. "" when none.
func BackgroundTaskOf(tool, args, result string) string {
	if tool == "background_task" {
		var call struct{ ID *string }
		if json.Unmarshal([]byte(args), &call) == nil && call.ID != nil {
			return *call.ID
		}
		return ""
	}
	rest, ok := strings.CutPrefix(result, "Started background task ")
	end := ":"
	if !ok { // Claude Code's words
		if rest, ok = strings.CutPrefix(result, "Command running in background with ID: "); !ok {
			return ""
		}
		end = "."
	}
	id, _, ok := strings.Cut(rest, end)
	if !ok || id == "" || strings.ContainsAny(id, " \n") {
		return ""
	}
	return id
}
