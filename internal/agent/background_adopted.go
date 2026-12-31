// SPDX-License-Identifier: MPL-2.0

package agent

// Background tasks a CLI harness runs itself. Claude Code and Antigravity
// have their own background commands, which never went through 1loop's shell
// tool: the panels did not list them. A run adopts them here, beside
// 1loop's own, from what the harness says of them.

import (
	"cmp"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// EndedTaskShown is how long an ended task stays in the panels' list.
const EndedTaskShown = 3 * time.Minute

// adoptedOutput is how much of an adopted task's output is kept: its end.
const adoptedOutput = 64 << 10

// Adopt lists a task the harness runs, or completes what is known of it.
// stop asks the harness to end it, nil when it offers no way to.
func (tasks *BackgroundTasks) Adopt(info BackgroundTaskInfo, stop func()) {
	if tasks == nil || info.ID == "" {
		return
	}
	tasks.mu.Lock()
	if task := tasks.find(info.ID); task != nil {
		changed := task.adopted && task.info.Running && info.Command != "" && (info.Command != task.info.Command || info.Described != task.info.Described)
		if changed {
			if info.Command != task.info.Command { // its command said later keeps its title
				info.Title = cmp.Or(info.Title, task.info.Title)
			}
			task.info.Title, task.info.Command, task.info.Described = info.Name(), info.Command, info.Described
		}
		tasks.mu.Unlock()
		if changed {
			tasks.changed()
		}
		return
	}
	info.Title, info.Running, info.Silent = info.Name(), true, stop == nil
	if info.Started.IsZero() {
		info.Started = time.Now()
	}
	tasks.tasks = append(tasks.tasks, &backgroundTask{info: info, adopted: true, kill: stop, done: make(chan struct{})})
	tasks.mu.Unlock()
	tasks.changed()
}

// AdoptedFile says where the harness writes an adopted task's output. Said
// once it ended, the output is read at once: the harness removes the file.
func (tasks *BackgroundTasks) AdoptedFile(id, path string) {
	if tasks == nil || path == "" {
		return
	}
	tasks.mu.Lock()
	task := tasks.find(id)
	late := task != nil && task.adopted && !task.info.Running
	if task != nil && task.adopted && !late {
		task.file = path
	}
	tasks.mu.Unlock()
	if late && task.output.empty() {
		if output := fileTail(path, adoptedOutput); output != "" {
			_, _ = io.WriteString(&task.output, output)
			tasks.changed()
		}
	}
}

// AdoptedGone ends an adopted task its harness no longer lists, without a
// word yet of how it ended: EndAdopted may still say it.
func (tasks *BackgroundTasks) AdoptedGone(id string) {
	if !tasks.EndAdopted(id, 0, false, "") {
		return
	}
	tasks.mu.Lock()
	if task := tasks.find(id); task != nil {
		task.guessed = true
	}
	tasks.mu.Unlock()
}

// EndAdopted ends an adopted task, with its output when the harness gave it
// rather than wrote it to a file. False when id is not one that runs.
func (tasks *BackgroundTasks) EndAdopted(id string, code int, stopped bool, output string) bool {
	if tasks == nil {
		return false
	}
	tasks.mu.Lock()
	task := tasks.find(id)
	if task != nil && task.guessed { // it had ended: now it is known how
		task.guessed = false
		task.info.ExitCode, task.info.Stopped = code, task.info.Stopped || stopped
		tasks.mu.Unlock()
		tasks.changed()
		return true
	}
	if task == nil || !task.adopted || !task.info.Running {
		tasks.mu.Unlock()
		return false
	}
	file := task.file
	task.info.Running, task.info.Ended, task.info.ExitCode = false, time.Now(), code
	task.info.Stopped = task.info.Stopped || stopped
	tasks.mu.Unlock()
	if output == "" && file != "" {
		output = fileTail(file, adoptedOutput) // the harness removes it with its session
	}
	_, _ = io.WriteString(&task.output, output[max(0, len(output)-adoptedOutput):])
	tasks.mu.Lock()
	task.file = ""
	tasks.mu.Unlock()
	close(task.done)
	tasks.changed()
	tasks.leaveLater(task)
	return true
}

// EndEveryAdopted ends the adopted tasks still running: their harness ended.
func (tasks *BackgroundTasks) EndEveryAdopted() {
	for _, id := range tasks.adoptedRunning() {
		tasks.EndAdopted(id, 0, true, "")
	}
}

func (tasks *BackgroundTasks) adoptedRunning() []string {
	return tasks.which(func(task *backgroundTask) bool { return task.adopted && task.info.Running })
}

func (tasks *BackgroundTasks) adoptedIDs() []string {
	return tasks.which(func(task *backgroundTask) bool { return task.adopted })
}

func (tasks *BackgroundTasks) which(wanted func(*backgroundTask) bool) (ids []string) {
	if tasks == nil {
		return nil
	}
	tasks.mu.Lock()
	defer tasks.mu.Unlock()
	for _, task := range tasks.tasks {
		if wanted(task) {
			ids = append(ids, task.info.ID)
		}
	}
	return ids
}

// leaveLater takes an ended task off the panels' list after a while. One of
// 1loop's own stays readable by the model (background_task).
func (tasks *BackgroundTasks) leaveLater(task *backgroundTask) {
	time.AfterFunc(tasks.endedShown(), func() {
		if task.adopted {
			tasks.mu.Lock()
			tasks.tasks = slices.DeleteFunc(tasks.tasks, func(other *backgroundTask) bool { return other == task })
			tasks.mu.Unlock()
		}
		tasks.changed()
	})
}

func (tasks *BackgroundTasks) endedShown() time.Duration {
	if tasks != nil && tasks.shownFor > 0 {
		return tasks.shownFor
	}
	return EndedTaskShown
}

// Shown are the tasks the panels list, oldest first: those running, and
// those that ended in the last minutes.
func (tasks *BackgroundTasks) Shown() []BackgroundTaskInfo {
	now := time.Now()
	return slices.DeleteFunc(tasks.Snapshot(), func(info BackgroundTaskInfo) bool {
		return !info.Running && now.Sub(info.Ended) >= tasks.endedShown()
	})
}

// ListedTask is the task of the list a call of the transcript is about, ""
// when none: the one its result names (BackgroundTaskOf) or, for a harness
// whose results name none, the last one with its command.
func ListedTask(tasks []BackgroundTaskInfo, tool, args, result string) string {
	id := BackgroundTaskOf(tool, args, result)
	_, command, _ := ToolArgs(args)
	for _, info := range slices.Backward(tasks) {
		if info.ID == id || id == "" && info.Silent && command != "" && info.Command == command {
			return info.ID
		}
	}
	return ""
}

// fileTail is the end of a file, at most limit bytes.
func fileTail(path string, limit int64) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	if info.Size() > limit {
		if _, err := file.Seek(-limit, io.SeekEnd); err != nil {
			return ""
		}
	}
	data, _ := io.ReadAll(io.LimitReader(file, limit))
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}
