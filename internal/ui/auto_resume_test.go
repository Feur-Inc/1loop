// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// A server's Automatic resumption is set from its Connections page, with
// the server's own models and accounts, and saved on it (#668).
func TestServerAutoResume(t *testing.T) {
	ui := settingsUI(t)
	server, address := settingsServerAPI(t, "alpha")
	first := agent.AutoResume{Enabled: true, Steps: []agent.ResumeStep{{Action: "wait"}}}
	saved := make(chan agent.AutoResume, 1)
	var refuse atomic.Bool
	handler := server.Config.Handler
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/state":
			json.NewEncoder(w).Encode(map[string]any{"Name": "alpha", "Workspace": "/srv/alpha", "settings": map[string]any{
				"autoResume": first,
				"accounts":   []remoteapi.Account{{ID: "c1", Name: "Server OpenRouter"}},
				"models": []remoteapi.Model{{ID: "big", Label: "Big · Server OpenRouter", Name: "Big", Account: "c1",
					Efforts: []remoteapi.Effort{{Value: "high", Label: "High"}}}}}})
		case r.URL.Path == "/api/auto-resume" && refuse.Load():
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"Resume model is unavailable"}`))
		case r.URL.Path == "/api/auto-resume":
			var body struct{ Policy agent.AutoResume }
			json.NewDecoder(r.Body).Decode(&body)
			saved <- body.Policy
			w.Write([]byte(`{"ok":true}`))
		default:
			handler.ServeHTTP(w, r)
		}
	})
	saveServerAddress(address)
	ui.linkServers()
	fyne.DoAndWait(func() { ui.settings(); ui.prefs.show(serverPageID(address.URL, "Connections")) })
	until(t, "the server's rate limits", func() bool { return contains(shownPage(ui.prefs), "Automatic resumption") })

	var source resumeSource
	step := agent.ResumeStep{Action: "switch", ConnectionID: "c1", Model: "big", Effort: "high", Handoff: "as_is"}
	fyne.DoAndWait(func() {
		source = ui.prefs.servers[address.URL].remote.resumeSettings()
		if policy := source.policy(); policy == nil || !policy.Enabled || len(policy.Steps) != 1 {
			t.Errorf("the server's own setting is not read: %+v", policy)
		}
		if title := source.stepTitle(step); title != "Switch to Big" {
			t.Errorf("step title %q", title)
		}
		if detail := source.stepDetail(step); detail != "Server OpenRouter · conversation sent as is · high reasoning" {
			t.Errorf("step detail %q", detail)
		}
		if models := source.models(); len(models) != 1 || models[0].label != "Big · Server OpenRouter" || len(models[0].efforts) != 1 {
			t.Errorf("offered models %+v", models)
		}
	})

	save := func(policy agent.AutoResume) error {
		answered := make(chan error, 1)
		fyne.DoAndWait(func() { source.save(policy, func(err error) { answered <- err }) })
		return <-answered
	}
	if err := save(agent.AutoResume{Enabled: true, Steps: []agent.ResumeStep{step}}); err != nil {
		t.Fatal(err)
	}
	if policy := <-saved; !policy.Enabled || len(policy.Steps) != 1 || policy.Steps[0] != step {
		t.Errorf("sent to the server: %+v", policy)
	}
	refuse.Store(true)
	if err := save(agent.AutoResume{}); err == nil {
		t.Error("the server's refusal is not reported")
	}
	fyne.DoAndWait(func() {
		if policy := source.policy(); len(policy.Steps) != 1 || policy.Steps[0] != step {
			t.Errorf("after a refusal the setting is %+v, not what the server kept", policy)
		}
		if ui.autoResume != nil {
			t.Error("this computer's setting changed with the server's")
		}
	})
}
