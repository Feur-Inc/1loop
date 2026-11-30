// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
)

// A chat's working dot keeps clear of its "⋯" when the sidebar is drawn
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
	// The next drawing: the chat now works, with its dot.
	ui.sideRows, ui.sideRowsNext = ui.sideRowsNext, map[string]*sideRow{}
	fresh := newRow("A chat", nil, styleNav, nil)
	fresh.badge = iconDot
	ui.reuseRow("chat:a", fresh, nil, menu)
	if first.badge != iconDot {
		t.Fatal("the kept row was not reused")
	}
	if first.endInset != moreButtonInset() || first.tips == nil {
		t.Errorf("drawn again, the row keeps %.0f for its ⋯ (want %.0f), tips %v: the dot goes under the ⋯", first.endInset, moreButtonInset(), first.tips)
	}
}
