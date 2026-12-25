// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

// menuRow is tapRowNamed, looking in the columns' lists too.
func menuRow(object fyne.CanvasObject, name string) *tapRow {
	switch object := object.(type) {
	case *kineticScroll:
		return menuRow(object.Content, name)
	case *fyne.Container:
		for _, child := range object.Objects {
			if row := menuRow(child, name); row != nil {
				return row
			}
		}
		return nil
	}
	return tapRowNamed(object, name)
}

// A connection whose models could not be read has a Retry button in the
// picker: it asks that connection only, says so meanwhile, and puts the
// models in the open menu without changing the model in use.
func TestModelMenuRetriesAFailedList(t *testing.T) {
	var reads, others atomic.Int32
	var up atomic.Bool
	var hold atomic.Value // what the server waits for: a channel to close
	pause := func() chan struct{} { gate := make(chan struct{}); hold.Store(gate); return gate }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		select {
		case <-hold.Load().(chan struct{}):
		case <-r.Context().Done(): // the test failed: let the server close
			return
		}
		if !up.Load() {
			http.Error(w, "down", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"object":"list","data":[{"id":"found-again"}]}`))
	}))
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { others.Add(1) }))
	t.Cleanup(other.Close)

	for _, provider := range []string{"compatible", "vllm"} { // an unavailable vLLM can be asked again too
		t.Run(provider, func(t *testing.T) {
			up.Store(false)
			reads.Store(0)
			ui, _ := perfWindow(t, 4)
			untilDrained(t, "the window's own first list", func() bool { return !ui.modelsLoading })
			good := agent.Connection{ID: "good", Name: "Good", Provider: "compatible", BaseURL: other.URL + "/v1", Enabled: true, AllModels: true}
			bad := agent.Connection{ID: "bad", Name: "Bad", Provider: provider, BaseURL: server.URL + "/v1", Enabled: true, AllModels: true}
			ui.connectionsList = []agent.Connection{good, bad}
			ui.backend = &agent.App{}
			ui.modelLists = map[string]modelListing{
				"good": {choices: []agent.ModelChoice{{Connection: good, ID: "in-use", Name: "in-use"}}},
				"bad":  {problem: "Models unavailable"},
			}
			ui.cfg.ConnectionID, ui.cfg.Model = "good", "in-use"
			ui.showModelLists(ui.connectionsList, ui.cfg)

			ui.modelMenu()
			menu := ui.model.open
			row := func(name string) *tapRow { return menuRow(menu.content, name) }
			shows := func(name string) {
				t.Helper()
				untilDrained(t, "the row "+name, func() bool { return row(name) != nil })
			}
			press := func(key fyne.KeyName) { menu.onKey(&fyne.KeyEvent{Name: key}) }
			if row("Retry") != nil {
				t.Fatal("a connection that listed its models has nothing to retry")
			}
			press(fyne.KeyDown) // the failed connection
			press(fyne.KeyReturn)
			shows("Retry")

			gate := pause()
			row("Retry").Tapped(nil)
			shows("Retrying…")
			if ui.send.disabled {
				t.Fatal("the model in use cannot be used while another connection is asked")
			}
			close(gate)
			shows("Retry") // it failed again

			up.Store(true)
			gate = pause()
			press(fyne.KeyRight) // from the keyboard this time
			press(fyne.KeyReturn)
			shows("Retrying…")
			close(gate)
			shows("found-again")
			if row("Retry") != nil || row("Bad").detail != agent.ProviderName(provider) {
				t.Fatalf("the menu still says it failed: %q", row("Bad").detail)
			}
			if ui.cfg.Model != "in-use" || ui.cfg.ConnectionID != "good" {
				t.Fatalf("the model in use changed to %q", ui.cfg.Model)
			}
			if reads.Load() < 2 || others.Load() != 0 {
				t.Fatalf("reads: %d of the failed connection, %d of the other", reads.Load(), others.Load())
			}
			row("found-again").Tapped(nil)
			if ui.cfg.Model != "found-again" || ui.cfg.ConnectionID != "bad" {
				t.Fatalf("the model found again cannot be chosen: %q", ui.cfg.Model)
			}
		})
	}
}

// A long reason wraps above the button, not under it.
func TestModelsFailedNoteKeepsItsButtonClear(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	note := ui.modelsFailedNote("Antigravity CLI: Please sign in to view available models. Launch the CLI without arguments to sign in.", false, func() {}).(*fyne.Container)
	note.Resize(fyne.NewSize(180, 200))
	text, button := note.Objects[0], note.Objects[1]
	if text.MinSize().Height < 60 || button.Position().Y < text.Position().Y+text.MinSize().Height {
		t.Fatalf("the button at %v is over the text, %v high", button.Position().Y, text.MinSize().Height)
	}
}
