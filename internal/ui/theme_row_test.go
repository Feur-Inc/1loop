// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// findFlow finds a text block by its first words, and where it is.
func findFlow(object fyne.CanvasObject, at fyne.Position, prefix string) (*flowText, fyne.Position) {
	at = at.Add(object.Position())
	switch object := object.(type) {
	case *flowText:
		if len(object.spans) > 0 && len(object.spans[0].text) >= len(prefix) && object.spans[0].text[:len(prefix)] == prefix {
			return object, at
		}
	case *fyne.Container:
		for _, child := range object.Objects {
			if found, where := findFlow(child, at, prefix); found != nil {
				return found, where
			}
		}
	}
	return nil, fyne.Position{}
}

func findButton(object fyne.CanvasObject, at fyne.Position, text string) (*tapRow, fyne.Position) {
	at = at.Add(object.Position())
	switch object := object.(type) {
	case *tapRow:
		if object.text == text {
			return object, at
		}
	case *fyne.Container:
		for _, child := range object.Objects {
			if found, where := findButton(child, at, text); found != nil {
				return found, where
			}
		}
	}
	return nil, fyne.Position{}
}

// The controls of the user's own themes start where their title does
// (#508), under Custom themes, with the background's speed after them.
func TestThemeFileControlsLineUp(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	ui := sidebarUI(t)
	ui.window = test.NewWindow(nil)
	t.Cleanup(ui.window.Close)
	view := &settingsView{ui: ui, anchors: map[string]*settingAnchor{}}
	_, custom := ui.appearanceRows(view)
	page := card(custom...)
	page.Resize(fyne.NewSize(720, page.MinSize().Height))

	_, title := findFlow(page, fyne.Position{}, "Make your own")
	_, where := findFlow(page, fyne.Position{}, "A theme is a file in")
	_, button := findButton(page, fyne.Position{}, "New theme")
	if title.X == 0 || where.X != title.X || button.X != title.X {
		t.Errorf("title at x %v, note at %v, New theme at %v", title.X, where.X, button.X)
	}
}
