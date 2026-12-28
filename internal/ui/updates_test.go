// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"strings"
	"testing"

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
	asked := make(chan bool, 1)
	before := checkRelease
	defer func() { checkRelease = before }()
	checkRelease = func(context.Context, string) (update.Status, update.Manifest) {
		asked <- true
		return <-answers, update.Manifest{}
	}
	lines := func() (out []*flowText) {
		for _, object := range test.LaidOutObjects(ui.window.Content()) {
			if flow, ok := object.(*flowText); ok && len(flow.spans) > 0 && flow.Visible() {
				out = append(out, flow)
			}
		}
		return out
	}
	shows := func(text string) *flowText {
		t.Helper()
		var all []string
		for _, line := range lines() {
			if strings.Contains(line.spans[0].text, text) {
				return line
			}
			all = append(all, line.spans[0].text)
		}
		t.Fatalf("the page does not show %q but %q", text, all)
		return nil
	}

	ui.checkUpdates() // the automatic check
	<-asked
	ui.settings()
	ui.prefs.show("Updates")
	status := shows("Checking the release page")
	position := fyne.CurrentApp().Driver().AbsolutePositionForObject
	if title := shows("1loop updates"); position(status).X != position(title).X {
		t.Errorf("the status is at %v, its title at %v", position(status).X, position(title).X)
	}
	answer := func(status update.Status) {
		answers <- status
		waitFor(t, "the end of the check", func() bool { return !ui.updates.checking })
	}
	answer(update.Status{Latest: "0.5.0", Available: true, CanUpdate: true})
	shows("Version 0.5.0 is available")

	ui.checkUpdates()
	<-asked
	answer(update.Status{Problem: "The release page did not answer"})
	shows("The release page did not answer")
	shows("Version 0.5.0 is available")
	if !ui.updates.status.CanUpdate {
		t.Error("a failed check withdraws the update found before")
	}

	ui.updates.installer = true
	ui.prefs.show("Updates")
	shows("Downloading and checking 0.5.0")
}
