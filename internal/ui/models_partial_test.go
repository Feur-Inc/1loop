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
