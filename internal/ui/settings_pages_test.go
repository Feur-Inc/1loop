// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/remoteapi"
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

// A switch changed from the phone changes on the page open here, too.
func TestChatsPageFollowsThePhone(t *testing.T) {
	ui, _ := deleteTreeWindow(t)
	ui.statePath = filepath.Join(t.TempDir(), "state.json")
	server := &remoteServer{ui: ui, hub: remoteapi.NewEvents(ui.ctx)}
	ui.settings()
	ui.prefs.showNow(pageChats)
	switches := func() (on int) {
		var walk func(fyne.CanvasObject)
		walk = func(object fyne.CanvasObject) {
			switch object := object.(type) {
			case *toggle:
				if object.on {
					on++
				}
			case *fyne.Container:
				for _, child := range object.Objects {
					walk(child)
				}
			}
		}
		walk(ui.prefs.column)
		return on
	}
	for name, change := range map[string]http.HandlerFunc{"next steps": server.setWrapUp, "dynamic compaction": server.setDynamicCompaction} {
		post := func(on bool) {
			change(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"enabled":%v}`, on))))
		}
		post(true)
		with := switches()
		post(false)
		if without := switches(); without != with-1 || !ui.prefs.at(pageChats) {
			t.Errorf("%s: %d switches on, then %d once the phone turned it off", name, with, without)
		}
	}
}
