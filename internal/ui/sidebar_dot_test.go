// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

// A chat's mark (it waits on the user) keeps clear of its "⋯" when the sidebar is drawn
// again: the row kept from the last drawing keeps the room its ⋯ needs,
// and its tips (#726).
func TestReusedRowKeepsRoomForItsMenu(t *testing.T) {
	ui := &desktopUI{tips: &tipLayer{}, sideRows: map[string]*sideRow{}, sideRowsNext: map[string]*sideRow{}}
	menu := func(fyne.CanvasObject) *sheet { return nil }
	first := newRow("A chat", nil, styleNav, nil)
	ui.reuseRow("chat:a", first, nil, menu)
	if first.endInset != moreButtonInset() {
		t.Fatalf("a new row keeps %.0f for its ⋯, want %.0f", first.endInset, moreButtonInset())
	}
	// The next drawing: the chat now waits on the user, with its mark.
	ui.sideRows, ui.sideRowsNext = ui.sideRowsNext, map[string]*sideRow{}
	fresh := newRow("A chat", nil, styleNav, nil)
	fresh.badge = iconWaiting
	ui.reuseRow("chat:a", fresh, nil, menu)
	if first.badge != iconWaiting {
		t.Fatal("the kept row was not reused")
	}
	if first.endInset != moreButtonInset() || first.tips == nil {
		t.Errorf("drawn again, the row keeps %.0f for its ⋯ (want %.0f), tips %v: the mark goes under the ⋯", first.endInset, moreButtonInset(), first.tips)
	}
}

// A chat at work has its whole row outlined, lightly, in place of a dot: a
// row kept from the last drawing gains the outline and loses it, whether it
// is the open chat or not, and its text keeps the room the dot took.
func TestWorkingChatIsOutlined(t *testing.T) {
	ui := sidebarUI(t)
	chat := &conversation{ID: "c", Title: "A chat", Config: ui.cfg}
	ui.chats = []*conversation{chat}
	row := func() *tapRow {
		t.Helper()
		ui.renderChats()
		for _, object := range ui.projectList.Objects {
			if row := firstRow(object); row != nil && row.text == chat.Title {
				return row
			}
		}
		t.Fatal("the chat has no row")
		return nil
	}
	outline := func(row *tapRow) (float32, color.NRGBA) {
		bg := test.WidgetRenderer(row).(*tapRowRenderer).bg
		return bg.StrokeWidth, color.NRGBAModel.Convert(bg.StrokeColor).(color.NRGBA)
	}
	idle := row()
	if width, _ := outline(idle); width != 0 {
		t.Fatalf("an idle chat is outlined, %.0f wide", width)
	}
	chat.run = &chatRun{cancel: func() {}}
	for _, selected := range []*conversation{nil, chat} {
		ui.current = selected
		working := row()
		if working != idle {
			t.Fatal("the row was made again")
		}
		width, ink := outline(working)
		if width != 1 || ink.R != colAmber.R || ink.G != colAmber.G || ink.B != colAmber.B || ink.A == 0 || ink.A > 0xa0 {
			t.Errorf("open %v: outline %.0f wide in %v, want 1 in a light amber", selected != nil, width, ink)
		}
		if working.badge != nil {
			t.Errorf("open %v: it still has the mark %s", selected != nil, resourceName(working.badge))
		}
	}
	chat.run = nil
	if width, _ := outline(row()); width != 0 {
		t.Error("the outline stays once the work is over")
	}
}
