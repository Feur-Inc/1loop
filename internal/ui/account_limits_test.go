// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

// slowAgy puts an agy on PATH that takes a moment to give its limits, and
// notes each read.
func slowAgy(t *testing.T) (reads func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "reads")
	script := "#!/bin/sh\necho read >> " + log + "\nsleep 0.4\n" +
		`echo '{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.42,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	return func() int {
		data, _ := os.ReadFile(log)
		return strings.Count(string(data), "read")
	}
}

// Closing the model menu does not stop the read of an account's limits: its
// numbers are there the next time, and opening the menu again meanwhile
// waits for the same read.
func TestLimitsReadOutlivesTheMenu(t *testing.T) {
	reads := slowAgy(t)
	ui := sidebarUI(t)
	ui.backend = &agent.App{}
	ui.model = &picker{}
	conn := agent.Connection{ID: "g", Name: "Google", Provider: "antigravity", Enabled: true}
	old := time.Now().Add(-time.Hour)
	ui.accountLimits = map[string]agent.AccountLimits{"g": {Checked: old, Windows: []agent.AccountLimitWindow{agent.NewAccountLimitWindow("Gemini · 5h", 90, time.Time{})}}}

	first, second := &sheet{}, &sheet{}
	var firstShown, secondShown []bool
	fyne.DoAndWait(func() {
		ui.model.open = first
		ui.loadAccountLimits(first, conn, func(limits agent.AccountLimits, reading bool) {
			firstShown = append(firstShown, reading)
			if len(limits.Windows) != 1 || !limits.Checked.Equal(old) {
				t.Errorf("not the numbers known so far: %+v", limits)
			}
		})
		ui.model.open = nil // closed at once
		ui.model.open = second
		ui.loadAccountLimits(second, conn, func(limits agent.AccountLimits, reading bool) { secondShown = append(secondShown, reading) })
	})
	deadline := time.Now().Add(10 * time.Second)
	for fresh := false; !fresh; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the limits were never read")
		}
		fyne.DoAndWait(func() { fresh = ui.accountLimits["g"].Checked.After(old) })
	}
	fyne.DoAndWait(func() {
		if left := ui.accountLimits["g"].Windows[0].Remaining(); left < 41 || left > 43 {
			t.Errorf("%v %% left, want 42", left)
		}
		if len(firstShown) != 1 || !firstShown[0] || len(secondShown) != 2 || secondShown[1] {
			t.Errorf("shown in the closed menu %v, in the open one %v", firstShown, secondShown)
		}
	})
	if n := reads(); n != 1 {
		t.Errorf("%d reads, want 1", n)
	}
	// Fresh, it is not read again, until a turn uses the account; its time
	// stays on show.
	fyne.DoAndWait(func() {
		var underway []bool
		show := func(limits agent.AccountLimits, reading bool) {
			underway = append(underway, reading)
			if limits.Checked.IsZero() {
				t.Error("the time of the numbers is lost")
			}
		}
		ui.loadAccountLimits(second, conn, show)
		ui.staleAccountLimits("g")
		ui.limitsReads = map[string][]func(agent.AccountLimits){"g": nil} // one is under way: no other starts
		ui.loadAccountLimits(second, conn, show)
		if len(underway) != 2 || underway[0] || !underway[1] {
			t.Errorf("reads under way: %v", underway)
		}
	})
}
