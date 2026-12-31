// SPDX-License-Identifier: MPL-2.0

package ui

// The chat's background tasks, at the end of its Tasks tab: what 1loop,
// Claude Code or Antigravity run behind the conversation, each with its
// title, its state and Stop. A click opens the task in a tab of its own
// (background_page.go). An ended one leaves the list after a few minutes
// (agent.EndedTaskShown).

import (
	"fmt"
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
)

// backgroundState is a task's state in a few words, with how long it ran.
func backgroundState(task agent.BackgroundTaskInfo, now time.Time) (status, state string) {
	if task.Running {
		return "in_progress", "Running · " + now.Sub(task.Started).Round(time.Second).String()
	}
	took := task.Ended.Sub(task.Started).Round(time.Second).String()
	switch {
	case task.Ended.IsZero(): // it left the list before its end was read
		return "pending", "Ended"
	case task.Stopped:
		return "pending", "Stopped after " + took
	case task.ExitCode == 0:
		return "completed", "Done in " + took
	}
	return "pending", fmt.Sprintf("Failed with code %d after %s", task.ExitCode, took)
}

// backgroundList is the list as drawn, to follow its running tasks without
// drawing the tab again.
type backgroundList struct{ rows []*backgroundRow }

type backgroundRow struct {
	task  agent.BackgroundTaskInfo
	state *canvas.Text
}

// drawBackgroundTasks adds the tasks to box, the newest first.
func drawBackgroundTasks(box *fyne.Container, tasks []agent.BackgroundTaskInfo, open, stop func(id string)) *backgroundList {
	list := &backgroundList{}
	if len(tasks) == 0 {
		return list
	}
	title := textLine("Background", 16, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	box.Add(padded(22, 6, 0, 0, title))
	now := time.Now()
	for i := len(tasks) - 1; i >= 0; i-- {
		task := tasks[i]
		status, state := backgroundState(task, now)
		row := &backgroundRow{task: task, state: textLine(state, 11.5, colMuted)}
		show := func() { open(task.ID) }
		chevron := newIconButton(iconChevronRight, color.NRGBA{}, colMuted, show)
		chevron.iconPx, chevron.padPx = 14, 3
		var action fyne.CanvasObject = layout.NewSpacer()
		if task.Running && !task.Silent {
			action = newRow("Stop", iconStop, styleChip, func() { stop(task.ID) })
		}
		words := container.NewStack(container.NewVBox(newFitLabel(task.Name(), 13.5, colText), row.state), newTapArea(show))
		mark := newTaskMark(status, func() bool { return false })
		list.rows = append(list.rows, row)
		box.Add(padded(7, 7, 0, 0, container.NewBorder(nil, nil, container.NewVBox(mark), container.NewHBox(container.NewCenter(action), container.NewCenter(chevron)),
			padded(1, 0, 12, 8, words))))
	}
	return list
}

// tick moves the running tasks' time.
func (list *backgroundList) tick(now time.Time) {
	if list == nil {
		return
	}
	for _, row := range list.rows {
		if !row.task.Running {
			continue
		}
		if _, state := backgroundState(row.task, now); state != row.state.Text {
			row.state.Text = state
			row.state.Refresh()
		}
	}
}

// addBackgroundTasks lists the chat's background tasks under its planned
// ones, each with its own Stop (the chat's Stop leaves 1loop's running).
func (panel *toolPanel) addBackgroundTasks(tab *panelTab, chat *conversation) {
	tab.background = nil
	if chat == nil {
		return
	}
	tab.background = drawBackgroundTasks(tab.todoView, chat.tasks.Shown(),
		func(id string) { panel.openBackground(chat, id) }, func(id string) { chat.tasks.Stop(id) })
}

// tickBackground follows the running tasks in the tab shown: their list, or
// one of them.
func (panel *toolPanel) tickBackground() {
	if panel.active < 0 || panel.active >= len(panel.tabs) || panel.target == 0 {
		return
	}
	tab := panel.tabs[panel.active]
	tab.background.tick(time.Now())
	if tab.kind == "task" && tab.task.task.Running && panel.owner != nil {
		tab.task.read(panel.owner.tasks)
	}
}
