// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"strings"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/loopy"
	"1loop/internal/remoteapi"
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

// Loopy and the tasks it starts leave this computer's model when it is
// limited to a project they are not in (#613).
func TestLoopyLeavesALimitedModel(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	work, home := t.TempDir(), t.TempDir()
	job := agent.Connection{ID: "job", Name: "Job", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true,
		Projects: []string{projectEnvKey(localTarget, work)}}
	own := agent.Connection{ID: "own", Name: "Own", Provider: "vllm", BaseURL: "http://127.0.0.1:9/v1", Enabled: true, AllModels: true}
	ui.connectionsList = []agent.Connection{job, own}
	ui.choices = map[string]agent.ModelChoice{"big · Job": {Connection: job, ID: "big"}, "small · Own": {Connection: own, ID: "small"}, "tiny · Own": {Connection: own, ID: "tiny"}}
	ui.cfg = job.Config(work)
	ui.cfg.Model = "big"
	ui.loopyHome.chat = &conversation{ID: loopyChatID}
	for _, effort := range []string{"", "high"} {
		cfg, err := loopyDesktop{ui}.config(loopy.Settings{Effort: effort}, home)
		if err != nil || cfg.Model != "small" || cfg.Workspace != home || cfg.Effort != "" {
			t.Errorf("Loopy: model %q in %q, effort %q, %v", cfg.Model, cfg.Workspace, cfg.Effort, err)
		}
	}
	for folder, want := range map[string]string{work: "big", home: "small"} {
		cfg := ui.cfg
		cfg.Workspace = folder
		if cfg = ui.allowedModel(cfg); cfg.Model != want || cfg.Workspace != folder {
			t.Errorf("a task in %s: model %q in %q, want %q", folder, cfg.Model, cfg.Workspace, want)
		}
	}
	if ui.cfg.Model != "big" {
		t.Errorf("the user's own model is now %q", ui.cfg.Model)
	}
}

// A project's default model is one that may be used there, on this computer
// and on a server.
func TestDefaultModelOfAProjectWithLimits(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	job := agent.Connection{ID: "job", Name: "Job", Provider: "vllm", Enabled: true, Projects: []string{projectEnvKey(localTarget, "/work")}}
	ui.choices = map[string]agent.ModelChoice{"big · Job": {Connection: job, ID: "big"}}
	chosen := remoteapi.ProjectModel{Account: "job", Model: "big"}
	for project, want := range map[string]bool{"/work": true, "/other": false} {
		ui.keepProjectModel(localTarget, project, chosen)
		if _, _, ok := ui.projectModelChoice(localTarget, project); ok != want {
			t.Errorf("%s: its default model is offered: %v, want %v", project, ok, want)
		}
	}
	models := []remoteapi.Model{{ID: "big", Account: "job"}, {ID: "small", Account: "own"}, {ID: "old", Account: "unlisted"}}
	accounts := []remoteapi.Account{{ID: "job", Projects: []string{"/work"}}, {ID: "own"}}
	if in, out := remoteModelsIn(models, accounts, "/work"), remoteModelsIn(models, accounts, "/other"); len(in) != 3 || len(out) != 2 || out[0].ID != "small" {
		t.Errorf("a server's: %v in the project, %v outside", in, out)
	}
}

// The model menu of a server's chat on an account limited since to other
// projects opens on an account that can be chosen.
func TestServerModelMenuLeavesALimitedAccount(t *testing.T) {
	ui, remote, _ := limitsServer(t, 200, `{"accounts":[]}`)
	remote.accounts[0].Projects = []string{"/work"}
	remote.models = append(remote.models, remoteapi.Model{Account: "key", Label: "other", Name: "Other model", ID: "other"})
	remote.modelMenu()
	menuShows(t, ui, "Other model")
	if slices.Contains(visibleTexts(ui.model.open.content), "GPT") {
		t.Error("the limited account's model is listed")
	}
	closeModelMenu(t, ui)
	remote.accounts[1].Projects = []string{"/work"}
	remote.modelMenu() // none left: it says so rather than open an empty menu
	if ui.model.open != nil {
		t.Error("an empty model menu")
	}
}

// The phone chooses the model of its next chat before its project: one
// limited to projects is among them, as on a server.
func TestPhoneChoosesALimitedModelForANewChat(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	job := agent.Connection{ID: "job", Name: "Job", Provider: "vllm", Enabled: true, Projects: []string{projectEnvKey(localTarget, "/work")}}
	ui.connectionsList = []agent.Connection{job}
	ui.choices = map[string]agent.ModelChoice{"big · Job": {Connection: job, ID: "big"}}
	ui.cfg.Workspace, chat.Config.Workspace = "/other", "/other"
	if problem := ui.remoteModel(chat.ID, "big · Job", "", nil); problem == "" {
		t.Error("a chat outside the project takes it")
	}
	ui.current = nil // on the start screen
	if problem := ui.remoteModel("", "big · Job", "", nil); problem != "" || ui.cfg.Model != "big" {
		t.Errorf("for a new chat: %q, model %q", problem, ui.cfg.Model)
	}
}

func TestFolderOfAConnectionsProject(t *testing.T) {
	for key, want := range map[string]string{
		projectEnvKey(localTarget, "/home/me/My project"):  "/home/me/My project",
		projectEnvKey(sshTarget("box"), "/srv/My project"): "/srv/My project",
		"/srv/My project": "/srv/My project", `C:\My project`: `C:\My project`,
	} {
		if got := folderOfKey(key); got != want {
			t.Errorf("%q: %q, want %q", key, got, want)
		}
	}
}
