// SPDX-License-Identifier: MPL-2.0

package ui

// Connections limited to some projects (#613,
// internal/agent/connection_projects.go): the Projects row of a
// connection's page, and what this computer offers in each project. A
// project of this computer or of an SSH machine is named by projectEnvKey;
// a server names its own by their folder.

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"

	"1loop/internal/agent"
)

// projectKeyOf names the project a configuration works in, a worktree's
// being the one it was made from; "" without a folder.
func (ui *desktopUI) projectKeyOf(cfg agent.Config) string {
	switch {
	case cfg.Workspace == "" || cfg.InScratch():
		return ""
	case cfg.MachineID != "":
		return projectEnvKey(sshTarget(cfg.MachineID), cfg.Workspace)
	}
	project := cfg.Workspace
	if owner := ui.worktrees[project]; owner != "" {
		project = owner
	}
	return projectEnvKey(localTarget, project)
}

// choicesFor are the models offered where cfg works.
func (ui *desktopUI) choicesFor(cfg agent.Config) map[string]agent.ModelChoice {
	return agent.ChoicesIn(ui.choices, ui.projectKeyOf(cfg))
}

// outsideProjects is why cfg's connection may not be used where it works,
// "" when it may.
func (ui *desktopUI) outsideProjects(cfg agent.Config) string {
	for _, conn := range ui.connectionsList {
		if conn.ID == cfg.ConnectionID {
			if err := conn.OutsideProjects(ui.projectKeyOf(cfg)); err != nil {
				return err.Error() + "."
			}
		}
	}
	return ""
}

// leaveLimitedModel puts the new chat about to start on the first model
// offered in its project, when the selected one is limited to others. The
// user's own choice comes back with the next project that has it, as after
// a project's default model (restoreChosenModel).
func (ui *desktopUI) leaveLimitedModel() {
	if ui.server != nil || ui.current != nil || ui.outsideProjects(ui.cfg) == "" {
		return
	}
	offered := ui.choicesFor(ui.cfg)
	for _, label := range ui.model.Options {
		choice, ok := offered[label]
		if !ok {
			continue
		}
		if ui.chosenModel == nil {
			ui.chosenModel = &chosenModel{label: ui.model.Selected, effort: ui.cfg.Effort}
		}
		ui.selectChosen(label, choice, ui.cfg.Effort)
		ui.chosenModel.applied = projectModelMark{label: ui.model.Selected, effort: ui.cfg.Effort}
		return
	}
}

// allowedModel is cfg on a model it may use where it works: the first one
// offered there, when its connection is limited to other projects. What
// Loopy runs on this computer's own model goes through it.
func (ui *desktopUI) allowedModel(cfg agent.Config) agent.Config {
	offered := ui.choicesFor(cfg)
	if len(offered) == 0 || ui.outsideProjects(cfg) == "" {
		return cfg // without any, the run says why
	}
	label := slices.MinFunc(slices.Collect(maps.Keys(offered)), func(left, right string) int {
		a, b := offered[left], offered[right]
		return cmp.Or(strings.Compare(a.Connection.ID, b.Connection.ID), agent.CompareModels(a, b), strings.Compare(left, right))
	})
	return configOn(offered[label], cfg)
}

// localProjects are the projects a connection is limited to as this
// computer's clients name them: by their folder. An SSH machine's keep
// their key, which is no folder of this computer.
func localProjects(conn agent.Connection) []string {
	var projects []string
	for _, key := range conn.Projects {
		projects = append(projects, strings.TrimPrefix(key, projectEnvKey(localTarget, "")))
	}
	return projects
}

// project is the project of the server's open chat, or of the one about to
// start there; "" without a folder.
func (remote *remoteDesktop) project() string {
	folder := remote.workspace()
	if remote.current == "" && remote.parent.server == remote { // a new chat: the project chosen for it
		folder = remote.parent.cfg.Workspace
	}
	for _, chat := range remote.chats {
		if chat.ID == remote.current && chat.Scratch {
			return ""
		}
	}
	if project := remote.worktrees[folder]; project != "" {
		return project
	}
	return folder
}

// projectChoice is a project a connection can be limited to.
type projectChoice struct{ key, name, detail string }

// projectChoices are this computer's projects and its SSH machines'.
func (ui *desktopUI) projectChoices() []projectChoice {
	var choices []projectChoice
	for _, project := range ui.projects {
		if ui.worktrees[project] == "" {
			choices = append(choices, projectChoice{projectEnvKey(localTarget, project), targetProjectName(localTarget, project), project})
		}
	}
	for _, machine := range ui.sshMachines {
		target := sshTarget(machine.ID)
		for _, project := range ui.machineProjects[machine.ID] {
			choices = append(choices, projectChoice{projectEnvKey(target, project), targetProjectName(target, project), machine.Label() + " · " + project})
		}
	}
	return choices
}

// projectChoices are the server's projects, as last listed.
func (remote *remoteDesktop) projectChoices() []projectChoice {
	var choices []projectChoice
	listed := remote.projects
	if len(listed) == 0 { // the settings' own connection to it lists none
		listed = remote.parent.serverProjects[remote.client.address.URL]
	}
	for _, project := range listed {
		if remote.worktrees[project] == "" {
			choices = append(choices, projectChoice{project, targetProjectName(projectTarget{kind: targetServer}, project), project})
		}
	}
	return choices
}

// projectsText says which projects a connection is limited to.
func projectsText(projects []string, choices []projectChoice) string {
	switch len(projects) {
	case 0:
		return "Every project"
	case 1:
		for _, choice := range choices {
			if choice.key == projects[0] {
				return "Only in " + choice.name
			}
		}
		return "Only in 1 project"
	}
	return fmt.Sprintf("Only in %d projects", len(projects))
}

// connectionProjects is the Projects row of a connection's page: it changes
// draft, saved with the page.
func (ui *desktopUI) connectionProjects(draft *agent.Connection, choices []projectChoice) fyne.CanvasObject {
	var button *tapRow
	button = newRow(projectsText(draft.Projects, choices), iconChevronRight, styleOutline, func() {
		ui.chooseProjects(draft.Projects, choices, func(projects []string) {
			draft.Projects = projects
			button.SetText(projectsText(projects, choices))
		})
	})
	button.iconAfter = true
	return settingRow("Projects", "Where its models can be used, by chats, subchats and automatic resumption.", button)
}

// folderOfKey is the folder in a project's name: after the computer it is on
// (projectEnvKey), or the whole of a server's, which may have spaces.
func folderOfKey(key string) string {
	if target, folder, ok := strings.Cut(key, " "); ok && (target == localTarget.key() || strings.HasPrefix(target, sshTarget("").key())) {
		return folder
	}
	return key
}

// chooseProjects is the sheet that chooses a connection's projects.
func (ui *desktopUI) chooseProjects(current []string, choices []projectChoice, done func([]string)) {
	chosen := slices.Clone(current)
	for _, key := range current { // one no longer listed can still be turned off
		if !slices.ContainsFunc(choices, func(choice projectChoice) bool { return choice.key == key }) {
			folder := folderOfKey(key)
			choices = append(slices.Clone(choices), projectChoice{key, targetProjectName(localTarget, folder), folder + " · no longer listed"})
		}
	}
	var rows []fyne.CanvasObject
	for _, choice := range choices {
		rows = append(rows, settingRow(choice.name, choice.detail, newToggle(slices.Contains(chosen, choice.key), func(on bool) {
			chosen = slices.DeleteFunc(chosen, func(key string) bool { return key == choice.key })
			if on {
				chosen = append(chosen, choice.key)
			}
		})))
	}
	if len(rows) == 0 {
		rows = append(rows, settingRow("No project yet", "Add a project first.", nil))
	}
	list := container.NewVScroll(clearOfBar(card(rows...)))
	list.SetMinSize(fyne.NewSize(0, fyne.Min(360, list.Content.MinSize().Height+6)))
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	apply := newRow("Done", nil, stylePrimary, func() {
		dialog.dismiss()
		if len(chosen) == 0 {
			chosen = nil
		}
		done(chosen)
	})
	dialog = ui.modal("Projects of this connection", container.NewBorder(
		padded(0, 12, 0, 0, note("Turn on the projects that may use it. With none on, it is offered everywhere.")), nil, nil, nil, list), 560, nil, cancel, apply)
}
