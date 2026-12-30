// SPDX-License-Identifier: MPL-2.0

package ui

// The SSH machines' projects and chats, as the phone sees them: beside this
// computer's, as in the sidebar. The state carries the machines and the
// projects on them as a headless server's does (internal/server/machines.go),
// so the phone shows and picks them the same way.
//
// The same path can be a folder of this computer and of a machine, and a
// project's path is all the phone sends back. A machine's folder therefore
// has the sidebar's key for a name there, "ssh:<machine>|<path>" (groupKey):
// what the phone asks for never runs on another computer.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"1loop/internal/core"
	"1loop/internal/remoteapi"
	"1loop/internal/sshmachine"
)

var (
	errMachineGone = errors.New("This SSH machine is no longer in Settings → Remote")
	errNoProject   = errors.New("Choose a registered project")
)

// phoneFolder names a folder for the phone: its path, or its key on an SSH
// machine.
func phoneFolder(machineID, folder string) string {
	if machineID == "" || folder == "" {
		return folder
	}
	return groupKey(sshTarget(machineID), folder)
}

// phonePlace is the target and the folder there a phone's name stands for.
func phonePlace(name string) (projectTarget, string) {
	if key, ok := strings.CutPrefix(name, "ssh:"); ok {
		if id, folder, ok := strings.Cut(key, "|"); ok {
			return sshTarget(id), folder
		}
	}
	return localTarget, name
}

// phoneProject is phonePlace for a project listed in 1loop; ok is false for
// any other folder.
func (ui *desktopUI) phoneProject(name string) (target projectTarget, folder string, ok bool) {
	target, folder = phonePlace(name)
	if target.kind == targetSSH {
		_, known := ui.machineSettings(target.id)
		return target, folder, known && slices.Contains(ui.machineProjects[target.id], folder)
	}
	return target, folder, slices.Contains(ui.projects, folder)
}

// phoneLists says whether the phone lists a chat: this computer's, and those
// of the SSH machines in Settings, as the sidebar does.
func (ui *desktopUI) phoneLists(chat *conversation) bool {
	if chat.Config.MachineID == "" {
		return true
	}
	_, known := ui.machineSettings(chat.Config.MachineID)
	return known
}

// phoneProjects are the projects the phone lists, with their worktrees and
// the SSH machines they are on: part of the state, and the "projects" event.
func (ui *desktopUI) phoneProjects() map[string]any {
	projects := append([]string{}, ui.projects...)
	worktrees := map[string]string{}
	for folder, project := range ui.worktrees {
		worktrees[folder] = project
	}
	machines := []map[string]string{} // by their label: never a key path
	projectMachines := map[string]string{}
	for _, machine := range ui.sshMachines {
		machines = append(machines, map[string]string{"id": machine.ID, "label": machine.Label(), "projects": machine.Projects})
		for _, folder := range ui.machineProjects[machine.ID] {
			name := phoneFolder(machine.ID, folder)
			projects = append(projects, name)
			projectMachines[name] = machine.ID
		}
	}
	return map[string]any{"projects": projects, "worktrees": worktrees, "machines": machines, "projectMachines": projectMachines}
}

// phoneWorkspace is the folder the phone's new chats start in: the window's.
func (ui *desktopUI) phoneWorkspace() string {
	return phoneFolder(ui.cfg.MachineID, ui.cfg.Workspace)
}

// useMachineProject makes a machine's project the window's place for a new
// chat the phone starts. Nothing connects here: the chat's run does, and
// says when it cannot.
func (ui *desktopUI) useMachineProject(id, folder string) {
	if ui.server != nil {
		ui.useComputer()
	}
	if ui.cfg.MachineID == "" {
		ui.localWorkspace = ui.cfg.Workspace // where "This computer" comes back to
	}
	ui.cfg.MachineID, ui.cfg.Workspace, ui.cfg.Scratch = id, folder, ""
	ui.machine.SetText(ui.targetLabel())
}

// notOnMachine refuses for a machine's project what the phone can do only
// with this computer's folders.
func (ui *desktopUI) notOnMachine(target projectTarget, what string) error {
	return fmt.Errorf("This project is on %s: %s", ui.targetLabelOf(target.id), what)
}

// requestMachine is the SSH machine a request names, by its ID.
func (server *remoteServer) requestMachine(w http.ResponseWriter, id string) (machine *sshmachine.Machine, ok bool) {
	server.onUI(func() { machine = server.ui.machineFor(id) })
	if machine == nil {
		core.Fail(w, http.StatusNotFound, errMachineGone.Error())
	}
	return machine, machine != nil
}

// machineFolders is GET /api/projects?machine=: the folders of a machine a
// project can be chosen from.
func (server *remoteServer) machineFolders(w http.ResponseWriter, r *http.Request, id string) {
	machine, ok := server.requestMachine(w, id)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	folders, err := remoteapi.MachineProjectFolders(ctx, machine, r.URL.Query().Get("path"))
	if err != nil {
		core.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	core.WriteJSON(w, http.StatusOK, folders)
}

// addMachineProject is POST /api/projects with a machine: a folder of it
// becomes a project.
func (server *remoteServer) addMachineProject(w http.ResponseWriter, r *http.Request, id, requested string, create bool) {
	machine, ok := server.requestMachine(w, id)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	folder, _, err := remoteapi.MachineFolder(ctx, machine, requested, create)
	if err != nil {
		core.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var reply map[string]any
	server.onUI(func() {
		server.ui.ensureMachineProject(id, folder)
		server.ui.renderChats()
		server.ui.save()
		reply = server.ui.phoneProjects()
	})
	server.broadcast("projects", reply)
	reply = maps.Clone(reply) // the event is written meanwhile
	reply["workspace"] = phoneFolder(id, folder)
	core.WriteJSON(w, http.StatusOK, reply)
}
