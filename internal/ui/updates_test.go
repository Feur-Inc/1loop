// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/update"
)

// The Updates page follows the checks and the installation, whoever started
// them and even when it is opened meanwhile, in line with its title.
func TestUpdatesPage(t *testing.T) {
	test.NewTempApp(t)
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1200, 800))
	ui.updates.notified = "0.5.0" // no dialog here

	answers := make(chan update.Status)
	before := checkRelease
	defer func() { checkRelease = before }()
	checkRelease = func(context.Context, string) (update.Status, update.Manifest) {
		return <-answers, update.Manifest{}
	}
	shows := func(text string) *flowText {
		t.Helper()
		var all []string
		for _, object := range test.LaidOutObjects(ui.window.Content()) {
			if flow, ok := object.(*flowText); ok && len(flow.spans) > 0 && flow.Visible() {
				if strings.Contains(flow.spans[0].text, text) {
					return flow
				}
				all = append(all, flow.spans[0].text)
			}
		}
		t.Fatalf("the page does not show %q but %q", text, all)
		return nil
	}

	hidden := func(text string) {
		t.Helper()
		for _, object := range test.LaidOutObjects(ui.window.Content()) {
			if flow, ok := object.(*flowText); ok && len(flow.spans) > 0 && flow.Visible() && strings.Contains(flow.spans[0].text, text) {
				t.Errorf("the page shows %q", flow.spans[0].text)
			}
		}
	}

	ui.checkUpdates() // the automatic check
	ui.prefs.openOn("Updates")
	status := shows("Checking the release page")
	position := fyne.CurrentApp().Driver().AbsolutePositionForObject
	if title := shows("1loop updates"); position(status).X != position(title).X {
		t.Errorf("the status is at %v, its title at %v", position(status).X, position(title).X)
	}
	answer := func(status update.Status) {
		answers <- status
		waitFor(t, "the end of the check", func() bool { return !ui.updates.checking })
	}
	answer(update.Status{Problem: "This computer is offline"})
	shows("This computer is offline")
	hidden("Not checked yet")

	ui.checkUpdates()
	answer(update.Status{Latest: "0.5.0", Available: true, CanUpdate: true})
	shows("Version 0.5.0 is available")

	ui.checkUpdates()
	answer(update.Status{Problem: "The release page did not answer"})
	shows("The release page did not answer")
	shows("Version 0.5.0 is available")
	if !ui.updates.status.CanUpdate {
		t.Error("a failed check withdraws the update found before")
	}

	ui.updates.installer = true
	ui.prefs.show("Updates")
	shows("Downloading and checking 0.5.0")
	if ui.checkUpdates(); ui.updates.checking {
		t.Error("a check runs during the installation")
	}
}

// Two windows show the same update: it is installed once, and not while a
// check runs, whose end would replace what the page says.
func TestUpdateOnceInTwoWindows(t *testing.T) {
	test.NewTempApp(t)
	main, other := twoWindows(t)
	main.updates.status = update.Status{Latest: "0.5.0", Available: true, CanUpdate: true}
	main.updates.checked, main.updates.notified = time.Now(), "0.5.0"
	answers := make(chan update.Status)
	before := checkRelease
	defer func() { checkRelease = before }()
	checkRelease = func(context.Context, string) (update.Status, update.Manifest) {
		return <-answers, update.Manifest{}
	}
	button := func(ui *desktopUI) *tapRow {
		for _, object := range test.LaidOutObjects(ui.window.Content()) {
			if row, ok := object.(*tapRow); ok && row.text == "Update and restart" && row.Visible() {
				return row
			}
		}
		return nil
	}
	for _, ui := range []*desktopUI{main, other} {
		ui.window = test.NewWindow(nil)
		ui.window.SetContent(ui.build())
		ui.window.Resize(fyne.NewSize(1200, 800))
		ui.prefs.openOn("Updates")
		if row := button(ui); row == nil || row.disabled {
			t.Fatal("the update found is not offered")
		}
	}

	main.checkUpdates()
	for _, ui := range []*desktopUI{main, other} {
		row := button(ui)
		if !row.disabled {
			t.Error("the update can be installed during a check")
		}
		if row.onTap(); ui.updates.installer {
			t.Fatal("the update is installed during a check")
		}
	}
	answers <- update.Status{Problem: "The release page did not answer"}
	waitFor(t, "the end of the check", func() bool { return !main.updates.checking })

	second := button(other)
	if second == nil || second.disabled {
		t.Fatal("the update is no longer offered after the check")
	}
	main.updates.installer = true // as main's button does
	main.showUpdates()
	if button(other) != nil {
		t.Error("the other window still offers the update being installed")
	}
	if second.onTap(); !main.updates.installer || main.updates.status.Problem != "The release page did not answer" {
		t.Error("the other window's button starts a second installation")
	}
}
