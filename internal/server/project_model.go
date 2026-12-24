// SPDX-License-Identifier: MPL-2.0

package server

// A project's default model (#771), kept in the server's config.json
// beside its projects: a new chat of the project, or of one of its
// worktrees, starts on that account, model and effort. Without one, a new
// chat takes the model last chosen, as before. Paired clients read and
// change it with GET and POST /api/projects/model.

import (
	"net/http"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

// projectModelLocked is the default model of the project a folder is, or
// that a worktree folder belongs to.
func (server *headlessServer) projectModelLocked(folder string) (remoteapi.ProjectModel, bool) {
	if project := server.worktrees[folder]; project != "" {
		folder = project
	}
	model, ok := server.projectModels[folder]
	return model, ok && model.Model != ""
}

// withProjectModelLocked is cfg on its project's default model, when the
// project has one that is still offered; cfg as it is otherwise.
func (server *headlessServer) withProjectModelLocked(cfg agent.Config) agent.Config {
	model, ok := server.projectModelLocked(cfg.Workspace)
	if !ok {
		return cfg
	}
	for _, choice := range server.choicesForLocked(cfg) {
		if choice.Connection.ID != model.Account || choice.ID != model.Model {
			continue
		}
		next := server.configFor(choice, cfg)
		next.Workspace, next.Scratch, next.MachineID, next.RanWith = cfg.Workspace, cfg.Scratch, cfg.MachineID, nil
		next.ClearSessions()
		if model.Effort != "" && agent.Contains(choice.Efforts, model.Effort) {
			next.Effort = model.Effort
		}
		return next
	}
	return cfg // the account or the model is gone, or limited to other projects: the usual choice
}

// readProjectModel is GET /api/projects/model?path=.
func (server *headlessServer) readProjectModel(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	path := server.projectEnvPath(w, r.URL.Query().Get("path"))
	if path == "" {
		return
	}
	model := server.projectModels[path]
	model.Path = path
	core.WriteJSON(w, 200, model)
}

// saveProjectModel is POST /api/projects/model with {path, account, model,
// effort}; an empty model forgets the project's default.
func (server *headlessServer) saveProjectModel(w http.ResponseWriter, r *http.Request) {
	var args remoteapi.ProjectModel
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Send the project and its model")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	path := server.projectEnvPath(w, args.Path)
	if path == "" {
		return
	}
	if args.Model != "" {
		found := false
		for _, choice := range agent.ChoicesIn(server.choices, path) {
			if choice.Connection.ID == args.Account && choice.ID == args.Model {
				found = true
				if args.Effort != "" && !agent.Contains(choice.Efforts, args.Effort) {
					core.Fail(w, 400, "Unsupported reasoning level")
					return
				}
			}
		}
		if !found {
			core.Fail(w, 400, "Unknown model")
			return
		}
	}
	previous, had := server.projectModels[path]
	if args.Model == "" {
		delete(server.projectModels, path)
	} else {
		if server.projectModels == nil {
			server.projectModels = map[string]remoteapi.ProjectModel{}
		}
		server.projectModels[path] = remoteapi.ProjectModel{Account: args.Account, Model: args.Model, Effort: args.Effort}
	}
	if err := server.saveSettingsLocked(); err != nil {
		if had {
			server.projectModels[path] = previous
		} else {
			delete(server.projectModels, path)
		}
		core.Fail(w, 500, "Unable to save the default model")
		return
	}
	model := server.projectModels[path]
	model.Path = path
	core.WriteJSON(w, 200, model)
}
