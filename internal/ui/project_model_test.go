// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// A project's default model: a new chat of the project, or of one of its
// worktrees, starts on it; another project's keeps the model last chosen;
// without a default, nothing changes.
func TestNewChatTakesTheProjectModel(t *testing.T) {
	ui, _ := perfWindow(t, 4) // its panel belongs to another window: startNew is played in the bench (scenarios/project_model.py)
	local := agent.Connection{ID: "local", Name: "Local", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true}
	ui.choices = map[string]agent.ModelChoice{
		"small · Local": {Connection: local, ID: "small"},
		"big · Local":   {Connection: local, ID: "big", Efforts: []string{"low", "high"}, DefaultEffort: "low"},
	}
	project, other, worktree := t.TempDir(), t.TempDir(), t.TempDir()
	ui.projects = []string{project, other}
	ui.worktrees = map[string]string{worktree: project}
	ui.model.Selected = "small · Local"
	ui.selectModel(ui.choices["small · Local"])
	ui.keepProjectModel(localTarget, project, remoteapi.ProjectModel{Account: "local", Model: "big", Effort: "high"})

	newChat := func(folder string) agent.Config {
		ui.cfg.Workspace, ui.cfg.Scratch = folder, ""
		ui.useProjectModel() // what startNew does for the new chat (desktop.go)
		return ui.cfg
	}
	if cfg := newChat(project); cfg.Model != "big" || cfg.Effort != "high" || cfg.Workspace != project {
		t.Errorf("a new chat of the project: model %q effort %q in %q", cfg.Model, cfg.Effort, cfg.Workspace)
	}
	if cfg := newChat(worktree); cfg.Model != "big" || cfg.Workspace != worktree {
		t.Errorf("a new chat of its worktree: model %q in %q", cfg.Model, cfg.Workspace)
	}
	// Right after the project's default: the other project gets back the
	// user's own choice, not the default.
	if cfg := newChat(other); cfg.Model != "small" {
		t.Errorf("another project's new chat: model %q, want the one last chosen", cfg.Model)
	}
	// A model the user picks on a project's new chat is the last chosen.
	newChat(project)
	ui.model.Selected = "big · Local"
	ui.cfg.Effort = "low"
	ui.selectModel(ui.choices["big · Local"])
	if cfg := newChat(other); cfg.Model != "big" || cfg.Effort != "low" {
		t.Errorf("after the user chose big (low) themselves: model %q effort %q", cfg.Model, cfg.Effort)
	}
	ui.model.Selected = "small · Local"
	ui.selectModel(ui.choices["small · Local"])
	ui.keepProjectModel(localTarget, project, remoteapi.ProjectModel{})
	if _, ok := ui.projectModelOf(localTarget, project); ok {
		t.Fatal("the default was not forgotten")
	}
	if cfg := newChat(project); cfg.Model != "small" {
		t.Errorf("without a default: model %q, want the one last chosen", cfg.Model)
	}
}
