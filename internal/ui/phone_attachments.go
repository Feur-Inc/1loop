// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/http"
	"slices"

	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

func (server *remoteServer) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	var target projectTarget
	var folder string
	known := false
	server.onUI(func() {
		name := r.URL.Query().Get("workspace")
		if name == "" {
			name = server.ui.phoneWorkspace()
		}
		target, folder, known = server.ui.phoneProject(name)
	})
	if target.kind != targetSSH || !known {
		server.projectFiles(remoteapi.UploadAttachment)(w, r)
		return
	}
	if machine, ok := server.requestMachine(w, target.id); ok {
		remoteapi.UploadMachineAttachment(w, r, machine, folder)
	}
}

// projectFiles runs handler in one of the desktop's projects. An SSH
// machine's files are not served, as on a headless server.
func (server *remoteServer) projectFiles(handler func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		server.inProject(w, r, handler)
	}
}

func (server *remoteServer) inProject(w http.ResponseWriter, r *http.Request, handler func(http.ResponseWriter, *http.Request, string)) {
	workspace := r.URL.Query().Get("workspace")
	allowed := false
	var refused error
	server.onUI(func() {
		if workspace == "" {
			workspace = server.ui.phoneWorkspace()
		}
		if target, _ := phonePlace(workspace); target.kind == targetSSH {
			refused = server.ui.notOnMachine(target, "the phone browses this computer's files only. Open a terminal there, or ask the agent")
			return
		}
		allowed = workspace == server.ui.phoneWorkspace() || slices.Contains(server.ui.projects, workspace) || server.ui.worktrees[workspace] != ""
	})
	if refused != nil {
		core.Fail(w, http.StatusConflict, refused.Error())
		return
	}
	if !allowed {
		core.Fail(w, 403, "Choose an existing project")
		return
	}
	handler(w, r, workspace)
}
