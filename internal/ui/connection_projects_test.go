// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"strings"
	"testing"

	"1loop/internal/agent"
)

// A connection limited to a project is offered there only, worktrees
// included, and a new chat elsewhere starts on another model (#613).
func TestConnectionLimitedToAProject(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	work, other, worktree := t.TempDir(), t.TempDir(), t.TempDir()
	ui.projects, ui.worktrees = []string{work, other}, map[string]string{worktree: work}
	job := agent.Connection{ID: "job", Name: "Job", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true,
		Projects: []string{projectEnvKey(localTarget, work)}}
	own := agent.Connection{ID: "own", Name: "Own", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true}
	ui.connectionsList = []agent.Connection{job, own}
	ui.choices = map[string]agent.ModelChoice{"big · Job": {Connection: job, ID: "big"}, "small · Own": {Connection: own, ID: "small"}}
	ui.model.Options = []string{"big · Job", "small · Own"}
	ui.model.Selected = "big · Job"
	ui.selectModel(ui.choices["big · Job"])
	current := ui.current
	newChat := func(folder string) agent.Config {
		ui.cfg.Workspace, ui.cfg.Scratch, ui.current = folder, "", nil
		ui.useProjectModel()
		return ui.cfg
	}
	for _, step := range []struct{ folder, model string }{{work, "big"}, {other, "small"}, {worktree, "big"}, {other, "small"}} {
		if cfg := newChat(step.folder); cfg.Model != step.model || cfg.Workspace != step.folder {
			t.Errorf("new chat in %s: model %q, want %q", step.folder, cfg.Model, step.model)
		}
	}
	outside, inside := agent.Config{Workspace: other}, agent.Config{Workspace: worktree}
	if len(ui.choicesFor(outside)) != 1 || len(ui.choicesFor(inside)) != 2 || len(ui.choicesFor(agent.Config{})) != 1 {
		t.Error("the models offered do not follow the project")
	}
	ui.current = current
	current.Config = job.Config(other)
	current.Config.Model = "big"
	if problem := ui.outsideProjects(current.Config); !strings.Contains(problem, "limited to other projects") {
		t.Errorf("a chat already on it: %q", problem)
	}
	if got := localProjects(job); len(got) != 1 || got[0] != work {
		t.Errorf("named to a phone: %q, want %q", got, work)
	}
}
