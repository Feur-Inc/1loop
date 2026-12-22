// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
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
		if !contains(texts(ui.prefs.view), "New connection") {
			t.Errorf("the settings show %q", texts(ui.prefs.view))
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
