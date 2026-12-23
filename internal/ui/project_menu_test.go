// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"
	"time"

	"1loop/internal/gitrepo"
)

// A project's menu has the same entries whether the window works on its
// target or not; the target only takes away what it cannot do (#607).
func TestProjectMenuIsTheSameEverywhere(t *testing.T) {
	const project, server = "/src/app", "https://srv:47101"
	labels := func(actions []menuAction) string {
		var out []string
		for _, action := range actions {
			out = append(out, action.label)
		}
		return strings.Join(out, ", ")
	}
	const all = "Project memory…, Theme…, Environment variables…, Default model…"
	const here = "Open folder, "
	const git = "New worktree…, Repository…, "
	cases := []struct {
		name   string
		target projectTarget
		repo   bool
		want   string
	}{
		{"this computer", localTarget, false, here + all + ", Rename, Remove from 1loop"},
		{"this computer, Git", localTarget, true, git + here + all + ", Rename, Remove from 1loop"},
		{"SSH machine", sshTarget("box"), true, all + ", Remove from 1loop"},
		{"server", serverTarget(server), false, all},
		{"server, Git", serverTarget(server), true, git + all},
	}
	for _, c := range cases {
		for _, active := range []bool{false, true} {
			ui := &desktopUI{desktopApp: &desktopApp{}}
			ui.repos = map[string]*repoState{}
			if c.repo {
				key := "local"
				if c.target.kind == targetServer {
					key = server
				}
				ui.repos[key+"\x00"+project] = &repoState{repo: &gitrepo.Repository{}}
			}
			if active {
				switch c.target.kind {
				case targetServer:
					ui.server = &remoteDesktop{client: &remoteClient{address: serverAddress{URL: server}}}
				case targetSSH:
					ui.cfg.MachineID = c.target.id
				}
			}
			actions := ui.projectActionsOn(targetGroup{target: c.target, active: active}, project)
			got := labels(actions)
			if got != c.want {
				t.Errorf("%s, active %v:\n got %s\nwant %s", c.name, active, got, c.want)
			}
			for _, action := range actions {
				if action.icon == nil || action.icon == blankIcon {
					t.Errorf("%s, active %v: %q has no icon", c.name, active, action.label)
				}
			}
		}
	}
}

// Open folder shows the project's own folder.
func TestOpenProjectFolder(t *testing.T) {
	saved := revealPath
	t.Cleanup(func() { revealPath = saved })
	shown := make(chan string, 1)
	revealPath = func(path string) error { shown <- path; return nil }
	project := t.TempDir()
	ui := &desktopUI{desktopApp: &desktopApp{}}
	for _, action := range ui.projectActionsOn(targetGroup{target: localTarget}, project) {
		if action.label == "Open folder" {
			action.run()
		}
	}
	select {
	case path := <-shown:
		if path != project {
			t.Errorf("showed %s, want %s", path, project)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was shown")
	}
}
