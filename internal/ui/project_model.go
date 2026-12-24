// SPDX-License-Identifier: MPL-2.0

package ui

// A project's default model (#771): optional, set from the project's menu
// ("Default model…"). A new chat of the project, or of one of its
// worktrees, starts on that account, model and effort; without one, a new
// chat takes the model last chosen, as before. A chat already made keeps
// its own model. This computer's and SSH machines' projects keep theirs
// here (projectEnvKey); a server's keep theirs on the server
// (GET and POST /api/projects/model).

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

// projectModelOf is the default model of a project of this computer or of
// an SSH machine; ok is false without one.
func (ui *desktopUI) projectModelOf(target projectTarget, project string) (remoteapi.ProjectModel, bool) {
	model, ok := ui.projectModels[projectEnvKey(target, project)]
	return model, ok && model.Model != ""
}

// keepProjectModel keeps a project's default model; an empty one forgets it.
func (ui *desktopUI) keepProjectModel(target projectTarget, project string, model remoteapi.ProjectModel) {
	key := projectEnvKey(target, project)
	model.Path = ""
	if model.Model == "" {
		if _, ok := ui.projectModels[key]; ok {
			delete(ui.projectModels, key)
			ui.save()
		}
		return
	}
	if ui.projectModels == nil {
		ui.projectModels = map[string]remoteapi.ProjectModel{}
	}
	ui.projectModels[key] = model
	ui.save()
}

// useProjectModel puts the new chat about to start on its project's
// default model, when the project has one that is still offered. A project
// without one gets back the model the user chose last: a default never
// becomes the next project's.
func (ui *desktopUI) useProjectModel() {
	ui.applyProjectModel()
	ui.leaveLimitedModel()
}

func (ui *desktopUI) applyProjectModel() {
	if ui.server != nil || ui.cfg.InScratch() || ui.cfg.Workspace == "" {
		return // a server's new chats take theirs there
	}
	target, project := localTarget, ui.cfg.Workspace
	if ui.cfg.MachineID != "" {
		target = sshTarget(ui.cfg.MachineID)
	} else if owner := ui.worktrees[project]; owner != "" {
		project = owner
	}
	label, choice, ok := ui.projectModelChoice(target, project)
	if !ok {
		ui.restoreChosenModel()
		return
	}
	if ui.chosenModel == nil { // the user's own choice, before a project's default took its place
		ui.chosenModel = &chosenModel{label: ui.model.Selected, effort: ui.cfg.Effort}
	}
	model, _ := ui.projectModelOf(target, project)
	ui.selectChosen(label, choice, model.Effort)
	ui.chosenModel.applied = projectModelMark{label: ui.model.Selected, effort: ui.cfg.Effort}
}

// chosenModel is the model the user chose last, kept while project
// defaults are on screen, and the default last put in its place.
type chosenModel struct {
	label, effort string
	applied       projectModelMark
}

type projectModelMark struct{ label, effort string }

// restoreChosenModel puts back the user's own choice when a project's
// default is still selected; a model the user picked since stays.
func (ui *desktopUI) restoreChosenModel() {
	chosen := ui.chosenModel
	if chosen == nil {
		return
	}
	ui.chosenModel = nil
	if (projectModelMark{label: ui.model.Selected, effort: ui.cfg.Effort}) != chosen.applied {
		return // the user changed the model since: that is the last chosen
	}
	if choice, ok := ui.choices[chosen.label]; ok {
		ui.selectChosen(chosen.label, choice, chosen.effort)
	}
}

// projectModelChoice is a project's default model as the picker names it.
func (ui *desktopUI) projectModelChoice(target projectTarget, project string) (string, agent.ModelChoice, bool) {
	model, ok := ui.projectModelOf(target, project)
	if !ok {
		return "", agent.ModelChoice{}, false
	}
	for label, choice := range agent.ChoicesIn(ui.choices, projectEnvKey(target, project)) {
		if choice.Connection.ID == model.Account && choice.ID == model.Model {
			return label, choice, true
		}
	}
	return "", agent.ModelChoice{}, false // the account or the model is gone, or limited to other projects: the usual choice
}

// selectChosen selects a model and, when it offers it, an effort, for the
// new chat about to start.
func (ui *desktopUI) selectChosen(label string, choice agent.ModelChoice, effort string) {
	if effort != "" && agent.Contains(choice.Efforts, effort) {
		ui.cfg.Effort = effort // selectModel keeps it: the model offers it
	}
	ui.model.Selected = label
	ui.selectModel(choice)
	ui.cfg.ClearSessions()
	ui.cfg.RanWith = nil
}

// projectModelAction is the project menu's "Default model…".
func (ui *desktopUI) projectModelAction(target projectTarget, project string) menuAction {
	return menuAction{label: "Default model…", icon: iconSliders, run: func() { ui.editProjectModel(target, project) }}
}

// modelOption is a model the default can be: as the picker names it.
type modelOption struct {
	label, account, id string
	efforts            []string
	defaultEffort      string
}

func localModelOptions(choices map[string]agent.ModelChoice) []modelOption {
	var options []modelOption
	for label, choice := range choices {
		options = append(options, modelOption{label: label, account: choice.Connection.ID, id: choice.ID, efforts: choice.Efforts, defaultEffort: choice.DefaultEffort})
	}
	slices.SortFunc(options, func(a, b modelOption) int { return strings.Compare(a.label, b.label) })
	return options
}

// remoteModelsIn are the server's models that may be used in a project of
// its own: an account may be limited to others.
func remoteModelsIn(models []remoteapi.Model, accounts []remoteapi.Account, project string) []remoteapi.Model {
	return slices.DeleteFunc(slices.Clone(models), func(model remoteapi.Model) bool {
		return slices.ContainsFunc(accounts, func(account remoteapi.Account) bool {
			return account.ID == model.Account && len(account.Projects) > 0 && !slices.Contains(account.Projects, project)
		})
	})
}

func remoteModelOptions(models []remoteapi.Model) []modelOption {
	var options []modelOption
	for _, model := range models {
		option := modelOption{label: model.Label, account: model.Account, id: model.ID, defaultEffort: model.DefaultEffort}
		for _, effort := range model.Efforts {
			option.efforts = append(option.efforts, effort.Value)
		}
		options = append(options, option)
	}
	slices.SortFunc(options, func(a, b modelOption) int { return strings.Compare(a.label, b.label) })
	return options
}

// editProjectModel opens a project's default model in the editor, read
// from the server for a server's project, and keeps it where it was.
func (ui *desktopUI) editProjectModel(target projectTarget, project string) {
	title := "Default model · " + targetProjectName(target, project)
	if target.kind != targetServer {
		current, _ := ui.projectModelOf(target, project)
		ui.projectModelEditor(title, localModelOptions(agent.ChoicesIn(ui.choices, projectEnvKey(target, project))), current, func(model remoteapi.ProjectModel) {
			ui.keepProjectModel(target, project, model)
		})
		return
	}
	client, err := ui.serverClient(target)
	if err != nil {
		ui.notice("Default model", err.Error())
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
		defer cancel()
		var current remoteapi.ProjectModel
		var state struct {
			Settings struct {
				Models   []remoteapi.Model
				Accounts []remoteapi.Account
			}
		}
		err := client.json(ctx, "GET", "/api/projects/model?path="+url.QueryEscape(project), nil, &current)
		if err != nil {
			err = fmt.Errorf("This server does not keep default models (update it): %w", err)
		} else {
			err = client.json(ctx, "GET", "/api/state", nil, &state)
		}
		fyne.Do(func() {
			if err != nil {
				ui.notice("Default model", err.Error())
				return
			}
			ui.projectModelEditor(title, remoteModelOptions(remoteModelsIn(state.Settings.Models, state.Settings.Accounts, project)), current, func(model remoteapi.ProjectModel) {
				model.Path = project
				go func() {
					ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
					defer cancel()
					if err := client.json(ctx, "POST", "/api/projects/model", model, nil); err != nil {
						fyne.Do(func() { ui.notice("Default model", "The server did not keep the default model: "+err.Error()) })
					}
				}()
			})
		})
	}()
}

// noProjectModel is the editor's first choice: no default.
const noProjectModel = "None: the model last chosen"

// projectModelEditor is the sheet that chooses a project's default model
// and its effort; save gets the choice (an empty Model for none).
func (ui *desktopUI) projectModelEditor(title string, options []modelOption, current remoteapi.ProjectModel, save func(remoteapi.ProjectModel)) {
	byLabel := map[string]modelOption{}
	labels := []string{noProjectModel}
	selected := noProjectModel
	for _, option := range options {
		byLabel[option.label] = option
		labels = append(labels, option.label)
		if option.account == current.Account && option.id == current.Model {
			selected = option.label
		}
	}
	effortLabel := func(effort string) string {
		if effort == "" {
			return "The model's default"
		}
		return agent.EffortLabel(effort)
	}
	effort := current.Effort
	efforts := newPicker(ui.window, "Effort", styleOutline, nil)
	effortBox := container.New(layout.NewCustomPaddedVBoxLayout(4), textLine("Effort", 12.5, colMuted), efforts.row)
	syncEfforts := func() {
		option, ok := byLabel[selected]
		if !ok || len(option.efforts) == 0 {
			effort = ""
			effortBox.Hide() // the model has no reasoning levels
			return
		}
		if effort != "" && !agent.Contains(option.efforts, effort) {
			effort = ""
		}
		efforts.Options = []string{effortLabel("")}
		for _, value := range option.efforts {
			efforts.Options = append(efforts.Options, effortLabel(value))
		}
		efforts.Selected = effortLabel(effort)
		efforts.row.SetText(efforts.Selected)
		effortBox.Show()
	}
	efforts.onChanged = func(label string) {
		effort = ""
		for _, value := range byLabel[selected].efforts {
			if effortLabel(value) == label {
				effort = value
			}
		}
		efforts.row.SetText(label)
	}
	models := newPicker(ui.window, "Model", styleOutline, nil)
	models.Options, models.Selected = labels, selected
	models.row.SetText(selected)
	models.onChanged = func(label string) {
		selected = label
		models.row.SetText(label)
		syncEfforts()
	}
	syncEfforts()
	body := container.New(layout.NewCustomPaddedVBoxLayout(10),
		note("New chats of this project start on this model. Chats already made keep theirs. With none, a new chat takes the model last chosen."),
		container.New(layout.NewCustomPaddedVBoxLayout(4), textLine("Model", 12.5, colMuted), models.row),
		effortBox)
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	apply := newRow("Save", nil, stylePrimary, func() {
		model := remoteapi.ProjectModel{}
		if option, ok := byLabel[selected]; ok {
			model = remoteapi.ProjectModel{Account: option.account, Model: option.id, Effort: effort}
		}
		dialog.Hide()
		save(model)
	})
	dialog = ui.modal(title, body, 480, nil, cancel, apply)
}

// readProjectModel is GET /api/projects/model?path=: the default model of
// a project of this computer, for the phone.
func (server *remoteServer) readProjectModel(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	known := false
	var model remoteapi.ProjectModel
	server.onUI(func() {
		if known = slices.Contains(server.ui.projects, path); known {
			model, _ = server.ui.projectModelOf(localTarget, path)
		}
	})
	if !known {
		core.Fail(w, http.StatusBadRequest, "Choose a registered project")
		return
	}
	model.Path = path
	core.WriteJSON(w, http.StatusOK, model)
}

// saveProjectModel is POST /api/projects/model with {path, account, model,
// effort}: an empty model forgets the project's default.
func (server *remoteServer) saveProjectModel(w http.ResponseWriter, r *http.Request) {
	var args remoteapi.ProjectModel
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, http.StatusBadRequest, "Send the project and its model")
		return
	}
	problem := ""
	server.onUI(func() {
		if !slices.Contains(server.ui.projects, args.Path) {
			problem = "Choose a registered project"
			return
		}
		if args.Model != "" {
			options := localModelOptions(agent.ChoicesIn(server.ui.choices, projectEnvKey(localTarget, args.Path)))
			option := slices.IndexFunc(options, func(o modelOption) bool { return o.account == args.Account && o.id == args.Model })
			if option < 0 {
				problem = "Unknown model"
				return
			}
			if args.Effort != "" && !agent.Contains(options[option].efforts, args.Effort) {
				problem = "Unsupported reasoning level"
				return
			}
		}
		server.ui.keepProjectModel(localTarget, args.Path, args)
	})
	if problem != "" {
		core.Fail(w, http.StatusBadRequest, problem)
		return
	}
	model := args
	if model.Model == "" {
		model = remoteapi.ProjectModel{}
	}
	model.Path = args.Path
	core.WriteJSON(w, http.StatusOK, model)
}
