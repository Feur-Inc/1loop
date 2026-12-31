// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// The list's title says its total time, which counts while the agent works,
// stands still otherwise, and never outgrows its room.
func TestTaskTotal(t *testing.T) {
	test.NewTempApp(t)
	start := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	items := []agent.TodoItem{{ID: "1", Text: "One", Status: "completed"}, {ID: "2", Text: "Two", Status: "in_progress", StartedAt: &start}}
	still := func() bool { return false }

	box, times := container.NewVBox(), map[string]*canvas.Text{}
	total := &agent.TodoTime{Seconds: 751}
	drawTaskList(box, items, still, times, total, nil)
	clock := times[totalClock]
	if clock == nil || clock.Text != "12 min 31 s total · " {
		t.Fatalf("clock: %+v", clock)
	}
	tickTaskTotal(times, total, start.Add(time.Hour))
	if clock.Text != "12 min 31 s total · " {
		t.Fatalf("a still total moved: %q", clock.Text)
	}
	// A server's running total counts from what it sent.
	running := remoteapi.TodoTimeOf(&agent.TodoTime{Seconds: 751, Since: &start}).AgentTime()
	tickTaskTotal(times, running, start.Add(29*time.Second))
	if clock.Text != "13 min 00 s total · " {
		t.Fatalf("a running total: %q", clock.Text)
	}
	room := widestClock(12.5, " total · ")
	for _, seconds := range []int{0, 187, 3599, 3600, 99*3600 + 59*60} {
		text := taskTotalText(&agent.TodoTime{Seconds: float64(seconds)}, start)
		if width := textSize(text, 12.5, fyne.TextStyle{}).Width; width > room {
			t.Errorf("%q is %.1f wide, the room %.1f", text, width, room)
		}
	}

	times = map[string]*canvas.Text{}
	drawTaskList(container.NewVBox(), items, still, times, nil, nil)
	if times[totalClock] != nil {
		t.Fatal("a list without a total draws one")
	}
	tickTaskTotal(times, nil, start)
}
