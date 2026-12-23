// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"testing"

	registry "1loop/internal/settings"
)

// Usage is in the sidebar, just above Settings: the settings do not list it
// a second time, and its page still opens from there.
func TestUsageIsNotListedTwice(t *testing.T) {
	ui, _ := deleteTreeWindow(t)
	if ui.prefs.rows[UsagePage] != nil {
		t.Error("the settings' sidebar lists Usage too")
	}
	ui.settings()
	ui.prefs.show(pageChats)
	ui.prefs.closeNow()
	ui.showUsage()
	page := texts(ui.prefs.column)
	if ui.prefs.page != UsagePage || !slices.Contains(page, "Usage") {
		t.Errorf("Usage opens %q", ui.prefs.page)
	}
	if got := ui.prefs.lastOneloop(); got != pageChats {
		t.Errorf("after Usage, the settings go back to %q, want %q", got, pageChats)
	}
}

// Every section has a page of its own, and the pages of earlier versions
// still open where their settings went.
func TestEverySectionHasItsPage(t *testing.T) {
	ui, _ := deleteTreeWindow(t)
	view := ui.prefs
	ui.settings()
	for _, section := range registry.Sections() {
		if section.Head == registry.HeadLoopy {
			continue // loopyPages: their page is not named by their title
		}
		view.showNow(section.Title)
		if shown := texts(view.column); view.page != section.Title || len(shown) == 0 || shown[0] != section.Title {
			t.Errorf("%s shows %q: %q", section.Title, view.page, shown)
		} else {
			for _, setting := range registry.On(registry.OnDesktop) { // the same parts as on the phone
				if setting.Section == section.ID && setting.Group != "" && !slices.Contains(shown, setting.Group) {
					t.Errorf("%s has no part %q", section.Title, setting.Group)
				}
			}
		}
	}
	for old, now := range map[string]string{"General": pageAppearance, "Agent & approvals": pageAgent, "Tools & extensions": pageTools, "Remote": pageRemote, "Updates": pageUpdates, "Connectors": "GitHub"} {
		view.showNow(old)
		if view.page != now {
			t.Errorf("%s opens %s, want %s", old, view.page, now)
		}
	}
}
