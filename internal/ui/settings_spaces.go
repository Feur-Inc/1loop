// SPDX-License-Identifier: MPL-2.0

package ui

// The settings of the two spaces, 1loop and Loopy, in one place: the
// sidebar lists 1loop's sections under "1loop" and Loopy's pages under
// "Loopy". The logo at the top says, and switches, which space's settings
// are shown, the header says it too ("Settings · Loopy"), and closing goes
// back to the space the settings were opened from. Before, Loopy's settings
// were a sub-page of Agent & approvals with tabs of their own, opening them
// from Loopy switched the window to 1loop, and the logo switched spaces
// under the open settings.

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
)

// settingsGroup is the heading of a space's pages in the settings' sidebar:
// the space's icon and name.
func settingsGroup(loopySpace bool) fyne.CanvasObject {
	name := "1loop"
	if loopySpace {
		name = "Loopy"
	}
	icon := canvas.NewImageFromResource(spaceIcon(loopySpace))
	icon.SetMinSize(fyne.NewSquareSize(16))
	label := textLine(name, 12.5, colMuted)
	label.TextStyle = fyne.TextStyle{Bold: true}
	return padded(12, 4, 10, 0, container.New(layout.NewCustomPaddedHBoxLayout(7), container.NewCenter(icon), container.NewCenter(label)))
}

// loopyShown tells whether the page shown is one of Loopy's.
func (view *settingsView) loopyShown() bool { return loopyPage(view.page) }

// headerText is the header while the settings are open: whose they are.
// updateHeader shows it too, so that a chat's new title or the focus moving
// to another pane does not take it back to plain "Settings".
func (view *settingsView) headerText() string {
	if browserClient { // one space there
		return "Settings"
	}
	if view.loopyShown() {
		return "Settings · Loopy"
	}
	return "Settings · 1loop"
}

// syncSpace makes the logo and the header say whose settings are shown.
func (view *settingsView) syncSpace() {
	ui := view.ui
	if !view.open {
		return
	}
	if ui.header != nil {
		ui.header.SetText(view.headerText())
	}
	ui.showBrand(view.loopyShown())
}

// showBrand puts a space's logo at the top of 1loop's sidebar: Loopy's while
// its settings are shown there.
func (ui *desktopUI) showBrand(loopySpace bool) {
	if ui.brand == nil || ui.brand.inLoopy == loopySpace {
		return
	}
	ui.brand.inLoopy = loopySpace
	ui.brand.reveal()
	if ui.headerBar != nil {
		ui.headerBar.Refresh()
	}
}

// settingsSpaceMenu is the logo's menu while the settings are open: it
// shows 1loop's settings or Loopy's, and leaves the settings open.
func (ui *desktopUI) settingsSpaceMenu() []menuAction {
	view := ui.prefs
	inLoopy := view.loopyShown()
	return []menuAction{
		{label: "1loop", detail: "Settings of your projects' agent", icon: spaceIcon(false), checked: !inLoopy, run: func() {
			if view.loopyShown() {
				view.show(view.lastOneloop())
			}
		}},
		{label: "Loopy", detail: "Settings of your personal agent", icon: spaceIcon(true), checked: inLoopy, run: func() {
			if !view.loopyShown() {
				view.show(loopySettingsPage)
			}
		}},
	}
}

// lastOneloop is the 1loop section the settings showed last.
func (view *settingsView) lastOneloop() string {
	if view.oneloopPage != "" {
		return view.oneloopPage
	}
	return "General"
}
