// SPDX-License-Identifier: MPL-2.0

package ui

// Updates of the desktop app from the release page (internal/update): a
// check at start and every six hours, a notification and a sidebar row when
// a version is out, and Settings → Updates to install it and restart.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/platform"
	registry "1loop/internal/settings"
	"1loop/internal/update"
)

type updateState struct {
	status    update.Status
	manifest  update.Manifest
	checked   time.Time
	checking  bool
	notified  string // the version already announced
	installer bool   // an installation is running
}

// checkRelease reads the release page's manifest. Tests replace it
// (main_test.go): a real check from a test finds every release newer than
// "dev" and opens its dialog in whatever test runs then.
var checkRelease = update.Check

// watchUpdates checks shortly after start, then every six hours, or after
// ten minutes when the release page did not answer.
func (ui *desktopUI) watchUpdates() {
	go func() {
		select {
		case <-ui.ctx.Done():
			return
		case <-time.After(20 * time.Second):
		}
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			fyne.Do(func() {
				if time.Since(ui.updates.checked) > 6*time.Hour {
					ui.checkUpdates()
				}
			})
			select {
			case <-ui.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// checkUpdates reads the release page.
func (ui *desktopUI) checkUpdates() {
	if ui.updates.checking || ui.updates.installer {
		return
	}
	ui.updates.checking = true
	ui.showUpdates()
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
		defer cancel()
		status, manifest := checkRelease(ctx, "desktop")
		fyne.Do(func() {
			ui.updates.checking = false
			if status.Latest != "" {
				ui.updates.status, ui.updates.manifest, ui.updates.checked = status, manifest, time.Now()
			} else { // no answer: the version already found stays offered
				ui.updates.status.Problem = status.Problem
			}
			platform.Devf("update", "current %s latest %s available %v problem %q", status.Current, status.Latest, status.Available, status.Problem)
			if status.Available && ui.updates.notified != status.Latest {
				ui.updates.notified = status.Latest
				fyne.CurrentApp().SendNotification(fyne.NewNotification("1loop "+status.Latest+" is available", "Settings → Updates installs it and restarts 1loop."))
				var prompt *sheet
				later := newRow("Later", nil, styleOutline, func() { prompt.dismiss() })
				view := newRow("View update", nil, stylePrimary, func() {
					prompt.dismiss()
					ui.settings()
					ui.prefs.show("Updates")
				})
				prompt = ui.modal("1loop "+status.Latest+" is available", note("Review the release notes, then install when ready. Chats are kept."), 520, nil, later, view)
			}
			ui.showUpdates()
		})
	}()
}

// showUpdates draws, in every window, the sidebar's "Update available" row
// when there is one, and the Updates page.
func (ui *desktopUI) showUpdates() {
	for _, view := range ui.allWindows() {
		view.drawUpdateRow()
		if view.updatePage != nil {
			view.updatePage()
		}
	}
}

func (ui *desktopUI) drawUpdateRow() {
	if ui.updateRow == nil {
		return
	}
	if ui.updates.status.Available {
		ui.updateRow.SetText("Update available · " + ui.updates.status.Latest)
		ui.updateRow.Show()
	} else {
		ui.updateRow.Hide()
	}
	if side, ok := ui.sideApp.(*fyne.Container); ok {
		relayout(side) // Show alone leaves the row at its hidden, empty size
	}
}

// updateSettings is Settings → Updates.
func (ui *desktopUI) updateSettings() fyne.CanvasObject {
	status := container.New(layout.NewCustomPaddedVBoxLayout(3))
	notes := newMarkdownView("")
	box := container.NewVBox()
	var render func()
	check := newRow("Check now", nil, styleOutline, nil)
	install := newRow("Update and restart", nil, stylePrimary, nil)
	render = func() {
		state := ui.updates.status
		text := "This is 1loop " + update.Version + "."
		switch {
		case ui.updates.installer:
			text += " Downloading and checking " + state.Latest + "…"
		case ui.updates.checking:
			text += " Checking the release page…"
		case ui.updates.checked.IsZero() && state.Problem == "":
			text += " Not checked yet."
		case state.Available:
			text += fmt.Sprintf(" Version %s is available.", state.Latest)
		case state.Latest != "":
			text += " It is up to date."
		}
		if state.Problem != "" {
			text += "\n" + state.Problem
		}
		if !ui.updates.checked.IsZero() {
			text += "\nLast checked " + ui.updates.checked.Format("15:04") + "."
		}
		status.RemoveAll()
		for _, line := range strings.Split(text, "\n") {
			status.Add(plainFlow(line, 13, colText))
		}
		notes.ParseMarkdown(state.Notes)
		if state.CanUpdate && !ui.updates.installer {
			install.Show()
		} else {
			install.Hide()
		}
		for _, button := range []*tapRow{check, install} { // one at a time, whichever window asked
			if ui.updates.installer || ui.updates.checking {
				button.Disable()
			} else {
				button.Enable()
			}
		}
	}
	ui.windowOf().updatePage = render
	check.onTap = ui.checkUpdates
	install.onTap = func() {
		if ui.updates.installer || ui.updates.checking {
			return
		}
		ui.updates.installer, ui.updates.status.Problem = true, ""
		ui.showUpdates()
		manifest := ui.updates.manifest
		go func() {
			ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Minute)
			defer cancel()
			exe, err := update.Install(ctx, manifest, "desktop")
			fyne.Do(func() {
				if err != nil {
					ui.updates.installer = false
					ui.updates.status.Problem = err.Error()
					ui.showUpdates()
					return
				}
				ui.restartInto(exe) // the new version starts in place of this one
			})
		}()
	}
	box.Add(ui.prefs.pageTitle("Updates", "", nil))
	box.Add(ui.prefs.intro(registry.Updates))
	box.Add(card(ui.prefs.mark("updates.check", settingStack("1loop updates", "Checks the release page every six hours. Verified by signature.",
		container.NewVBox(status, padded(8, 0, 0, 0, container.NewHBox(check, install)))))))
	box.Add(notes.box)
	if ui.updates.checked.IsZero() {
		ui.checkUpdates()
	}
	render()
	return box
}
