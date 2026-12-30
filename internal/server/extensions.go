// SPDX-License-Identifier: MPL-2.0

package server

// The server as the place extensions are installed in (internal/extensions):
// an installer agent's project is in the projects folder, the only one a
// server, or the phone's own engine, may use.

import (
	"1loop/internal/extensions"
	"1loop/internal/remoteapi"
)

func (server *headlessServer) extensionsChanged() {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.broadcastLocked("extensions", map[string]bool{"changed": true})
}

func (server *headlessServer) extensionHost() extensions.Host {
	return extensions.Host{
		Changed:  server.extensionsChanged,
		Projects: server.projectBase,
		StartChat: func(project, title, brief string) (string, string, error) {
			folder, err := remoteapi.ProjectFolder(server.projectBase(), project, false)
			if err != nil {
				return "", "", err
			}
			server.mu.Lock()
			err = server.registerProjectLocked(folder)
			server.mu.Unlock()
			if err != nil {
				return "", "", err
			}
			chat, err := loopyHost{server}.StartChat(folder, title, brief)
			return folder, chat, err
		},
	}
}
