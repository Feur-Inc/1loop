// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"errors"
	"testing"

	"1loop/internal/agent"
)

// A message can go as soon as the chosen connection has listed its model;
// a slow server elsewhere only completes the picker later.
func TestChosenConnectionDoesNotWaitForTheOthers(t *testing.T) {
	ui := settingsUI(t)
	fast := agent.Connection{ID: "fast", Name: "Fast", Provider: "compatible", Enabled: true, AllModels: true}
	slow := agent.Connection{ID: "slow", Name: "Slow", Provider: "compatible", Enabled: true, AllModels: true}
	connections := []agent.Connection{slow, fast}
	ui.connectionsList = connections
	answer := func(conn agent.Connection, model string) modelResult {
		return modelResult{done: true, choices: []agent.ModelChoice{{ID: model, Name: model, Connection: conn}}}
	}
	ui.cfg.ConnectionID, ui.cfg.Model = "fast", "f"
	ui.cfg.Workspace = t.TempDir()
	ui.modelsLoading = true
	ui.listModels(connections, []modelResult{{}, {done: true, err: errors.New("down")}}, nil, 1)
	if ui.notReady() == "" {
		t.Fatal("ready although the chosen connection failed and another may still answer")
	}
	ui.listModels(connections, []modelResult{{}, answer(fast, "f")}, nil, 1)
	if problem := ui.notReady(); problem != "" || ui.cfg.Model != "f" || ui.modelUnavailable["slow"] != "Loading…" || !ui.modelsPartial {
		t.Fatalf("problem %q, model %q, slow %q", problem, ui.cfg.Model, ui.modelUnavailable["slow"])
	}
	ui.listModels(connections, []modelResult{answer(slow, "s"), answer(fast, "f")}, nil, 0)
	if len(ui.model.Options) != 2 || ui.cfg.Model != "f" || ui.modelUnavailable["slow"] != "" || ui.modelsPartial || ui.choices[ui.model.Selected].ID != "f" {
		t.Fatalf("options %v, selected %q, model %q", ui.model.Options, ui.model.Selected, ui.cfg.Model)
	}
}

// The composer names the model the same way once a slow connection answers.
func TestLateConnectionLeavesTheModelsName(t *testing.T) {
	ui := settingsUI(t)
	fast := agent.Connection{ID: "fast", Name: "Fast", Provider: "compatible", Enabled: true, AllModels: true}
	slow := agent.Connection{ID: "slow", Name: "Slow", Provider: "compatible", Enabled: true, AllModels: true}
	connections := []agent.Connection{slow, fast}
	ui.connectionsList = connections
	answer := func(conn agent.Connection, model string) modelResult {
		return modelResult{done: true, choices: []agent.ModelChoice{{ID: model, Name: model, Connection: conn}}}
	}
	ui.cfg.ConnectionID, ui.cfg.Model, ui.cfg.Workspace = "fast", "f", t.TempDir()
	ui.modelsLoading = true
	ui.listModels(connections, []modelResult{{}, answer(fast, "f")}, nil, 1)
	before := ui.model.row.text

	// Another pane, whose model is one of the slow connection's.
	other := &desktopUI{desktopApp: ui.desktopApp, owner: ui, cfg: ui.cfg}
	other.shareWindow(ui)
	other.buildChat()
	other.cfg.ConnectionID, other.cfg.Model = "slow", "s"
	other.model.Selected = "old"
	other.adoptModels(ui)
	if other.notReady() == "" || other.model.row.text != "Loading models…" {
		t.Fatalf("the other pane can send while its model loads, shown as %q", other.model.row.text)
	}

	ui.listModels(connections, []modelResult{answer(slow, "s"), answer(fast, "f")}, nil, 0)
	if ui.model.row.text != before {
		t.Fatalf("the model was %q, now %q", before, ui.model.row.text)
	}
	other.adoptModels(ui)
	if problem := other.notReady(); problem != "" || other.cfg.Model != "s" {
		t.Fatalf("once loaded: %q, model %q", problem, other.cfg.Model)
	}
}

// Models that answer once a server is the target leave the server's alone.
func TestLateModelsLeaveTheServersAlone(t *testing.T) {
	ui := settingsUI(t)
	slow := agent.Connection{ID: "slow", Name: "Slow", Provider: "compatible", Enabled: true, AllModels: true}
	ui.connectionsList = []agent.Connection{slow}
	ui.cfg.ConnectionID, ui.cfg.Model = "slow", "s"
	ui.modelsLoading = true
	ui.localCfg, ui.cfg = ui.cfg, agent.Config{Workspace: "/srv/app"}
	ui.server = &remoteDesktop{parent: ui}
	ui.model.row.SetText("The server's model")
	for _, results := range [][]modelResult{{{done: true, choices: []agent.ModelChoice{{ID: "s", Name: "s", Connection: slow}}}}, {{done: true}}} {
		ui.modelsLoading = true
		ui.listModels(ui.connectionsList, results, nil, 0)
		if ui.cfg.Model != "" || ui.cfg.Workspace != "/srv/app" || ui.model.row.text != "The server's model" || ui.modelsLoading {
			t.Fatalf("cfg %+v, shown %q", ui.cfg, ui.model.row.text)
		}
	}
}
