// SPDX-License-Identifier: MPL-2.0

package agent

// Claude Code's own background tasks in the panels' list: commands started
// with run_in_background, monitors, subagents. Its stream says which run
// (background_tasks_changed), the call each came from (task_started), the
// file its output goes to (the call's result) and how it ended
// (task_notification).

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// claudeTask is one entry of background_tasks_changed.
type claudeTask struct {
	ID          string `json:"task_id"`
	Type        string `json:"task_type"`
	Description string `json:"description"`
	Started     int64  `json:"start_time"` // Unix ms
}

type claudeTasks struct {
	tasks  *BackgroundTasks
	starts map[string]string // the command of each task started, for one sent to the background later
	files  map[string]string // where each writes, said before or after it is listed
	stops  chan string       // tasks the user stops, for the run's loop to tell Claude Code
}

// changed follows the list of what runs in the background.
func (tracked *claudeTasks) changed(running []claudeTask) {
	now := map[string]bool{}
	for _, task := range running {
		now[task.ID] = true
		info := BackgroundTaskInfo{ID: task.ID, Title: task.Description, Command: task.Description, Described: true}
		if task.Started > 0 {
			info.Started = time.UnixMilli(task.Started)
		}
		if command := tracked.starts[task.ID]; command != "" {
			info.Command, info.Described = command, false
		}
		id := task.ID
		tracked.tasks.Adopt(info, func() {
			select {
			case tracked.stops <- id:
			default:
			}
		})
		tracked.tasks.AdoptedFile(id, tracked.files[id])
	}
	// Gone from the list with no word of its end.
	for _, id := range tracked.tasks.adoptedRunning() {
		if !now[id] {
			tracked.tasks.AdoptedGone(id)
		}
	}
}

// started notes the command a task runs, "" for another kind. Claude Code
// says it of a command in the foreground too: only a listed one is in the
// panels.
func (tracked *claudeTasks) started(id, command string) {
	tracked.starts[id] = command
	if slices.Contains(tracked.tasks.adoptedRunning(), id) {
		tracked.tasks.Adopt(BackgroundTaskInfo{ID: id, Command: command}, nil)
	}
}

// result reads where a background command writes from its call's result.
func (tracked *claudeTasks) result(raw json.RawMessage) {
	var result struct {
		ID   string `json:"backgroundTaskId"`
		Path string `json:"backgroundOutputPath"`
	}
	if json.Unmarshal(raw, &result) == nil && result.ID != "" {
		tracked.files[result.ID] = result.Path
		tracked.tasks.AdoptedFile(result.ID, result.Path)
	}
}

var claudeExitCode = regexp.MustCompile(`exit code (-?\d+)`)

// ended reads how a task ended: its status, and the exit code its summary
// gives a command.
func (tracked *claudeTasks) ended(event claudeEvent) {
	delete(tracked.starts, event.TaskID)
	delete(tracked.files, event.TaskID)
	tracked.tasks.AdoptedFile(event.TaskID, event.OutputFile)
	code := 0
	if match := claudeExitCode.FindStringSubmatch(event.Summary); match != nil {
		code, _ = strconv.Atoi(match[1])
	} else if event.Status == "failed" {
		code = 1
	}
	tracked.tasks.EndAdopted(event.TaskID, code, event.Status == "stopped" || event.Status == "killed", "")
}
