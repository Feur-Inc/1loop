// SPDX-License-Identifier: MPL-2.0

package ui

// The chat's background tasks, at the end of its Tasks tab: what 1loop,
// Claude Code or Antigravity run behind the conversation, each with its
// state and Stop. A click opens a task: its whole command and the end of
// its output, followed while it runs. An ended one leaves after a few
// minutes (agent.EndedTaskShown).

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// backgroundState is a task's state in a few words, with how long it ran.
func backgroundState(task agent.BackgroundTaskInfo, now time.Time) (status, state string) {
	if task.Running {
		return "in_progress", "Running · " + now.Sub(task.Started).Round(time.Second).String()
	}
	took := task.Ended.Sub(task.Started).Round(time.Second).String()
	switch {
	case task.Stopped:
		return "pending", "Stopped after " + took
	case task.ExitCode == 0:
		return "completed", "Done in " + took
	}
	return "pending", fmt.Sprintf("Failed with code %d after %s", task.ExitCode, took)
}

// backgroundList is the list as drawn, to follow its running tasks without
// drawing the tab again.
type backgroundList struct {
	rows  []*backgroundRow
	focus fyne.CanvasObject // the task to bring into view
}

type backgroundRow struct {
	task    agent.BackgroundTaskInfo
	state   *canvas.Text
	output  *fyne.Container // nil while closed
	shown   string
	reading bool // asked to the server, not answered yet
	read    bool // the whole of it was read from the server: the task had ended
}

// openedTasks are the background tasks opened, by chat: each numbers its own.
type openedTasks map[string]map[string]bool

func (opened openedTasks) of(chat string) map[string]bool {
	if opened[chat] == nil {
		opened[chat] = map[string]bool{}
	}
	return opened[chat]
}

// backgroundActions are what a list needs of its chat.
type backgroundActions struct {
	open   map[string]bool // the tasks opened, by id
	redraw func()
	stop   func(id string)
	focus  string // the task just asked for, "" for none
}

// drawBackgroundTasks adds the tasks to box, the newest first.
func drawBackgroundTasks(box *fyne.Container, tasks []agent.BackgroundTaskInfo, do backgroundActions) *backgroundList {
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
		toggle := func() {
			do.open[task.ID] = !do.open[task.ID]
			do.redraw()
		}
		command := task.Command
		if !task.Described {
			command = "$ " + command
		}
		open := do.open[task.ID]
		icon := iconChevronRight
		var head fyne.CanvasObject = container.NewStack(newFitLabel(strings.Join(strings.Fields(command), " "), 13, colText), newTapArea(toggle))
		if open {
			icon, head = iconChevron, plainFlow(command, 13, colText)
		}
		chevron := newIconButton(icon, color.NRGBA{}, colMuted, toggle)
		chevron.iconPx, chevron.padPx = 14, 3
		var action fyne.CanvasObject = layout.NewSpacer()
		if task.Running && !task.Silent {
			action = newRow("Stop", iconStop, styleChip, func() { do.stop(task.ID) })
		}
		words := container.NewVBox(container.NewBorder(nil, nil, nil, container.NewVBox(chevron), head), row.state)
		mark := newTaskMark(status, func() bool { return false })
		entry := container.NewVBox(container.NewBorder(nil, nil, container.NewVBox(mark), container.NewVBox(action), padded(1, 0, 12, 8, words)))
		if open {
			row.output = container.NewStack()
			row.show("", false)
			entry.Add(padded(6, 0, 32, 0, row.output))
		}
		object := padded(7, 7, 0, 0, entry)
		if task.ID == do.focus {
			list.focus = object
		}
		list.rows = append(list.rows, row)
		box.Add(object)
	}
	return list
}

// show writes an open task's output; read is false until it was asked for.
func (row *backgroundRow) show(output string, read bool) {
	output = strings.TrimRight(output, "\n")
	switch {
	case output != "":
	case !read:
		output = "Loading…"
	case row.task.Running && row.task.Silent:
		output = "The output comes when the command ends."
	case row.task.Running:
		output = "(no output yet)"
	default:
		output = "(no output)"
	}
	if row.output == nil || output == row.shown {
		return
	}
	row.shown = output
	row.output.Objects = []fyne.CanvasObject{surface(codeText(output), colCode, colBorderSoft, 10, 4)}
	row.output.Refresh()
}

// tick moves the running tasks' time.
func (list *backgroundList) tick(now time.Time) (running bool) {
	if list == nil {
		return false
	}
	for _, row := range list.rows {
		if !row.task.Running {
			continue
		}
		running = true
		if _, state := backgroundState(row.task, now); state != row.state.Text {
			row.state.Text = state
			row.state.Refresh()
		}
	}
	return running
}

// openBackground opens a chat's task in its Tasks tab, in view.
func (panel *toolPanel) openBackground(chat *conversation, id string) {
	panel = panel.of(chat)
	panel.openTasks.of(chat.ID)[id], panel.backgroundFocus = true, id
	panel.openTodo()
	panel.todoChanged(chat)
	panel.backgroundFocus = ""
}

// addBackgroundTasks lists the chat's background tasks under its planned
// ones, each with its own Stop (the chat's Stop leaves 1loop's running).
func (panel *toolPanel) addBackgroundTasks(tab *panelTab, chat *conversation) {
	tab.background = nil
	if chat == nil {
		return
	}
	tab.background = drawBackgroundTasks(tab.todoView, chat.tasks.Shown(), backgroundActions{
		open: panel.openTasks.of(chat.ID), focus: panel.backgroundFocus,
		redraw: func() { panel.todoChanged(chat) },
		stop:   func(id string) { chat.tasks.Stop(id) },
	})
	tab.background.readOutputs(chat.tasks)
	if focus, scroll := tab.background.focus, tab.todoScroll; focus != nil && scroll != nil {
		fyne.Do(func() { scrollTo(scroll, focus) }) // once laid out
	}
}

func scrollTo(scroll *kineticScroll, object fyne.CanvasObject) {
	if pos, ok := offsetIn(scroll.Content, object); ok {
		scroll.ScrollToOffset(fyne.NewPos(0, fyne.Max(0, pos.Y-12)))
	}
}

// readOutputs shows what the open tasks wrote so far.
func (list *backgroundList) readOutputs(tasks *agent.BackgroundTasks) {
	for _, row := range list.rows {
		if row.output != nil {
			_, output, _ := tasks.Output(row.task.ID, remoteapi.TaskOutputShown)
			row.show(output, true)
		}
	}
}

// tickBackground follows the running tasks while the Tasks tab is shown.
func (panel *toolPanel) tickBackground() {
	if panel.active < 0 || panel.active >= len(panel.tabs) || panel.target == 0 {
		return
	}
	if tab := panel.tabs[panel.active]; tab.background.tick(time.Now()) && tab.todoChat != nil {
		tab.background.readOutputs(tab.todoChat.tasks)
	}
}
