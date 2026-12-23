// SPDX-License-Identifier: MPL-2.0

package ui

// Settings → Devices & servers (#443): everything remote on one page. The
// phones that control this computer, each with Forget, which asks first; the
// 1loop servers paired with it, each with its own settings under Servers
// (settings_servers.go); and the SSH machines the agent can work on.

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/core"
	registry "1loop/internal/settings"
	"1loop/internal/sshmachine"
)

// inUse marks the target the agent works on now, in place of its button
// (used in the browser client's Remote page).
func inUse() fyne.CanvasObject {
	return container.NewCenter(textLine("In use", 12.5, colAmber))
}

// partTitle heads a list inside one of a page's parts.
func partTitle(text string) fyne.CanvasObject {
	return padded(10, 6, 2, 0, textLine(text, 13, colMuted))
}

// partNote is the line under a part's title.
func partNote(text string) fyne.CanvasObject {
	return padded(0, 10, 2, 0, plainFlow(text, 13, colMuted))
}

// remoteSettings is Devices & servers. It reads the same whatever project is
// open; each server's own Installs and Devices live under Servers (#639).
func (ui *desktopUI) remoteSettings() fyne.CanvasObject {
	view := ui.prefs
	add := newRow("Add…", iconPlus, styleOutline, func() {
		ui.sshEditor(sshmachine.Settings{ID: core.Identifier(), Port: 22, Auth: "key", KeyPath: "~/.ssh/id_ed25519", Projects: "~/1loop-projects"})
	})
	page := container.NewVBox(view.pageTitle(pageRemote, "", nil),
		sectionTitle(registry.GroupTargets))
	rows := append(ui.serverRows(), view.row("general.remote_server", newRow("Connect…", iconPlus, styleOutline, ui.connectServer)))
	rows = append(rows, ui.sshRows()...)
	page.Add(card(append(rows, view.row("general.ssh", add))...))
	page.Add(sectionTitle(registry.GroupDevices))
	page.Add(view.mark("phone.pairing", card(append(ui.phoneAppRows(), ui.pairedPhoneRows()...)...)))
	return page
}

// reshowRemote redraws Settings → Devices & servers when it is on screen.
func (ui *desktopUI) reshowRemote() { ui.reshowRemoteFor("") }

// sshRows are the SSH machines, each with Edit.
func (ui *desktopUI) sshRows() []fyne.CanvasObject {
	var rows []fyne.CanvasObject
	for _, machine := range ui.sshMachines {
		machine := machine
		edit := newRow("Edit", iconChevronRight, styleChip, func() { ui.sshEditor(machine) })
		edit.iconAfter = true
		rows = append(rows, settingRow(machine.Label(), machine.User+"@"+machine.Address()+" · projects in "+machine.Projects, edit))
	}
	return rows
}

// serverRows are the headless 1loop servers paired, each with its settings
// (under Servers, in the sidebar) and Forget.
func (ui *desktopUI) serverRows() []fyne.CanvasObject {
	var rows []fyne.CanvasObject
	for _, saved := range loadServerAddresses() {
		open := newRow("Settings", iconChevronRight, styleChip, ui.prefs.link(serverPageID(saved.URL, pageModels)))
		open.iconAfter = true
		forget := newRow("Forget", iconTrash, styleChip, func() { ui.forgetServer(saved) })
		rows = append(rows, settingRow(ui.serverLabel(saved.URL), saved.URL, container.New(layout.NewCustomPaddedHBoxLayout(10), open, forget)))
	}
	return rows
}
