// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2/widget"
)

// The user names a paired server: the name takes the place of its address
// wherever servers are named, and stays when it pairs again (a new token).
func TestServerNames(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Cleanup(func() { serverNames.Store(nil) })
	serverNames.Store(nil)
	box, other := serverAddress{URL: "https://192.168.1.240:47101", Token: "a"}, serverAddress{URL: "https://192.168.1.7:47101", Token: "b"}
	for _, server := range []serverAddress{box, other} {
		if err := saveServerAddress(server); err != nil {
			t.Fatal(err)
		}
	}
	if name := serverName(box.URL); name != "192.168.1.240" {
		t.Fatalf("not named yet: %q", name)
	}
	if err := saveServerName(box.URL, "  The  attic "); err != nil {
		t.Fatal(err)
	}
	box.Token = "c"
	if err := saveServerAddress(box); err != nil {
		t.Fatal(err)
	}
	ui := sidebarUI(t)
	ui.learnServerName(box.URL, "raspberry")
	ui.learnServerName(other.URL, "localhost") // says no more than its address
	serverNames.Store(nil)                     // 1loop opened again
	if name := serverName(box.URL); name != "The attic" {
		t.Errorf("named %q", name)
	}
	if name := serverName(other.URL); name != "192.168.1.7" {
		t.Errorf("the other server is named %q", name)
	}
	if saved, _ := pairedServer(box.URL); saved.Token != "c" {
		t.Errorf("paired again with token %q", saved.Token)
	}
	ui.links = []*serverLink{{address: box}, {address: other}}
	if label := ui.serverLabel(box.URL); label != "The attic" {
		t.Errorf("the settings name it %q", label)
	}
	if name, detail, _ := ui.targetName(serverTarget(box.URL)); name != "The attic" || detail != box.URL {
		t.Errorf("Add project names it %q, %q", name, detail)
	}
	for _, empty := range []string{"", "raspberry"} { // its own again
		if err := saveServerName(box.URL, empty); err != nil {
			t.Fatal(err)
		}
		if name := serverName(box.URL); name != "raspberry" {
			t.Errorf("name %q removed: %q", empty, name)
		}
	}
	if err := saveServerName("https://nowhere:1", "x"); err == nil || !strings.Contains(err.Error(), "not paired") {
		t.Errorf("naming a server not paired: %v", err)
	}
}

// The target button follows a server renamed while the window works on it.
func TestRenameServerInUse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Cleanup(func() { serverNames.Store(nil) })
	ui, remote, _ := serverWindow(t, nil)
	address := remote.client.address
	address.Token = "t"
	if err := saveServerAddress(address); err != nil {
		t.Fatal(err)
	}
	remote.sayConnected()
	ui.renameServer(address.URL)
	entry, _ := ui.window.Canvas().Focused().(*widget.Entry)
	if entry == nil {
		t.Fatal("the name is not asked")
	}
	entry.SetText("Attic")
	entry.OnSubmitted(entry.Text)
	if ui.machine.text != "Attic" {
		t.Errorf("the target button says %q", ui.machine.text)
	}
	if remote.connected != "Connected to Attic" {
		t.Errorf("the connection says %q", remote.connected)
	}
}
