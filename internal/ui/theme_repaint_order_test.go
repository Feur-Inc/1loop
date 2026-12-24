// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	fynedriver "fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

// checkedRow is a widget around a text that, each time it is refreshed,
// notes whether the text was drawn: what the transcript's audit does.
type checkedRow struct {
	widget.BaseWidget
	text    *flowText
	undrawn int
}

func (row *checkedRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(row.text)
}

func (row *checkedRow) Refresh() {
	if row.text.paintedWidth != row.text.width {
		row.undrawn++
	}
	row.BaseWidget.Refresh()
}

// A change of colours draws the conversation's texts again before the rows
// around them are laid out and checked (#857).
func TestRepaintDrawsTheTextsBeforeTheirRows(t *testing.T) {
	test.NewTempApp(t)
	was := fynedriver.Recoloured
	fynedriver.Recoloured = func([]fyne.CanvasObject) {} // as the GL driver, which only drops stale textures
	defer func() { fynedriver.Recoloured = was }()

	row := &checkedRow{text: newFlowText(plainSpans("Some words of an answer, long enough to wrap."), 14, colText)}
	row.ExtendBaseWidget(row)
	window := test.NewTempWindow(t, container.NewVBox(row))
	window.Resize(fyne.NewSize(160, 300))
	row.undrawn = 0

	repaint(recolour{colFaint: colMuted}, false)
	if row.undrawn > 0 {
		t.Error("the row was refreshed while its text waited to be drawn")
	}
	if row.text.paintedWidth != row.text.width {
		t.Errorf("the text is drawn at width %v, laid out at %v", row.text.paintedWidth, row.text.width)
	}
}
