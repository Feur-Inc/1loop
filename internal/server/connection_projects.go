// SPDX-License-Identifier: MPL-2.0

package server

// Connections limited to some of the server's projects (#613,
// internal/agent/connection_projects.go). A project is its folder.

import (
	"slices"

	"1loop/internal/agent"
)

// projectOfLocked is the project a configuration works in: its folder's, or
// that of the worktree it is; "" without a folder.
func (server *headlessServer) projectOfLocked(cfg agent.Config) string {
	if cfg.InScratch() {
		return ""
	}
	if project := server.worktrees[cfg.Workspace]; project != "" {
		return project
	}
	return cfg.Workspace
}

// choicesForLocked are the models offered where cfg works.
func (server *headlessServer) choicesForLocked(cfg agent.Config) map[string]agent.ModelChoice {
	return agent.ChoicesIn(server.choices, server.projectOfLocked(cfg))
}

// leaveLimitedModelLocked is a new chat's configuration, on another model
// when its connection is limited to other projects: the first one offered.
func (server *headlessServer) leaveLimitedModelLocked(cfg agent.Config) agent.Config {
	connection, ok := server.connectionLocked(cfg.ConnectionID)
	if !ok || connection.UsedIn(server.projectOfLocked(cfg)) {
		return cfg
	}
	var offered []agent.ModelChoice
	for _, choice := range server.choicesForLocked(cfg) {
		offered = append(offered, choice)
	}
	if len(offered) == 0 {
		return cfg // the run says why
	}
	next := server.configFor(slices.MinFunc(offered, agent.CompareModels), cfg)
	next.Workspace, next.Scratch, next.MachineID, next.RanWith = cfg.Workspace, cfg.Scratch, cfg.MachineID, nil
	next.ClearSessions()
	return next
}
