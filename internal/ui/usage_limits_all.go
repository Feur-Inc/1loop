// SPDX-License-Identifier: MPL-2.0

package ui

// The "All" tab of the subscription limits: every account's windows added
// together (usage.AllLimits), on 100% for each account.

import (
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/usage"
)

// scale is the top of the chart, in percent.
func (chart *paceChart) scale() float64 {
	if chart.all != nil {
		return chart.all.Total
	}
	return 100
}

// newAllChart draws every account's window as one.
func newAllChart(all usage.AllLimit) *paceChart {
	chart := newPaceChart(usage.Limit{Start: all.Start, Reset: all.End, Hours: all.End.Sub(all.Start).Hours(),
		Checked: all.Now, Left: all.Left, Status: all.Status})
	chart.now, chart.all = all.Now.In(time.Local), &all
	return chart
}

// allStrokes are its lines: they bend at each account's reset.
func allStrokes(all *usage.AllLimit, x func(time.Time) float32, y func(float64) float32) []stroke {
	var strokes []stroke
	line := func(points []usage.LimitPoint, like stroke) {
		for i := 0; i+1 < len(points); i++ {
			like.from, like.to = fyne.NewPos(x(points[i].Time), y(points[i].Left)), fyne.NewPos(x(points[i+1].Time), y(points[i+1].Left))
			strokes = append(strokes, like)
		}
	}
	ink := statusInk(all.Status)
	line(all.EvenPace, stroke{ink: colFaint, width: 1.5, dashed: true})
	line(all.Forecast, stroke{ink: ink, width: 2, dashed: true})
	line(all.Recorded, stroke{ink: ink, width: 2.5, round: true})
	return strokes
}

// allLimitsCard is one block per length of window.
func allLimitsCard(all []usage.AllLimit) fyne.CanvasObject {
	title := textLine("All accounts", 15, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	rows := []fyne.CanvasObject{padded(14, 0, 16, 16, title)}
	for _, limit := range all {
		rows = append(rows, allLimitBlock(limit))
	}
	return card(rows...)
}

func allLimitBlock(all usage.AllLimit) fyne.CanvasObject {
	head := container.NewBorder(nil, nil, container.NewCenter(textLine(all.Title, 14, colText)), container.NewCenter(statusPill(all.Status, all.StatusText)))
	block := container.New(layout.NewCustomPaddedVBoxLayout(12), head)
	when, in, _ := strings.Cut(all.ResetText, " · ")
	if all.Hours >= 24 {
		leftInk := colText
		if all.Status == "out" {
			leftInk = colDanger
		}
		block.Add(container.NewGridWithColumns(4,
			statTile("Left", percentText(all.Left), "of "+percentText(all.Total), leftInk),
			statTile("Even pace", percentText(all.Even), "where an even pace would be", colText),
			statTile("To last until the resets", all.Budget, "at most", colText),
			statTile("Next reset", when, all.NextName+" · "+in, colText)))
		block.Add(newAllChart(all))
	} else {
		block.Add(newLeftBar(100*all.Left/all.Total, 100*all.Even/all.Total, statusInk(all.Status)))
	}
	block.Add(plainFlow(all.Advice, 13, colTextSoft))
	accounts := container.New(layout.NewCustomPaddedVBoxLayout(8))
	for _, account := range all.Accounts {
		figures := textLine(fmt.Sprintf("%s left · resets %s", percentText(account.Left), account.ResetText), 12, colMuted)
		accounts.Add(container.New(layout.NewCustomPaddedVBoxLayout(4),
			container.NewBorder(nil, nil, nil, figures, newFitLabel(account.Name, 12.5, colText)),
			newLeftBar(account.Left, account.Even, statusInk(account.Status))))
	}
	block.Add(accounts)
	return padded(12, 16, 16, 16, block)
}
