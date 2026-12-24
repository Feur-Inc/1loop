// SPDX-License-Identifier: MPL-2.0

package ui

// Settings in the browser client (issue #267): the page has no computer of
// its own, so each section is the server's, through its API. The desktop's
// own pages would read files that are not there ("open extensions.json: not
// implemented on js") or reach sites a page may not (the release page, for
// updates); Connections, Extensions and Connectors are the pages the desktop
// shows for a server under Settings → Servers (settings_servers.go).

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"

	registry "1loop/internal/settings"
)

// A computer's look, window, keys and folder for new projects have no page:
// they are not the server's. Devices & servers has the page's servers and the devices paired
// with them, without a computer's SSH machines and phone app.
func settingsSectionShown(title string) bool {
	switch title {
	case registry.SectionTitle(registry.Appearance), registry.SectionTitle(registry.Window), registry.SectionTitle(registry.Keyboard), registry.SectionTitle(registry.Projects):
		return false
	}
	return true
}

func (ui *desktopUI) browserSettings(section string) fyne.CanvasObject {
	remote := ui.server
	if remote == nil {
		return container.NewVBox(ui.prefs.pageTitle(section, "", nil),
			card(settingRow("Not connected", "The server's settings show once this page connects.", nil)))
	}
	view := ui.prefs
	title := func(section, back string) serverHead {
		return func(trailing fyne.CanvasObject) fyne.CanvasObject { return view.pageTitle(section, back, trailing) }
	}
	switch section {
	case pageAgent:
		return remote.agentSettings(title(section, ""))
	case pageChats:
		return remote.chatSettings(title(section, ""))
	case UsagePage:
		return nil // this page's own
	case "Extensions":
		return ui.extensionSettings(serverExtensions{remote, section}, title(section, pageTools)(nil))
	case "GitHub":
		return ui.connectorSettings(serverGitHub{remote, section}, title(section, pageTools)(nil))
	case pageTools:
		return container.NewVBox(ui.toolSettings(), remote.installRows(false))
	case pageUpdates:
		return remote.updateSettings(title(section, ""))
	case pageRemote:
		return ui.browserRemoteSettings()
	default: // Models & accounts, the first page
		return view.mark("models.connections", remote.connectionSettings(title(pageModels, "")))
	}
}
