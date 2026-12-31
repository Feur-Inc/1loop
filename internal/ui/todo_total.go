// SPDX-License-Identifier: MPL-2.0

package ui

// The task list's total time, beside the count of tasks done
// (agent/todo_time.go says what it counts).

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

// totalClock is the total's place among a list's clocks, kept by task ID.
const totalClock = ""

const taskTotalTip = "How long the agent worked on this list\nSteps done at the same time count once.\nWaits for you or for a usage limit are not counted,\nnor is the time 1loop is closed."

// taskTotal draws a list's total, its clock kept in times; nothing for nil.
func taskTotal(total *agent.TodoTime, times map[string]*canvas.Text, tips *tipLayer) fyne.CanvasObject {
	if total == nil {
		return layout.NewSpacer()
	}
	clock := textLine(taskTotalText(total, time.Now()), 12.5, colMuted)
	clock.Alignment = fyne.TextAlignTrailing
	times[totalClock] = clock
	// Its room is as wide as the widest clock, the text at its right end: the
	// line stays put while it counts.
	return container.NewStack(spacer(widestClock(12.5, " total · "), 0), clock, newTipArea(tips, taskTotalTip))
}

func taskTotalText(total *agent.TodoTime, now time.Time) string {
	return taskTime(total.Spent(now)) + " total · "
}

// tickTaskTotal moves a list's total on.
func tickTaskTotal(times map[string]*canvas.Text, total *agent.TodoTime, now time.Time) {
	clock := times[totalClock]
	if clock == nil || total == nil {
		return
	}
	if text := taskTotalText(total, now); text != clock.Text {
		clock.Text = text
		clock.Refresh()
	}
}

// tipArea lies over what it explains: a hint shows while it is hovered.
type tipArea struct {
	widget.BaseWidget
	tips *tipLayer
	text string
}

func newTipArea(tips *tipLayer, text string) *tipArea {
	area := &tipArea{tips: tips, text: text}
	area.ExtendBaseWidget(area)
	return area
}

func (area *tipArea) MouseIn(*desktop.MouseEvent) {
	if area.tips != nil {
		area.tips.show(area, area.text)
	}
}
func (area *tipArea) MouseMoved(*desktop.MouseEvent) {}
func (area *tipArea) MouseOut() {
	if area.tips != nil {
		area.tips.hide()
	}
}

func (area *tipArea) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}
