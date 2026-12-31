// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/testenv"
)

func TestEnvironmentTexts(t *testing.T) {
	now := time.UnixMilli(1_000_000_000)
	in := func(left time.Duration) int64 { return now.Add(left).UnixMilli() }
	for _, one := range []struct {
		status        testenv.Status
		state, detail string
	}{
		{testenv.Status{State: testenv.Active, Until: in(12*time.Minute + 30*time.Second), Task: "check the build"}, "In use", "12 min left · check the build"},
		{testenv.Status{State: testenv.Active, Until: in(-time.Second)}, "In use", "0 s left"},
		{testenv.Status{State: testenv.Waiting, Position: 2, Ahead: "the chat “Fix login”", AheadUntil: in(65 * time.Minute)}, "Waiting · #2", "Used by the chat “Fix login”, 1 h 05 min left at most"},
		{testenv.Status{State: testenv.Waiting, Position: 1, Ahead: "1loop on server"}, "Waiting · #1", "Used by 1loop on server"},
		{testenv.Status{State: testenv.Preparing}, "Getting ready", ""},
		{testenv.Status{State: testenv.Cleaning}, "Cleaning up", ""},
	} {
		if state, detail := environmentState(one.status), environmentDetail(one.status, now); state != one.state || detail != one.detail {
			t.Errorf("%+v: %q %q", one.status, state, detail)
		}
	}
}

// environmentsUI is a window with one environment, “Box”.
func environmentsUI(t *testing.T) (*desktopUI, testenv.Environment) {
	t.Helper()
	ui := addProjectUI(t)
	ui.ctx = t.Context()
	ui.environments = testenv.Open("")
	t.Cleanup(ui.environments.Close)
	box, err := ui.environments.Save(testenv.Environment{Name: "Box", Kind: testenv.Android, Serial: "192.0.2.7:5555"}, testenv.Secrets{}, false)
	if err != nil {
		t.Fatal(err)
	}
	return ui, box
}

func TestEnvironmentStripFollowsTheChat(t *testing.T) {
	ui, box := environmentsUI(t)
	ui.server = nil
	object := ui.buildEnvironmentStrip()
	ui.current = &conversation{ID: "a", Title: "A"}
	ui.renderEnvironments()
	if object.Visible() {
		t.Fatal("a strip for a chat that uses nothing")
	}
	key := ui.environmentProject(agent.Config{Workspace: "/p"})
	if err := ui.environments.SetAccess(key, []string{box.ID}); err != nil {
		t.Fatal(err)
	}
	ui.environments.Start(testenv.Host{Chats: func([]string) map[string]testenv.ChatState { return nil }})
	if _, err := ui.environments.Request("a", key, "Box", "", 0); err != nil {
		t.Fatal(err)
	}
	ui.renderEnvironments()
	if texts := visibleTexts(object); !object.Visible() || !slices.Contains(texts, "Box") || !slices.Contains(texts, "Leave") {
		t.Fatalf("visible %v: %q", object.Visible(), texts)
	}
	// Another chat has nothing to show.
	ui.current = &conversation{ID: "b"}
	ui.renderEnvironments()
	if object.Visible() {
		t.Fatal("another chat shows it")
	}
}

func TestProjectEnvironmentsStartWithNone(t *testing.T) {
	ui, box := environmentsUI(t)
	var saved []string
	done := make(chan bool, 1)
	dialog := ui.projectEnvironmentsEditor("Test environments · p", ui.environments.Overview(), ui.environments.Access("local /p"), func() {}, func(ids []string) error {
		saved = ids
		done <- true
		return nil
	})
	var choice *toggle
	walkObjects(dialog.content, func(object fyne.CanvasObject) {
		if found, ok := object.(*toggle); ok {
			choice = found
		}
	})
	if choice == nil || choice.on {
		t.Fatal("an environment is on before the user chose it")
	}
	choice.Tapped(nil)
	for _, row := range tapRows(dialog.content) {
		if row.text == "Save" {
			row.onTap()
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("not saved")
	}
	if !slices.Equal(saved, []string{box.ID}) {
		t.Fatalf("saved %q", saved)
	}
}

func TestEnvironmentCardHidesNothingImportant(t *testing.T) {
	ui, _ := environmentsUI(t)
	view := &environmentsView{source: ui.localEnvironments()}
	overview := ui.environments.Overview()
	env := overview.Environments[0]
	env.Projects, env.Trouble = []string{"local /home/me/site"}, "a file is busy"
	env.Line = []testenv.Status{{Ticket: "1loop-x", State: testenv.Active, Title: "Fix login", Until: time.Now().Add(time.Hour).UnixMilli()}}
	card := ui.environmentCard(view, env)
	for _, tick := range view.times {
		tick(time.Now())
	}
	text := strings.Join(visibleTexts(card), "\n")
	for _, want := range []string{"Box", "192.0.2.7:5555", "a file is busy", "Take back", "Test", "Edit", "Remove"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

func TestEnvironmentAccessFollowsTheProject(t *testing.T) {
	ui, box := environmentsUI(t)
	ui.worktrees = map[string]string{"/p/site-wt": "/p/site"}
	key := ui.environmentProject(agent.Config{Workspace: "/p/site-wt"}) // a worktree is its project
	if err := ui.environments.SetAccess(key, []string{box.ID}); err != nil {
		t.Fatal(err)
	}
	if ui.environments.Offered(ui.environmentProject(agent.Config{Workspace: "/p/site", MachineID: "m1"})) {
		t.Fatal("the same folder on an SSH machine is another project")
	}
	ui.moveEnvironmentAccess("/p/site", "/p/blog")
	if !ui.environments.Offered(projectEnvKey(localTarget, "/p/blog")) || ui.environments.Offered(key) {
		t.Fatal("access did not follow the rename")
	}
	ui.moveEnvironmentAccess("/p/blog", "")
	if ui.environments.Offered(projectEnvKey(localTarget, "/p/blog")) {
		t.Fatal("a deleted project keeps its access")
	}
}

func TestServerStripComesFromItsMeta(t *testing.T) {
	ui, _ := environmentsUI(t)
	object := ui.buildEnvironmentStrip()
	ui.server = &remoteDesktop{parent: ui, meta: remoteapi.Meta{Environments: []testenv.Status{{Ticket: "1loop-x", Name: "Windows", State: testenv.Waiting, Position: 1}}}}
	ui.renderEnvironments()
	if texts := visibleTexts(object); !slices.Contains(texts, "Windows") || !slices.Contains(texts, "Leave") {
		t.Fatalf("%q", texts)
	}
}
