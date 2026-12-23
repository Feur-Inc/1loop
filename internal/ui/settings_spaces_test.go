// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
)

// 1loop's settings and Loopy's are two groups of one sidebar: the logo
// switches between them and leaves the settings open, the header and the
// logo say whose settings are shown (a chat's new title does not take the
// header back), a search finds Loopy's tab pages, AutoLinks' row opens on
// their list, and closing goes back to the space the settings came from.
func TestSettingsOfBothSpaces(t *testing.T) {
	off := animationsOff
	animationsOff = true
	t.Cleanup(func() { animationsOff = off })
	ui, _ := deleteTreeWindow(t)
	view := ui.prefs
	for _, page := range []string{pageAppearance, loopySettingsPage, loopyLinksPage, loopyVaultPage} {
		if view.rows[page] == nil {
			t.Fatalf("the settings' sidebar has no row for %q", page)
		}
	}

	ui.settings()
	if view.loopyShown() || ui.brand.inLoopy || ui.header.text != "Settings · 1loop" {
		t.Fatalf("1loop's settings: Loopy shown %v, Loopy logo %v, header %q", view.loopyShown(), ui.brand.inLoopy, ui.header.text)
	}
	view.show(pageUpdates)
	// The logo's menu, while the settings are open: Loopy's settings, still open.
	menu := ui.settingsSpaceMenu()
	menu[1].run()
	if !view.open || view.page != loopySettingsPage || !ui.brand.inLoopy || ui.header.text != "Settings · Loopy" || ui.inLoopy {
		t.Fatalf("after Loopy in the logo's menu: open %v page %q Loopy logo %v header %q space Loopy %v", view.open, view.page, ui.brand.inLoopy, ui.header.text, ui.inLoopy)
	}
	ui.updateHeader() // a chat's new title, the focus in another pane
	if ui.header.text != "Settings · Loopy" {
		t.Errorf("after updateHeader, the header reads %q", ui.header.text)
	}
	ui.loopyLink = "an-autolink" // its details, opened from the list
	view.rows[loopyLinksPage].Tapped(&fyne.PointEvent{})
	if view.page != loopyLinksPage || ui.loopyLink != "" {
		t.Errorf("AutoLinks' row: page %q, AutoLink shown %q (want their list)", view.page, ui.loopyLink)
	}
	ui.settingsSpaceMenu()[0].run()
	if view.page != pageUpdates || ui.brand.inLoopy {
		t.Fatalf("back to 1loop's settings: page %q (want the section shown last), Loopy logo %v", view.page, ui.brand.inLoopy)
	}
	// A setting of Loopy's AutoLinks opens their page.
	view.jump("loopy.autolinks")
	if view.page != loopyLinksPage {
		t.Errorf("the AutoLinks setting opens %q", view.page)
	}
	view.closeNow()
	if ui.brand.inLoopy || ui.inLoopy {
		t.Errorf("closed from 1loop: Loopy logo %v, Loopy space %v", ui.brand.inLoopy, ui.inLoopy)
	}

	// Opened from Loopy: its settings, and closing goes back to Loopy.
	ui.openLoopy()
	ui.loopy.openSettings()
	if view.page != loopySettingsPage || !ui.brand.inLoopy {
		t.Fatalf("opened from Loopy: page %q, Loopy logo %v", view.page, ui.brand.inLoopy)
	}
	view.closeNow()
	if !ui.inLoopy {
		t.Error("closing Loopy's settings did not go back to Loopy")
	}
}
