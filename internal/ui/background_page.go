// SPDX-License-Identifier: MPL-2.0

package ui

// A background task's own tab: its title and state, its whole command to
// read or copy, and the end of its output, followed while it runs. It stays
// readable once the task has left the list.

import (
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

type backgroundPage struct {
	ui       *desktopUI
	task     agent.BackgroundTaskInfo
	stop     func()
	view     fyne.CanvasObject
	scroll   *kineticScroll
	box      *fyne.Container // the head, the command, the output
	head     *fyne.Container
	state    *canvas.Text
	command  *fyne.Container
	output   *fyne.Container
	wells    []*outputView
	written  *outputView // the output's
	selected *selectLayer
	text     string // the output as shown
	reading  bool   // asked to the server, not answered yet
	complete bool   // read after the task's end: it changes no more
}

func newBackgroundPage(ui *desktopUI, task agent.BackgroundTaskInfo, stop func()) *backgroundPage {
	page := &backgroundPage{ui: ui, stop: stop, head: container.NewStack(), command: container.NewStack(), output: container.NewStack()}
	page.box = container.New(placedLayout{layout.NewVBoxLayout(), page.place}, page.head, page.command, page.output)
	page.scroll = newKineticVScroll(padded(16, 20, 18, 18, page.box))
	page.scroll.OnScrolled = func(fyne.Position) { page.place() }
	page.view = page.scroll
	page.show(task)
	page.write("", false)
	return page
}

// show draws what is known of the task: its title, state and command.
func (page *backgroundPage) show(task agent.BackgroundTaskInfo) {
	first, before := page.state == nil, page.task
	if !first && before == task {
		return
	}
	page.task = task
	if task.Running {
		page.complete = false
	}
	status, state := backgroundState(task, time.Now())
	page.state = textLine(state, 12.5, colMuted)
	title := plainFlow(task.Name(), 16, colText)
	title.bold = true
	var action fyne.CanvasObject = layout.NewSpacer()
	if task.Running && !task.Silent {
		action = newRow("Stop", iconStop, styleOutline, page.stop)
	}
	mark := newTaskMark(status, func() bool { return false })
	page.head.Objects = []fyne.CanvasObject{container.NewBorder(nil, nil, container.NewVBox(padded(2, 0, 0, 0, mark)), container.NewVBox(action),
		padded(0, 0, 12, 12, container.NewVBox(page.ui.selectable(title), padded(3, 0, 0, 0, page.state))))}
	if first || before.Command != task.Command || before.Described != task.Described {
		page.command.Objects = nil
		if !task.Described && strings.TrimSpace(task.Command) != "" {
			section, well, _ := page.ui.codeSection("Command", func() string { return task.Command }, longCode(task.Command))
			page.command.Objects = []fyne.CanvasObject{padded(14, 0, 0, 0, section)}
			page.wells = append(page.wells, well)
		}
	}
	page.box.Refresh()
}

func longCode(text string) bool { return strings.Count(text, "\n") >= 8 || len(text) > 600 }

// write shows the output so far; read is false until it was asked for.
func (page *backgroundPage) write(output string, read bool) {
	output = strings.TrimRight(output, "\n")
	if page.written != nil {
		if output == "" || output == page.text { // what was shown stays, its source gone
			return
		}
		// The end stays in view for a reader who went there.
		most := page.scroll.Content.MinSize().Height - page.scroll.Size().Height
		follow := most > 1 && page.scroll.Offset.Y >= most-4
		page.text = output
		page.written.setText(output)
		page.selected.changed()
		page.box.Refresh()
		page.scroll.Refresh()
		if follow {
			page.scroll.ScrollToBottom()
		}
		return
	}
	if output != "" {
		page.text = output
		section, well, selected := page.ui.codeSection("Output", func() string { return page.text }, true)
		page.written, page.selected = well, selected
		page.wells = append(page.wells, well)
		page.output.Objects = []fyne.CanvasObject{padded(14, 0, 0, 0, section)}
	} else {
		empty := "No output"
		switch {
		case !read:
			empty = "Loading…"
		case page.task.Running && page.task.Silent:
			empty = "The output comes when the command ends."
		case page.task.Running:
			empty = "No output yet"
		}
		page.output.Objects = []fyne.CanvasObject{padded(14, 0, 0, 0, emptySection("Output", empty))}
	}
	page.box.Refresh()
	page.scroll.Refresh()
}

// fail says why the output could not be read, unless some is shown.
func (page *backgroundPage) fail(problem string) {
	if page.written == nil {
		page.output.Objects = []fyne.CanvasObject{padded(14, 0, 0, 0, emptySection("Output", problem))}
		page.box.Refresh()
	}
}

// place tells each code well which of its rows are in view.
func (page *backgroundPage) place() {
	if page.scroll == nil {
		return
	}
	for _, well := range page.wells {
		if offset, ok := offsetIn(page.scroll.Content, well); ok {
			top := page.scroll.Offset.Y - offset.Y
			well.show(top, top+page.scroll.Size().Height)
		}
	}
}

// tick moves the running task's time.
func (page *backgroundPage) tick(now time.Time) {
	if !page.task.Running {
		return
	}
	if _, state := backgroundState(page.task, now); state != page.state.Text {
		page.state.Text = state
		page.state.Refresh()
	}
}

// gone is for a task that is no longer kept: it has ended, and stays as it
// was last read.
func (page *backgroundPage) gone() {
	if task := page.task; task.Running {
		task.Running = false
		page.show(task)
	}
}

// read shows a task of this computer as it is now.
func (page *backgroundPage) read(tasks *agent.BackgroundTasks) {
	if task, output, ok := tasks.Output(page.task.ID, remoteapi.TaskOutputShown); ok {
		page.show(task)
		page.write(output, true)
	} else {
		page.gone()
	}
	page.tick(time.Now())
}

// backgroundTab is a tab on one of the chat's tasks; ok is false when it is
// no longer kept.
func (panel *toolPanel) backgroundTab(chat *conversation, id string) (tab panelTab, ok bool) {
	task, output, ok := chat.tasks.Output(id, remoteapi.TaskOutputShown)
	if !ok {
		return panelTab{}, false
	}
	page := newBackgroundPage(panel.ui, task, func() { chat.tasks.Stop(id) })
	page.write(output, true)
	return panelTab{kind: "task", ref: id, title: task.Name(), icon: toolGlyph("shell"), content: page.view, task: page}, true
}

// openBackground shows one of a chat's background tasks in its tab.
func (panel *toolPanel) openBackground(chat *conversation, id string) {
	panel = panel.of(chat)
	is := func(tab panelTab) bool { return tab.kind == "task" && tab.ref == id }
	if chat != panel.owner { // another pane's chat: its own tabs get it, for when it has the focus
		state := panel.stateOf(chat)
		at := slices.IndexFunc(state.tabs, is)
		if at < 0 {
			tab, ok := panel.backgroundTab(chat, id)
			if !ok {
				return
			}
			state.tabs = append(state.tabs, tab)
			at = len(state.tabs) - 1
		}
		state.active, state.open = at, true
		panel.renderStrip()
		return
	}
	at := slices.IndexFunc(panel.tabs, is)
	if at < 0 {
		tab, ok := panel.backgroundTab(chat, id)
		if !ok {
			return
		}
		panel.tabs = append(panel.tabs, tab)
		at = len(panel.tabs) - 1
	}
	panel.tabs[at].task.read(chat.tasks)
	panel.choose(at)
	panel.unfold()
}

// backgroundChanged follows the panel's chat when one of its tasks starts,
// is named or ends, in the tabs open on them. Those of a chat not on screen
// too: its task may have left the list by the time it comes back.
func (panel *toolPanel) backgroundChanged(chat *conversation) {
	renamed, tabs := false, panel.tabs
	if chat != panel.owner {
		tabs = panel.stateOf(chat).tabs
	}
	for i := range tabs {
		tab := &tabs[i]
		if tab.kind != "task" || chat == nil {
			continue
		}
		tab.task.read(chat.tasks)
		if name := tab.task.task.Name(); name != tab.title {
			tab.title, renamed = name, true
		}
	}
	if renamed {
		panel.renderStrip()
	}
}
