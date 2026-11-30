// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// Every clock a task shows fits the room kept for it: the task's text keeps
// its width, and its line breaks, while the clock counts.
func TestTaskClockFitsItsRoom(t *testing.T) {
	test.NewTempApp(t)
	room := taskClockWidth()
	start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	for _, seconds := range []int{0, 7, 59, 187, 182, 599, 3599, 3600, 3*3600 + 47*60, 99*3600 + 59*60} {
		item := agent.TodoItem{StartedAt: &start}
		text := taskElapsed(item, start.Add(time.Duration(seconds)*time.Second))
		if width := textSize(text, 11.5, fyne.TextStyle{}).Width; width > room {
			t.Errorf("%q is %.1f wide, the room %.1f", text, width, room)
		}
	}
}
