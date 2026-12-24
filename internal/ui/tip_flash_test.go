// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

// A hint that takes the place of a flash ("Copied") stays: the flash's end
// is no longer its own.
func TestHintAfterAFlashStays(t *testing.T) {
	tips := newTipLayer()
	test.NewTempWindow(t, tips.layer)
	shown := func(after time.Duration) bool {
		for end := time.Now().Add(after); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			test.Drain()
		}
		return tips.layer.Visible()
	}
	tips.flash(fyne.NewPos(10, 10), "Copied")
	tips.showAt(fyne.NewPos(60, 10), tipLines("Copy #12"))
	if !shown(1500 * time.Millisecond) {
		t.Error("the hint went away with the flash")
	}
	tips.flash(fyne.NewPos(10, 10), "Copied")
	if shown(1800 * time.Millisecond) {
		t.Error("a flash alone stays")
	}
}
