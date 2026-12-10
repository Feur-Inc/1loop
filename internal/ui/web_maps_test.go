// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

func TestInitDesktopAppMapsAndWindowTypedKey(t *testing.T) {
	app := test.NewTempApp(t)
	win := app.NewWindow("test")
	ui := &desktopUI{desktopApp: newDesktopAppMaps()}
	ui.window = win
	ui.windows = []*desktopUI{ui}
	// None of these map writes may panic.
	ui.foldedProjects["/p"] = true
	ui.allChatsShown["/p"] = true
	ui.worktreesShown["/p"] = true
	ui.shortcutKeys["new_chat"] = "Ctrl+N"
	ui.keys["k"] = "v"
	ui.keyed["k"] = true
	// windowTypedKey must be safe when prefs/picture viewer are not open.
	ui.windowTypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
}
