// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"

	"1loop/internal/usage"
)

func hintText(lines [][]tipRun) string {
	var out []string
	for _, line := range lines {
		text := ""
		for _, run := range line {
			text += run.text
		}
		out = append(out, text)
	}
	return strings.Join(out, "\n")
}

// Every usage chart tells the exact values under the pointer (#601).
func TestUsageChartHints(t *testing.T) {
	perfWindow(t, 1)
	day := func(date string, share float64, values usage.Day) chartDay {
		at, _ := time.ParseInLocation("2006-01-02", date, time.Local)
		return chartDay{date: at, share: share, values: values}
	}
	spend := newDayChart(&dayChart{days: []chartDay{
		day("2026-12-20", 0, usage.Day{}),
		day("2026-12-21", 1, usage.Day{Cost: 4.5, Tokens: 1234567, Calls: 1200, Providers: []usage.DayProvider{{Label: "Claude", Cost: 4, Tokens: 1234000}, {Label: "OpenRouter", Cost: .5, Tokens: 567}}}),
		day("2026-12-22", .5, usage.Day{Cost: 2, Tokens: 10, Calls: 1, Providers: []usage.DayProvider{{Label: "Claude", Cost: 2, Tokens: 10}}}),
	}})
	spend.Resize(fyne.NewSize(dayAxis+300, dayHeight+dayBottom))
	for x, want := range map[float32]string{
		dayAxis + 50:  "Sun 20 Dec 2026\nNo model calls",
		dayAxis + 150: "Mon 21 Dec 2026\nCost  $4.50\nTokens  1,234,567\nRequests  1,200\nClaude  $4.00 · 1,234,000 tokens\nOpenRouter  $0.50 · 567 tokens",
		dayAxis + 299: "Tue 22 Dec 2026\nCost  $2.00\nTokens  10\nRequests  1\nProvider  Claude",
		10:            "",
	} {
		if _, _, lines := spend.dayAt(fyne.NewPos(x, 60)); hintText(lines) != want {
			t.Errorf("spend at %v = %q, want %q", x, hintText(lines), want)
		}
	}
	if _, at, _ := spend.dayAt(fyne.NewPos(dayAxis+150, 60)); at != fyne.NewPos(dayAxis+150, dayTop) {
		t.Errorf("the hint points to %v, not to the bar's top", at)
	}

	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.Local)
	limit := usage.Limit{Title: "Weekly", Start: start, Reset: start.AddDate(0, 0, 4), Hours: 96, Checked: start.AddDate(0, 0, 2), Left: 40,
		Points: []usage.LimitPoint{{Time: start, Left: 100}, {Time: start.AddDate(0, 0, 2), Left: 40}},
		Days:   []usage.LimitDay{{Date: "2026-12-20", Label: "Sun", Used: 60, Even: 25}, {Date: "2026-12-21", Label: "Mon", Even: 25, Plan: 20, Ahead: true}}}
	curve := newPaceChart(limit)
	curve.CreateRenderer().Layout(fyne.NewSize(400+paceAxis+8, 210))
	curve.Resize(fyne.NewSize(400+paceAxis+8, 210))
	if _, _, lines := curve.readingAt(fyne.NewPos(paceAxis+205, 120)); hintText(lines) != "Tue 22 Dec 00:00\nLeft  40%\nEven pace  50%" {
		t.Errorf("reading = %q", hintText(lines))
	}
	if _, _, lines := curve.readingAt(fyne.NewPos(paceAxis+300, 120)); lines != nil {
		t.Errorf("a hint where there is no reading: %q", hintText(lines))
	}
	bars := newDayBars(limit)
	bars.CreateRenderer().Layout(fyne.NewSize(400, 210))
	bars.Resize(fyne.NewSize(400, 210))
	for x, want := range map[float32]string{
		100: "Sun 20 Dec\nUsed  60%\nEven share of the day  25%",
		300: "Mon 21 Dec\nMost to use, to last  20%\nEven share of the day  25%",
	} {
		if _, _, lines := bars.dayAt(fyne.NewPos(x, 120)); hintText(lines) != want {
			t.Errorf("day at %v = %q, want %q", x, hintText(lines), want)
		}
	}
	for name, chart := range map[string]any{"spend": spend, "curve": curve, "by day": bars} {
		if _, ok := chart.(desktop.Hoverable); !ok {
			t.Errorf("the %s chart does not see the pointer", name)
		}
	}
}

// The pointer over a chart squeezed to its axis, or to nothing.
func TestUsageChartHintsWithoutRoom(t *testing.T) {
	perfWindow(t, 1)
	spend := newDayChart(&dayChart{days: []chartDay{{}, {}}})
	bars := newDayBars(usage.Limit{Days: []usage.LimitDay{{Date: "2026-12-20"}, {Date: "2026-12-21"}}})
	bars.CreateRenderer().Layout(fyne.NewSize(400, 210))
	for _, width := range []float32{0, dayAxis - 20, dayAxis} {
		spend.Resize(fyne.NewSize(width, 150))
		for _, x := range []float32{0, dayAxis, dayAxis + 10} {
			if _, _, lines := spend.dayAt(fyne.NewPos(x, 60)); lines != nil {
				t.Errorf("a chart %v wide has a hint at %v", width, x)
			}
		}
	}
	bars.Resize(fyne.NewSize(0, 210))
	for _, x := range []float32{0, 10} {
		if _, _, lines := bars.dayAt(fyne.NewPos(x, 120)); lines != nil {
			t.Errorf("bars without width have a hint at %v", x)
		}
	}
}

// Drawing the page again takes the chart from under the pointer, which it
// never leaves then: its hint goes too.
func TestUsagePageHidesTheHint(t *testing.T) {
	ui, _ := perfWindow(t, 1)
	page := &usagePage{ui: ui, body: container.NewVBox()}
	ui.tips.showAt(fyne.NewPos(10, 10), [][]tipRun{{{text: "Cost"}}})
	if ui.tips.delay == nil {
		t.Fatal("no hint on its way")
	}
	page.show(usage.Report{Query: usage.Query{Period: "all"}, Label: "All time"})
	if ui.tips.delay != nil {
		t.Error("the hint still comes")
	}
}

func TestGrouped(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1234: "-1,234", -123: "-123"} {
		if got := grouped(n); got != want {
			t.Errorf("grouped(%d) = %q, want %q", n, got, want)
		}
	}
}
