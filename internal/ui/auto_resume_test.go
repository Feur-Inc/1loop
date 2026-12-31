// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
				"autoResume": first, "resumePlan": true,
				"accounts": []remoteapi.Account{{ID: "c1", Name: "Server OpenRouter", Provider: "openrouter"}},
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
		if title := source.stepTitle(step); title != "Big" {
			t.Errorf("step title %q", title)
		}
		if detail := source.stepDetail(step); detail != "Server OpenRouter · high reasoning · conversation sent as is" {
			t.Errorf("step detail %q", detail)
		}
		if models := source.models(); len(models) != 1 || models[0].label != "Big · Server OpenRouter" || len(models[0].efforts) != 1 {
			t.Errorf("offered models %+v", models)
		}
		if source.old() {
			t.Error("a server that knows plans is taken for an old one")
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

func resumeTestSource(policy *agent.AutoResume) (resumeSource, *agent.AutoResume) {
	saved := &agent.AutoResume{}
	return resumeSource{
		policy: func() *agent.AutoResume { return policy },
		models: func() []resumeModel {
			return []resumeModel{{label: "Opus · Perso", name: "Opus", account: "perso", id: "opus"}, {label: "Opus · Work", name: "Opus", account: "work", id: "opus"},
				{label: "Opus · Third", name: "Opus", account: "third", id: "opus"}, {label: "opus · API", name: "Opus API", account: "api", id: "opus"},
				{label: "GPT", name: "GPT", account: "gpt", id: "gpt"}}
		},
		accounts: func() []resumeAccount {
			return []resumeAccount{{id: "perso", name: "Perso", provider: "claudecode"}, {id: "work", name: "Work", provider: "claudecode"},
				{id: "third", name: "Third", provider: "claudecode"}, {id: "api", name: "API", provider: "compatible"}, {id: "gpt", name: "GPT", provider: "openai"}}
		},
		watch: func(context.Context, func()) {},
		old:   func() bool { return false },
		save:  func(next agent.AutoResume, done func(error)) { *saved = next; done(nil) },
	}, saved
}

// The window opens on what was saved and saves it back, offers only accounts
// that can take over from each other, and says what the setting does.
func TestResumeDialog(t *testing.T) {
	ui := settingsUI(t)
	other := agent.ResumeStep{Action: "switch", ConnectionID: "gpt", Model: "gpt", Handoff: "as_is"}
	policy := agent.AutoResume{Enabled: true, Steps: []agent.ResumeStep{other, {Action: "wait"}},
		Plan: &agent.ResumePlan{Accounts: []string{"work", "perso"}, Early: 7, Patience: 60, MaxWait: 90, Stay: true}}
	source, saved := resumeTestSource(&policy)
	if ids := source.interchangeable(); len(ids) != 3 || ids[0].id != "perso" || ids[2].id != "third" {
		t.Fatalf("accounts that can take over: %+v", ids)
	}
	want := "At a usage limit, 1loop goes on with the same model on Work then Perso, then changes to GPT if the wait is over 1 h, then waits for the reset if that is within 90 min."
	if got := source.summary(policy); got != want {
		t.Errorf("summary %q", got)
	}
	twin := agent.AutoResume{Enabled: true, Steps: []agent.ResumeStep{{Action: "switch", ConnectionID: "work", Model: "opus", Handoff: "as_is"}}, Plan: &agent.ResumePlan{}}
	if got := source.summary(twin); !strings.Contains(got, "changes to Opus on Work") {
		t.Errorf("one of several accounts is not named: %q", got)
	}
	done := false
	open := func() (dialog fyne.CanvasObject) {
		ui.configureAutoResume(source, func() { done = true })
		return ui.window.Canvas().Overlays().Top()
	}
	press := func(root fyne.CanvasObject, text string) {
		walkObjects(root, func(object fyne.CanvasObject) {
			if row, ok := object.(*tapRow); ok && row.text == text && row.Visible() {
				row.Tapped(nil)
			}
		})
	}
	fyne.DoAndWait(func() {
		dialog := open()
		var rows []*stepRow
		walkObjects(dialog, func(object fyne.CanvasObject) {
			if row, ok := object.(*stepRow); ok {
				rows = append(rows, row)
			}
		})
		if len(rows) != 4 {
			t.Errorf("%d rows, want three accounts and a model", len(rows))
		}
		press(dialog, "Save")
	})
	if !done || !reflect.DeepEqual(*saved, policy) {
		t.Errorf("saved %+v %+v\nwant %+v %+v", *saved, saved.Plan, policy, policy.Plan)
	}
	// Never set: on, it waits every time.
	source, saved = resumeTestSource(nil)
	fyne.DoAndWait(func() { press(open(), "Save") })
	if !reflect.DeepEqual(*saved, agent.DefaultAutoResume()) {
		t.Errorf("the default: %+v %+v", *saved, saved.Plan)
	}
}

func TestAccountLeft(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	account := resumeAccount{provider: "claudecode", limits: agent.AccountLimits{Windows: []agent.AccountLimitWindow{
		agent.NewAccountLimitWindow("5h", 62, now.Add(time.Hour)), agent.NewAccountLimitWindow("7d", 0, now.Add(3*time.Hour)), agent.NewAccountLimitWindow("Fable · 7d", 90, now)}}}
	if got := accountLeft(account, now); got != "Claude Code · 5h 62 % left · 7d used up until 15:00" {
		t.Errorf("%q", got)
	}
}

// A saved account signed out or turned off leaves one that nothing can take
// over from: the choice of accounts is hidden, kept, and the rest is saved.
func TestResumeDialogKeepsAccountsAway(t *testing.T) {
	ui := settingsUI(t)
	policy := agent.AutoResume{Enabled: true, Steps: []agent.ResumeStep{{Action: "wait"}}, Plan: &agent.ResumePlan{Accounts: []string{"work", "away"}, Share: true, MaxWait: 90}}
	source, saved := resumeTestSource(&policy)
	source.models = func() []resumeModel {
		return []resumeModel{{label: "Opus · Work", name: "Opus", account: "work", id: "opus"}}
	}
	if got := source.summary(policy); strings.Contains(got, "shares") {
		t.Errorf("summary %q", got)
	}
	fyne.DoAndWait(func() {
		ui.configureAutoResume(source, func() {})
		walkObjects(ui.window.Canvas().Overlays().Top(), func(object fyne.CanvasObject) {
			if row, ok := object.(*tapRow); ok && row.text == "Save" && row.Visible() {
				row.Tapped(nil)
			}
		})
	})
	if !reflect.DeepEqual(*saved, policy) {
		t.Errorf("saved %+v %+v", *saved, saved.Plan)
	}
}

// The model chosen again as it is, at each start or for another effort, does
// not make the chat forget the model it goes back to; another one does.
func TestSameModelKeepsTheWayHome(t *testing.T) {
	ui := settingsUI(t)
	home := &agent.ResumeHome{ConnectionID: "a", Model: "opus", At: "b", AtModel: "opus"}
	account := agent.Connection{ID: "b", Name: "B", Provider: "claudecode", Enabled: true}
	fyne.DoAndWait(func() {
		ui.current = &conversation{ID: "c1", Config: agent.Config{ConnectionID: "b", Provider: "claudecode", Model: "opus", Effort: "high", Home: home}}
		ui.cfg = ui.current.Config
		ui.selectModel(agent.ModelChoice{Connection: account, ID: "opus", Name: "Opus", Efforts: []string{"high"}, DefaultEffort: "high"})
		if ui.current.Config.Home != home {
			t.Errorf("the same model: %+v", ui.current.Config.Home)
		}
		ui.selectModel(agent.ModelChoice{Connection: account, ID: "sonnet", Name: "Sonnet", Efforts: []string{"high"}, DefaultEffort: "high"})
		if ui.current.Config.Home != nil {
			t.Errorf("another model: %+v", ui.current.Config.Home)
		}
	})
}

// An older server follows the steps in their order: a wait that came first
// stays first. And a setting left with nothing to do is not saved.
func TestResumeDialogKeepsWhatItCannotShow(t *testing.T) {
	ui := settingsUI(t)
	save := func(source resumeSource) {
		fyne.DoAndWait(func() {
			ui.configureAutoResume(source, func() {})
			walkObjects(ui.window.Canvas().Overlays().Top(), func(object fyne.CanvasObject) {
				if row, ok := object.(*tapRow); ok && row.text == "Save" && row.Visible() {
					row.Tapped(nil)
				}
			})
		})
	}
	other := agent.ResumeStep{Action: "switch", ConnectionID: "gpt", Model: "gpt", Handoff: "as_is"}
	source, saved := resumeTestSource(&agent.AutoResume{Enabled: true, Steps: []agent.ResumeStep{{Action: "wait"}, other}})
	source.old = func() bool { return true }
	save(source)
	if len(saved.Steps) != 2 || saved.Steps[0].Action != "wait" {
		t.Errorf("saved for an older server: %+v", saved.Steps)
	}
	source, saved = resumeTestSource(&agent.AutoResume{Enabled: true, Plan: &agent.ResumePlan{Accounts: []string{"work", "gone"}}})
	source.accounts = func() []resumeAccount { return []resumeAccount{{id: "work", name: "Work", provider: "claudecode"}} }
	save(source)
	if saved.Enabled {
		t.Errorf("saved with nothing to do: %+v", saved)
	}
}
