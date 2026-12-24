// SPDX-License-Identifier: MPL-2.0

package server

// Connections limited to some of the server's projects (#613,
// internal/agent/connection_projects.go). A project is its folder.

import (
	"cmp"
	"maps"
	"slices"
	"strings"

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

// compareListedLocked orders the models as the clients list them.
func (server *headlessServer) compareListedLocked(left, right string) int {
	a, b := server.choices[left], server.choices[right]
	return cmp.Or(strings.Compare(a.Connection.ID, b.Connection.ID), agent.CompareModels(a, b), strings.Compare(left, right))
}

// leaveLimitedModelLocked is a new chat's configuration, on another model
// when its connection is limited to other projects: the first one listed,
// which the phone app shows before the chat starts.
func (server *headlessServer) leaveLimitedModelLocked(cfg agent.Config) agent.Config {
	connection, ok := server.connectionLocked(cfg.ConnectionID)
	if !ok || connection.UsedIn(server.projectOfLocked(cfg)) {
		return cfg
	}
	offered := server.choicesForLocked(cfg)
	if len(offered) == 0 {
		return cfg // the run says why
	}
	first := slices.MinFunc(slices.Collect(maps.Keys(offered)), server.compareListedLocked)
	next := server.configFor(offered[first], cfg)
	next.Workspace, next.Scratch, next.MachineID, next.RanWith = cfg.Workspace, cfg.Scratch, cfg.MachineID, nil
	next.ClearSessions()
	return next
}
