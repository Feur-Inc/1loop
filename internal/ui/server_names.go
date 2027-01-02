// SPDX-License-Identifier: MPL-2.0

package ui

// A paired server shows under the name the user gave it, else the one it
// gives itself (its computer's), else its host: an address says nothing. The
// name is this device's, kept with the pairing (remote_pairings.go).

import (
	"cmp"
	"fmt"
	"net/url"
	"sync/atomic"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/remoteapi"
)

// serverNames are the paired servers by address: kept from the pairings as
// they are read and written, for the sidebar draws their names at each change.
var serverNames atomic.Pointer[map[string]serverAddress]

func keepServerNames(saved pairings) pairings {
	servers := map[string]serverAddress{}
	for _, server := range saved.all() {
		servers[server.URL] = server
	}
	serverNames.Store(&servers)
	return saved
}

// namedServer is the paired server at an address, for its names.
func namedServer(address string) serverAddress {
	servers := serverNames.Load()
	if servers == nil {
		loadPairings()
		servers = serverNames.Load()
	}
	return (*servers)[address]
}

// serverName is how a server is named everywhere.
func serverName(address string) string {
	return cmp.Or(namedServer(address).Name, ownServerName(address))
}

// ownServerName is a server's name when the user gave it none.
func ownServerName(address string) string {
	return cmp.Or(namedServer(address).OwnName, serverHost(address))
}

// learnServerName keeps what a paired server calls itself.
func (ui *desktopUI) learnServerName(address, own string) {
	if own = remoteapi.CleanChatTitle(own); own == "" || own == "localhost" {
		return
	}
	if known := namedServer(address); known.URL == "" || known.OwnName == own {
		return
	}
	saved := loadPairings()
	if saved.change(address, func(server *serverAddress) { server.OwnName = own }) && writePairings(saved) == nil {
		ui.showServerNames()
	}
}

// unnamed is the address without its names, which change nothing to the
// connection.
func (address serverAddress) unnamed() serverAddress {
	address.Name, address.OwnName = "", ""
	return address
}

func serverHost(address string) string {
	if parsed, err := url.Parse(address); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return address
}

// renameServer asks for a server's name.
func (ui *desktopUI) renameServer(address string) {
	entry := widget.NewEntry()
	own := ownServerName(address)
	entry.SetPlaceHolder(own)
	entry.SetText(namedServer(address).Name)
	var dialog *sheet
	apply := func() {
		if err := saveServerName(address, entry.Text); err != nil {
			ui.notice("Rename server", err.Error())
			return
		}
		dialog.dismiss()
		ui.showServerNames()
	}
	entry.OnSubmitted = func(string) { apply() }
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	dialog = ui.modal("Rename server", container.NewVBox(entry,
		note("Shown everywhere on this device. Leave it empty for its own name, "+own+".")), 420, nil,
		cancel, newRow("Rename", nil, stylePrimary, apply))
	ui.window.Canvas().Focus(entry)
}

func saveServerName(address, name string) error {
	saved := loadPairings()
	if !saved.change(address, func(server *serverAddress) { server.Name = cleanServerName(address, name) }) {
		return fmt.Errorf("This server is not paired")
	}
	return writePairings(saved)
}

// cleanServerName is a name as typed, "" when it is the server's own.
func cleanServerName(address, name string) string {
	if name = remoteapi.CleanChatTitle(name); name == ownServerName(address) {
		return ""
	}
	return name
}

// showServerNames draws the servers' names again in every window.
func (ui *desktopUI) showServerNames() {
	for _, window := range ui.windows {
		if remote := window.server; remote != nil && window.machine != nil {
			window.machine.SetText(serverName(remote.client.address.URL))
			if remote.connected != "" {
				remote.sayConnected()
			}
		}
		if view := window.prefs; view != nil && view.open {
			view.renderServers()
			view.show(view.page)
		}
		window.renderChats()
	}
}
