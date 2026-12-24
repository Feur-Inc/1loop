// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"math"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"

	"1loop/internal/usage"
)

// chartHover gives a chart of the Usage page a hint with the exact values of
// what is under the pointer (#601). The chart embeds it and sets find: the
// element at a position of the chart, where its hint points and its lines.
type chartHover struct {
	tips  *tipLayer
	find  func(at fyne.Position) (index int, point fyne.Position, lines [][]tipRun)
	shown int // the element's index + 1, 0 for none
}

func (hover *chartHover) MouseIn(e *desktop.MouseEvent) { hover.MouseMoved(e) }

func (hover *chartHover) MouseMoved(e *desktop.MouseEvent) {
	if hover.tips == nil || hover.find == nil {
		return
	}
	index, point, lines := hover.find(e.Position)
	if len(lines) == 0 {
		hover.MouseOut()
		return
	}
	if index+1 != hover.shown {
		hover.shown = index + 1
		hover.tips.showAt(e.AbsolutePosition.Subtract(e.Position).Add(point), lines)
	}
}

func (hover *chartHover) MouseOut() {
	if hover.shown != 0 {
		hover.shown = 0
		hover.tips.hide()
	}
}

// hintTitle is a hint's first line, hintValue one of its values.
func hintTitle(text string) []tipRun { return []tipRun{{text, colText}} }
func hintValue(name, value string) []tipRun {
	return []tipRun{{name + "  ", colMuted}, {value, colText}}
}

// dayHint is a day of the spend chart: cost, tokens, requests and providers.
func dayHint(date time.Time, day usage.Day) [][]tipRun {
	lines := [][]tipRun{hintTitle(date.Format("Mon 2 Jan 2006"))}
	if day.Tokens == 0 && day.Calls == 0 {
		return append(lines, []tipRun{{"No model calls", colMuted}})
	}
	lines = append(lines, hintValue("Cost", usage.Money(day.Cost)), hintValue("Tokens", grouped(day.Tokens)))
	if day.Calls > 0 { // an older server does not count them
		lines = append(lines, hintValue("Requests", grouped(day.Calls)))
	}
	if len(day.Providers) == 1 {
		return append(lines, hintValue("Provider", day.Providers[0].Label))
	}
	for i, provider := range day.Providers {
		if i == 5 {
			lines = append(lines, []tipRun{{"and " + strconv.Itoa(len(day.Providers)-i) + " more", colMuted}})
			break
		}
		lines = append(lines, hintValue(provider.Label, usage.Money(provider.Cost)+" · "+grouped(provider.Tokens)+" tokens"))
	}
	return lines
}

// grouped is a whole number with its thousands apart: 1,234,567.
func grouped(n int) string {
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0 && digits[i-1] != '-'; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// readingHint is a reading of a subscription window: what was left then.
func readingHint(limit usage.Limit, point usage.LimitPoint, zone *time.Location) [][]tipRun {
	even := 100.0
	if total := limit.Reset.Sub(limit.Start); total > 0 {
		even = 100 * (1 - math.Max(0, math.Min(1, float64(point.Time.Sub(limit.Start))/float64(total))))
	}
	return [][]tipRun{
		hintTitle(point.Time.In(zone).Format("Mon 2 Jan 15:04")),
		hintValue("Left", percentText(point.Left)),
		hintValue("Even pace", percentText(even)),
	}
}

// limitDayHint is a day of a subscription window.
func limitDayHint(day usage.LimitDay) [][]tipRun {
	title := day.Label
	if date, err := time.Parse("2006-01-02", day.Date); err == nil {
		title = date.Format("Mon 2 Jan")
	}
	lines := [][]tipRun{hintTitle(title)}
	if !day.Ahead {
		lines = append(lines, hintValue("Used", percentText(day.Used)))
	}
	if day.Plan > 0 {
		lines = append(lines, hintValue("Most to use, to last", percentText(day.Plan)))
	}
	return append(lines, hintValue("Even share of the day", percentText(day.Even)))
}
