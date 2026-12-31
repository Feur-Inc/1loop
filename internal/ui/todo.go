// SPDX-License-Identifier: MPL-2.0

package ui

// The task list's tab in the side panel, each task with its ring.

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

// openTasks shows a chat's tasks in the side panel: a task list update in
// the conversation opens them, rather than the call's arguments (#612). A
// server chat's tasks are the server's tab.
func (ui *desktopUI) openTasks(chat *conversation) {
	if chat != nil && chat.server != nil {
		chat.server.showTab("todo")
		return
	}
	ui.panel.of(chat).openTodo()
}

func (panel *toolPanel) openTodo() {
	for i, tab := range panel.tabs {
		if tab.kind == "todo" {
			panel.choose(i)
			panel.unfold()
			return
		}
	}
	panel.tabs = append(panel.tabs, panel.todoTab(panel.owner))
	panel.todoChanged(panel.owner)
	panel.choose(len(panel.tabs) - 1)
	panel.unfold()
}

func (panel *toolPanel) todoTab(chat *conversation) panelTab {
	view := container.NewVBox()
	footer := container.NewVBox()
	return panelTab{kind: "todo", title: "Tasks", icon: iconCheck, todoChat: chat, todoView: view, todoContext: footer,
		content: container.NewBorder(nil, padded(12, 14, 18, 18, footer), nil, nil, newKineticVScroll(padded(16, 18, 18, 18, view)))}
}

// todoChanged draws a chat's task list again in its tab, when the panel on
// screen is that chat's.
//
// Each task carries the 1loop ring as its mark: an empty grey ring while it
// waits, the ring turning with its dot while the agent works on it, the
// ring closed around a tick once it is done.
func (panel *toolPanel) todoChanged(chat *conversation) {
	panel = panel.of(chat)
	panel.ui.remote.metaChanged(chat) // the phone shows the list too
	if chat != panel.owner {
		return // drawn when its chat comes back on screen
	}
	for n := range panel.tabs {
		tab := &panel.tabs[n]
		if tab.kind != "todo" {
			continue
		}
		tab.todoChat = chat
		box := tab.todoView
		tab.todoTimes = map[string]*canvas.Text{}
		box.Objects = nil
		for _, mark := range tab.todoMarks {
			mark.stop()
		}
		tab.todoMarks = nil
		var items []agent.TodoItem
		var total *agent.TodoTime
		if chat != nil {
			items, total = chat.Todo.Snapshot(), chat.Todo.Time()
		}
		live := func() bool { // the ring only turns where it is seen, while the agent works
			return panel.owner == chat && chat != nil && chat.run != nil && panel.shown > 0 &&
				panel.active >= 0 && panel.active < len(panel.tabs) && panel.tabs[panel.active].todoView == box
		}
		tab.goalClock = nil
		if chat != nil { // the goal first, as Codex shows it above the plan (#444)
			tab.goalClock = drawGoalCard(box, chat.Goal.Snapshot(), func(command string) { panel.ui.goalButton(chat, command) })
		}
		tab.todoMarks = drawTaskList(box, items, live, tab.todoTimes, total, panel.ui.tips)
		panel.addBackgroundTasks(box, chat)
		panel.addSubchats(box, chat)
		box.Refresh()
	}
	panel.refreshTodoStatus()
}

// drawTaskList adds a task list to box: its title, its total time (nil: none
// to show), how many are done with a line that fills, then each task with its
// mark, its text and its clock, kept in times by task. The desktop's chats and a server's (#542) both
// draw theirs with it; the marks it returns are stopped before a redraw.
func drawTaskList(box *fyne.Container, items []agent.TodoItem, live func() bool, times map[string]*canvas.Text, total *agent.TodoTime, tips *tipLayer) []*taskMark {
	done := 0
	for _, item := range items {
		if item.Status == "completed" {
			done++
		}
	}
	title := textLine("Tasks", 16, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	if len(items) == 0 {
		box.Add(title)
		box.Add(padded(8, 0, 0, 0, plainFlow("No tasks yet. The agent lists and ticks them off here.", 13, colMuted)))
		return nil
	}
	// The whole list at a glance: how many are done, and a line that fills.
	track, fill := canvas.NewRectangle(colBorder), canvas.NewRectangle(colAmber)
	track.CornerRadius, fill.CornerRadius = 1.5, 1.5
	progress := container.New(progressLayout{float32(done) / float32(len(items))}, track, fill)
	count := textLine(fmt.Sprintf("%d of %d done", done, len(items)), 12.5, colMuted)
	box.Add(container.NewBorder(nil, nil, title, container.New(layout.NewCustomPaddedHBoxLayout(0), taskTotal(total, times, tips), count)))
	box.Add(padded(10, 12, 0, 0, progress))
	var marks []*taskMark
	for _, item := range items {
		ink, style := color.Color(colText), fyne.TextStyle{}
		switch item.Status {
		case "completed":
			ink = colMuted
		case "in_progress":
			style.Bold = true
		}
		text := plainFlow(item.Text, 13.5, ink)
		text.bold = style.Bold
		mark := newTaskMark(item.Status, live)
		marks = append(marks, mark)
		clock := textLine(taskElapsed(item, time.Now()), 11.5, colMuted)
		times[item.ID] = clock
		// The clock keeps one width while it counts: the text's line breaks stay put.
		slot := container.NewStack(spacer(taskClockWidth(), 0), container.NewHBox(layout.NewSpacer(), clock))
		box.Add(padded(7, 7, 0, 0, container.NewBorder(nil, nil, container.NewVBox(mark), container.NewVBox(slot), padded(1, 0, 12, 8, text))))
	}
	return marks
}

// addBackgroundTasks lists the chat's background commands under its tasks,
// each with its own Stop (the chat's Stop leaves them running).
func (panel *toolPanel) addBackgroundTasks(box *fyne.Container, chat *conversation) {
	if chat == nil {
		return
	}
	tasks := chat.tasks.Snapshot()
	if len(tasks) == 0 {
		return
	}
	title := textLine("Background", 16, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	box.Add(padded(22, 6, 0, 0, title))
	for i := len(tasks) - 1; i >= 0; i-- { // the newest first
		task := tasks[i]
		status, state := "in_progress", "Running since "+task.Started.Format("15:04")
		switch {
		case task.Running:
		case task.Stopped:
			status, state = "pending", "Stopped"
		case task.ExitCode == 0:
			status, state = "completed", "Done in "+task.Ended.Sub(task.Started).Round(time.Second).String()
		default:
			status, state = "pending", fmt.Sprintf("Failed with code %d", task.ExitCode)
		}
		mark := newTaskMark(status, func() bool { return false })
		command := backgroundCommand(task.Command, panel.openCommands, task.ID, func() { panel.todoChanged(chat) })
		var action fyne.CanvasObject = layout.NewSpacer()
		if task.Running {
			id := task.ID
			action = newRow("Stop", iconStop, styleChip, func() { chat.tasks.Stop(id) })
		}
		box.Add(padded(7, 7, 0, 0, container.NewBorder(nil, nil, container.NewVBox(mark), container.NewVBox(action),
			padded(1, 0, 12, 8, container.NewVBox(command, textLine(state, 11.5, colMuted))))))
	}
}

// backgroundCommand is a background command on one line, cut to the space
// it gets, with a chevron that shows it in full when it does not fit. Which
// ones are open is kept in open, by task, across the list's redraws.
func backgroundCommand(command string, open map[string]bool, id string, redraw func()) fyne.CanvasObject {
	toggle := func() {
		open[id] = !open[id]
		redraw()
	}
	if open[id] {
		less := newIconButton(iconChevron, color.NRGBA{}, colMuted, toggle)
		less.iconPx, less.padPx = 14, 3
		return container.NewBorder(nil, nil, nil, container.NewVBox(less), plainFlow("$ "+command, 13, colText))
	}
	more := newIconButton(iconChevronRight, color.NRGBA{}, colMuted, toggle)
	more.iconPx, more.padPx = 14, 3
	summary := "$ " + strings.Join(strings.Fields(command), " ")
	line := newFitLabel(summary, 13, colText)
	return container.New(&foldLayout{full: summary, folded: strings.Contains(strings.TrimSpace(command), "\n")},
		container.NewStack(line, newTapArea(toggle)), more)
}

// foldLayout lays a one-line summary out with its chevron, which only
// shows when the summary leaves something out.
type foldLayout struct {
	full   string
	folded bool // the summary is the command's lines joined: never all of it
}

func (layoutSpec *foldLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(objects[0].MinSize().Width+objects[1].MinSize().Width, fyne.Max(objects[0].MinSize().Height, objects[1].MinSize().Height))
}

func (layoutSpec *foldLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	line, chevron := objects[0], objects[1]
	if !layoutSpec.folded && textSize(layoutSpec.full, 13, fyne.TextStyle{}).Width <= size.Width {
		chevron.Hide()
		line.Move(fyne.Position{})
		line.Resize(size)
		return
	}
	chevron.Show()
	side := chevron.MinSize()
	line.Move(fyne.Position{})
	line.Resize(fyne.NewSize(size.Width-side.Width, size.Height))
	chevron.Move(fyne.NewPos(size.Width-side.Width, (size.Height-side.Height)/2))
	chevron.Resize(side)
}

// progressLayout draws a thin line filled up to a share of its width.
type progressLayout struct{ share float32 }

func (layoutSpec progressLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(40, 3) }
func (layoutSpec progressLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	objects[0].Resize(fyne.NewSize(size.Width, 3))
	objects[1].Resize(fyne.NewSize(size.Width*layoutSpec.share, 3))
}

// taskMark is the 1loop ring as a task's mark, drawn from the same layers
// as the work ring (branding.go) at the mark's own size.
type taskMark struct {
	widget.BaseWidget
	status string
	live   func() bool
	image  *canvas.Image
	anim   *fyne.Animation
	px     int
	drawn  time.Time
}

const taskMarkSize = 20

var taskArt = map[int]*ringArt{} // the ring's layers, by size in pixels

func newTaskMark(status string, live func() bool) *taskMark {
	mark := &taskMark{status: status, live: live, image: canvas.NewImageFromImage(nil)}
	mark.image.FillMode = canvas.ImageFillContain
	mark.ExtendBaseWidget(mark)
	return mark
}

func (mark *taskMark) art() *ringArt {
	px := devicePixels(fyne.CurrentApp().Driver().CanvasForObject(mark), taskMarkSize)
	if px <= 0 {
		px = 2 * taskMarkSize // not on a window yet: right on a dense screen
	}
	mark.px = px
	if taskArt[px] == nil {
		taskArt[px] = newRingArt(px)
	}
	return taskArt[px]
}

// draw composes the mark. The turning ring follows the clock, not the mark:
// a list drawn again in the middle of a turn goes on from the same angle.
func (mark *taskMark) draw() {
	art := mark.art()
	out := image.NewNRGBA(image.Rect(0, 0, art.px, art.px))
	layer := func(src image.Image) { draw.Draw(out, out.Bounds(), src, image.Point{}, draw.Over) }
	switch mark.status {
	case "completed":
		layer(art.full(brandHex))
		layer(art.icon("done", 1))
	case "in_progress":
		angle := 0.0
		if mark.live() {
			angle = float64(time.Now().UnixNano()%int64(1100*time.Millisecond)) / float64(1100*time.Millisecond) * 360
		}
		layer(art.open(angle))
		layer(art.dot(angle))
	default:
		layer(art.full("#3A3A3A"))
	}
	mark.image.Image = out
	mark.image.Refresh()
}

func (mark *taskMark) CreateRenderer() fyne.WidgetRenderer {
	mark.draw()
	if mark.status == "in_progress" {
		mark.anim = fyne.NewAnimation(time.Second, func(float32) {
			if now := time.Now(); mark.live() && now.Sub(mark.drawn) >= 30*time.Millisecond {
				mark.drawn = now
				mark.draw()
			}
		})
		mark.anim.RepeatCount = fyne.AnimationRepeatForever
		mark.anim.Start()
	}
	return &taskMarkRenderer{mark}
}

func (mark *taskMark) stop() {
	if mark.anim != nil {
		mark.anim.Stop()
		mark.anim = nil
	}
}

type taskMarkRenderer struct{ taskMark *taskMark }

func (renderer *taskMarkRenderer) MinSize() fyne.Size { return fyne.NewSquareSize(taskMarkSize) }
func (renderer *taskMarkRenderer) Layout(size fyne.Size) {
	renderer.taskMark.image.Resize(fyne.NewSquareSize(taskMarkSize))
	if px := devicePixels(fyne.CurrentApp().Driver().CanvasForObject(renderer.taskMark), taskMarkSize); px > 0 && px != renderer.taskMark.px {
		renderer.taskMark.draw() // now on a window: at its real density
	}
}

func (renderer *taskMarkRenderer) Refresh() { renderer.taskMark.draw() }
func (renderer *taskMarkRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{renderer.taskMark.image}
}

func (renderer *taskMarkRenderer) Destroy() { renderer.taskMark.stop() }

// taskClockWidth is the room of a task's clock: as wide as the widest
// clock it can show. Its digits are not all as wide ("3 min 07 s" is wider
// than "3 min 02 s"): a room fit to one of them moved the task's text at
// each second, and its line breaks with it.
func taskClockWidth() float32 { return widestClock(11.5, "") }

// widestClock is the width of the widest clock of that size, with suffix.
func widestClock(size float32, suffix string) float32 {
	widest := float32(0)
	for digit := '0'; digit <= '9'; digit++ {
		d := string(digit)
		for _, text := range []string{d + d + " min " + d + d + " s", d + d + " h " + d + d + " min"} {
			widest = max(widest, textSize(text+suffix, size, fyne.TextStyle{}).Width)
		}
	}
	return float32(math.Ceil(float64(widest)))
}

func taskElapsed(item agent.TodoItem, now time.Time) string {
	if item.StartedAt == nil {
		return ""
	}
	end := now
	if item.CompletedAt != nil {
		end = *item.CompletedAt
	}
	return taskTime(end.Sub(*item.StartedAt))
}

// taskTime is a task's time, or the whole list's.
func taskTime(spent time.Duration) string {
	seconds := max(0, int(spent.Seconds()))
	if seconds >= 3600 {
		return fmt.Sprintf("%d h %02d min", seconds/3600, (seconds%3600)/60)
	}
	return fmt.Sprintf("%d min %02d s", seconds/60, seconds%60)
}

// tickTodoClocks is the once-a-second tick: only the tasks' clocks move.
// The context overview is not rebuilt here: building it asks every MCP
// server for its tools (a failing one is retried every 30 s, its connection
// blocking the interface), so its rows came and went at that interval (#487).
// Events that change the numbers call refreshTodoStatus.
func (panel *toolPanel) tickTodoClocks() { panel.refreshTodoStatus(false) }

func (panel *toolPanel) refreshTodoStatus(rebuild ...bool) {
	if panel.active < 0 || panel.active >= len(panel.tabs) || panel.target == 0 {
		return
	}
	tab := &panel.tabs[panel.active]
	if tab.kind != "todo" || tab.todoContext == nil {
		return
	}
	now := time.Now()
	if panel.owner != nil {
		tickGoalClock(tab.goalClock, panel.owner.Goal.Snapshot())
		tickTaskTotal(tab.todoTimes, panel.owner.Todo.Time(), now)
		for _, item := range panel.owner.Todo.Snapshot() {
			if clock := tab.todoTimes[item.ID]; clock != nil {
				value := taskElapsed(item, now)
				if value != clock.Text {
					clock.Text = value
					clock.Refresh()
				}
			}
		}
	}
	cfg := panel.ui.cfg
	state := ""
	if panel.owner != nil {
		cfg = panel.owner.Config
		if panel.owner.run != nil {
			state = panel.owner.run.turn.mark
		}
	}
	if len(rebuild) > 0 && !rebuild[0] && tab.todoContextText != "" {
		return
	}
	text := agent.TaskContextText(cfg, panel.ui.contextUsed, panel.ui.contextWindow, panel.ui.classicCompaction, state)
	if panel.owner != nil && panel.owner.run == nil && panel.owner.Compaction.Interrupted() != nil {
		text += "\nA compaction was interrupted: it goes on with the next message."
	}
	usage := panel.ui.contextUsage(panel.owner)
	if tab.todoUsage == nil {
		tab.todoUsage = &contextUsageState{}
	}
	// The breakdown replaces the first line (Context · % · tokens); the
	// compaction lines stay under it.
	spent := ""
	if panel.owner != nil {
		spent = panel.ui.usage.ChatSpend(panel.ui.prices, panel.owner.ID).Text()
	}
	key := text + spent + fmt.Sprintf("%v", *tab.todoUsage)
	if usage != nil {
		key += fmt.Sprintf("%v", *usage)
	}
	if key != tab.todoContextText {
		tab.todoContextText = key
		rule := canvas.NewRectangle(colBorderSoft)
		rule.SetMinSize(fyne.NewSize(0, 1))
		tab.todoContext.Objects = []fyne.CanvasObject{rule}
		lines := strings.Split(text, "\n")
		if usage != nil {
			tab.todoContext.Objects = append(tab.todoContext.Objects, padded(2, 4, 0, 0, contextUsageView(usage, tab.todoUsage, nil, func() { panel.refreshTodoStatus() })))
			lines = lines[1:]
		}
		for _, line := range lines {
			tab.todoContext.Objects = append(tab.todoContext.Objects, plainFlow(line, 12, colMuted))
		}
		if spent != "" {
			tab.todoContext.Objects = append(tab.todoContext.Objects, plainFlow(spent, 12, colMuted))
		}
		tab.todoContext.Refresh()
	}
}
