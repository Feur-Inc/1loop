// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"
)

// The three rows at the top of the sidebar answer the pointer alike: New
// chat's icon does not grow, though other + buttons' does.
func TestNewChatIconDoesNotGrowUnderThePointer(t *testing.T) {
	test.NewTempApp(t)
	ui := addProjectUI(t)
	ui.sideActions()
	for _, row := range []*tapRow{ui.newChat, ui.searchRow} {
		row.MouseIn(nil)
		if row.pop != 0 {
			t.Errorf("%s: the icon grows by %v", row.text, row.pop)
		}
	}
	other := newRow("Add server", iconPlus, stylePrimary, func() {})
	other.MouseIn(nil)
	if other.pop == 0 {
		t.Error("another + button's icon no longer springs")
	}
}
