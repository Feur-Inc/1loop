// SPDX-License-Identifier: MPL-2.0

package ui

// Settings → Projects: the folder of this computer New project creates its
// folders in. Until one is chosen, that is beside the last project. Folders
// added to New project one by one stay where they are, whatever is set here.

import (
	"os"
	"path/filepath"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/platform"
	registry "1loop/internal/settings"
)

// newProjectsFolder is where Create makes a new folder of this computer: in
// the folder chosen in the settings, else beside the last project, else in
// the home folder.
func (ui *desktopUI) newProjectsFolder() string {
	if ui.newProjects != "" {
		return ui.newProjects
	}
	if ui.localWorkspace == "" && len(ui.projects) == 0 {
		home, _ := os.UserHomeDir()
		return home
	}
	return filepath.Dir(ui.lastLocalWorkspace())
}

// setNewProjects chooses the folder new projects are created in, "" for
// beside the last project.
func (ui *desktopUI) setNewProjects(folder string) {
	if folder == ui.newProjects {
		return
	}
	ui.newProjects = folder
	platform.Devf("ui", "new projects folder chosen: %v", folder != "")
	ui.save()
	if ui.prefs != nil && ui.prefs.page == pageProjects {
		ui.prefs.redraw()
	}
}

// projectSettings is Projects.
func (ui *desktopUI) projectSettings() fyne.CanvasObject {
	view := ui.prefs
	says := ui.newProjectsFolder()
	buttons := container.New(layout.NewCustomPaddedHBoxLayout(4))
	if ui.newProjects == "" {
		says = "Next to your last project. Now: " + says
	} else {
		buttons.Add(newRow("Reset", nil, styleChip, func() { ui.setNewProjects("") }))
	}
	buttons.Add(newRow("Change…", nil, styleOutline, ui.chooseNewProjects))
	return container.NewVBox(view.pageTitle(pageProjects, "", nil),
		card(view.rowSaying(registry.KeyNewProjects, says, buttons)))
}

// chooseNewProjects asks for the folder new projects are created in.
func (ui *desktopUI) chooseNewProjects() {
	ui.pick(pickRequest{title: "Folder for new projects", start: ui.newProjectsFolder(), folder: true}, func(paths []string) {
		if len(paths) == 0 {
			return
		}
		folder, err := agent.ResolveWorkspace(paths[0])
		if err != nil {
			ui.notice("Folder for new projects", err.Error())
			return
		}
		ui.setNewProjects(folder)
	})
}
