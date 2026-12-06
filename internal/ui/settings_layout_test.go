// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
)

func TestSettingsEmptyScopeDoesNotPushContentDown(t *testing.T) {
	view := &settingsView{ui: &desktopUI{desktopApp: &desktopApp{}}}
	top := canvas.NewRectangle(colText)
	top.SetMinSize(fyne.NewSize(100, 30))
	body := canvas.NewRectangle(colText)
	body.SetMinSize(fyne.NewSize(100, 40))

	box := container.NewVBox(top, view.scope(), view.intro("nonexistent"), body)
	box.Resize(fyne.NewSize(400, 1000))

	if body.Position().Y > 80 {
		t.Fatalf("settings content pushed down to Y=%v (expected near top right below header)", body.Position().Y)
	}
}
