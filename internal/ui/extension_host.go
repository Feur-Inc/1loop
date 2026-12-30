// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/extensions"
)

// extensionHost is this computer, for the extensions installed here from
// the window or from a paired phone. Its functions run off the interface's
// thread.
func (ui *desktopUI) extensionHost() extensions.Host {
	return extensions.Host{
		Changed: func() {
			if ui.remote != nil {
				ui.remote.broadcast("extensions", map[string]bool{"changed": true})
			}
			if ui.ctx.Err() == nil {
				fyne.DoAndWait(ui.extensionsChanged)
			}
		},
		Projects: extensions.DocumentsFolder,
		StartChat: func(project, title, brief string) (string, string, error) {
			project, err := agent.ResolveWorkspace(project)
			if err != nil {
				return "", "", err
			}
			chat, err := loopyDesktop{ui}.StartChat(project, title, brief)
			return project, chat, err
		},
	}
}
