// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/update"
)

// Sending with no connection offers to add one, and leads to its page
// (#515).
func TestSendingWithoutConnection(t *testing.T) {
	ui := settingsUI(t)
	fyne.DoAndWait(func() {
		ui.cfg.Model, ui.connectionsList = "", nil
		if ui.ready() {
			t.Fatal("ready without a connection")
		}
		top, ok := ui.window.Canvas().Overlays().Top().(*sheet)
		if !ok {
			t.Fatal("nothing says why")
		}
		var add *tapRow
		var walk func(fyne.CanvasObject)
		walk = func(object fyne.CanvasObject) {
			switch object := object.(type) {
			case *tapRow:
				if object.text == "Add a connection" {
					add = object
				}
			case *fyne.Container:
				for _, child := range object.Objects {
					walk(child)
				}
			}
		}
		walk(top.content)
		if add == nil {
			t.Fatal("no way to add a connection")
		}
		add.onTap()
		if !contains(shownPage(ui.prefs), "New connection") {
			t.Errorf("the settings show %q", shownPage(ui.prefs))
		}
	})
}

// The first model used is the first one the user's own server lists, not
// the first of the sorted menu (#515).
func TestFirstModelIsTheServersFirst(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data":[{"id":"zeta-main"},{"id":"alpha"},{"id":"beta-with-a-long-name"}]}`))
	}))
	t.Cleanup(server.Close)
	ui := settingsUI(t)
	fyne.DoAndWait(func() {
		ui.cfg.Model, ui.cfg.ConnectionID = "", ""
		ui.connectionsList = []agent.Connection{{ID: "c", Name: "Mine", Provider: "compatible", BaseURL: server.URL, Enabled: true, AllModels: true}}
		ui.refreshModels()
	})
	until(t, "the models", func() bool { return !ui.modelsLoading && len(ui.model.Options) == 3 })
	fyne.DoAndWait(func() {
		if ui.cfg.Model != "zeta-main" {
			t.Errorf("first model %q, menu %q", ui.cfg.Model, ui.model.Options)
		}
	})
}

// An empty side panel leaves the chat its room, and takes its width once it
// shows something; its Tasks button goes when the tasks have their tab.
func TestEmptyPanelIsNarrow(t *testing.T) {
	ui := settingsUI(t)
	fyne.DoAndWait(func() {
		panel, layout := ui.panel, splitLayout{ui.panel}
		panel.unfold()
		if width := layout.width(900); width != panelEmptyWidth || panel.tasks.Hidden {
			t.Errorf("empty: %v wide, Tasks hidden %v", width, panel.tasks.Hidden)
		}
		panel.openTodo()
		if width := layout.width(900); width <= panelEmptyWidth || !panel.tasks.Hidden {
			t.Errorf("with the tasks: %v wide, Tasks hidden %v", width, panel.tasks.Hidden)
		}
		panel.width = 420 // dragged: kept, empty or not
		panel.empty = true
		if width := layout.width(900); width != 420 {
			t.Errorf("a chosen width became %v", width)
		}
	})
}

// The first tab takes the panel's width at once when it is already open, and
// does not open again one that folds.
func TestFirstTabOfAPanel(t *testing.T) {
	ui := settingsUI(t)
	fyne.DoAndWait(func() {
		panel := ui.panel
		tab := panelTab{kind: "files", title: "Files", content: container.NewVBox()}
		panel.anim, panel.shown, panel.target, panel.empty = nil, 1, 1, true
		panel.tabs, panel.active = []panelTab{tab}, 0
		panel.render()
		if panel.empty || panel.anim != nil || panel.target != 1 {
			t.Errorf("open: empty %v, sliding %v, target %v", panel.empty, panel.anim != nil, panel.target)
		}
		panel.shown, panel.target, panel.empty = 0.5, 0, true // folding
		panel.render()
		if panel.target != 0 {
			t.Error("the panel that folds opened again")
		}
	})
}

// A click on the notification of a new version leads to its page, with
// nothing left over it.
func TestUpdateNotificationOpensItsPage(t *testing.T) {
	check, notify := checkRelease, notifyUpdate
	t.Cleanup(func() { checkRelease, notifyUpdate = check, notify })
	checkRelease = func(context.Context, string) (update.Status, update.Manifest) {
		return update.Status{Current: "1.0.0", Latest: "9.0.0", Available: true}, update.Manifest{}
	}
	var click func()
	notifyUpdate = func(_, _ string, open func()) bool { click = open; return true }
	ui := settingsUI(t)
	fyne.DoAndWait(func() { ui.checkUpdates(nil) })
	until(t, "the notification", func() bool { return click != nil })
	fyne.DoAndWait(func() {
		if ui.window.Canvas().Overlays().Top() == nil {
			t.Fatal("no dialog tells of the version")
		}
		click()
		if top := ui.window.Canvas().Overlays().Top(); top != nil || ui.prefs.page != "Updates" {
			t.Errorf("over the page %v: %T", ui.prefs.page, top)
		}
	})
}

// Saving a server's connection without its address shows the field, as on
// this computer.
func TestServerConnectionWithoutAddress(t *testing.T) {
	ui, remote, _ := serverWindow(t, nil)
	ui.settings()
	remote.connectionEditor(serverConnection{Connection: agent.Connection{ID: "c", Name: "Mine", Provider: "compatible", Enabled: true}})
	var save *tapRow
	var walk func(fyne.CanvasObject)
	walk = func(object fyne.CanvasObject) {
		switch object := object.(type) {
		case *tapRow:
			if object.text == "Save connection" {
				save = object
			}
		case *fyne.Container:
			for _, child := range object.Objects {
				walk(child)
			}
		}
	}
	for _, action := range ui.prefs.barRow.Objects {
		walk(action)
	}
	if save == nil {
		t.Fatal("no Save")
	}
	save.onTap()
	if !contains(texts(ui.prefs.barRow), noAddress) {
		t.Errorf("beside Save it says %q", texts(ui.prefs.barRow))
	}
	if entry, ok := ui.window.Canvas().Focused().(*widget.Entry); !ok || entry.Text != "" {
		t.Errorf("the focus is on %T", ui.window.Canvas().Focused())
	}
}
