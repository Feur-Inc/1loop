// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

// Every button answers the pointer alike: a + keeps its size and place, on
// New chat, on New project's Add and on the others.
func TestPlusIconStaysStillUnderThePointer(t *testing.T) {
	test.NewTempApp(t)
	for name, style := range map[string]rowStyle{"New chat": styleNav, "Add": styleChip, "Add connection": stylePrimary, "Connect…": styleOutline} {
		row := newRow(name, iconPlus, style, func() {})
		window := test.NewTempWindow(t, row)
		window.Resize(fyne.NewSize(240, 60))
		icon := test.WidgetRenderer(row).(*tapRowRenderer).icon
		size, at := icon.Size(), icon.Position()
		row.MouseIn(nil)
		for range 10 { // while the hover fades in, and once it is
			time.Sleep(30 * time.Millisecond)
			fyne.DoAndWait(func() {
				if icon.Size() != size || icon.Position() != at {
					t.Errorf("%s: the icon went from %v at %v to %v at %v", name, size, at, icon.Size(), icon.Position())
				}
			})
		}
	}
}
