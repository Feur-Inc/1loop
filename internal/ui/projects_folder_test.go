// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A new project goes in the folder chosen in the settings, made again if it
// is gone, and beside the last project once Reset. A folder added to the
// dialog stays where it is.
func TestNewProjectsFolder(t *testing.T) {
	ui, _ := deleteTreeWindow(t)
	ui.statePath = filepath.Join(t.TempDir(), "state.json")
	last, _ := filepath.EvalSymlinks(t.TempDir())
	chosen, _ := filepath.EvalSymlinks(t.TempDir())
	ui.projects, ui.localWorkspace = []string{filepath.Join(last, "app")}, ""
	ui.settings()
	ui.prefs.showNow(pageProjects)
	if page := texts(ui.prefs.column); !contains(page, "Next to your last project. Now: "+last) || contains(page, "Reset") {
		t.Errorf("with no folder chosen, the page shows %q", page)
	}

	ui.setNewProjects(chosen)
	if page := texts(ui.prefs.column); !contains(page, chosen) || !contains(page, "Reset") {
		t.Errorf("with a folder chosen, the page shows %q", page)
	}
	ui.persist(true)
	if state, err := readSavedState(ui.statePath); err != nil || state.NewProjects != chosen {
		t.Errorf("saved %q (%v)", state.NewProjects, err)
	}
	form := ui.newProjectForm(localTarget)
	form.name.SetText("fresh")
	want := filepath.Join(chosen, "fresh")
	if hint := strings.Join(texts(form.hint), " "); !strings.Contains(hint, want) {
		t.Errorf("the dialog says %q", hint)
	}
	if err := os.RemoveAll(chosen); err != nil {
		t.Fatal(err)
	}
	if made := makeProject(t, form, "fresh"); made.open != want {
		t.Errorf("made %q, want %q", made.open, want)
	}

	elsewhere, _ := filepath.EvalSymlinks(t.TempDir())
	form = ui.newProjectForm(localTarget)
	form.addFolderRow(elsewhere)
	if made := makeProject(t, form, "other"); made.open != elsewhere {
		t.Errorf("an added folder opens %q, want %q", made.open, elsewhere)
	}

	ui.prefs.closeNow() // the picker's answer may come once the settings are closed
	ui.setNewProjects(elsewhere)
	if ui.prefs.open || len(ui.prefs.frames) > 0 {
		t.Errorf("a change with the settings closed: open %v, %d pages", ui.prefs.open, len(ui.prefs.frames))
	}

	ui.setNewProjects("")
	ui.projects = []string{filepath.Join(last, "app")}
	if got := ui.newProjectsFolder(); got != last {
		t.Errorf("after Reset, new projects go in %q, want %q", got, last)
	}
}
