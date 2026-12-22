// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"1loop/internal/agent"
)

// The worktrees deleting a chat removes, by the rule the desktop has too
// (agent.SubchatTree, #522): only one 1loop still lists, on this machine,
// that no other chat works in.
func TestServerTreeWorktrees(t *testing.T) {
	const given = "/src/app/.worktrees/a"
	for _, tc := range []struct {
		name   string
		change func(server *headlessServer, sub, other *serverChat)
		want   bool
	}{
		{"its own", func(*headlessServer, *serverChat, *serverChat) {}, true},
		{"no branch: a shared folder", func(_ *headlessServer, sub, _ *serverChat) { sub.Subchat.Branch = "" }, false},
		{"another chat works there", func(_ *headlessServer, _, other *serverChat) { other.Config.Workspace = given }, false},
		{"the same path on an SSH machine", func(_ *headlessServer, _, other *serverChat) {
			other.Config.Workspace, other.Config.MachineID = given, "vm"
		}, true},
		{"a folder 1loop does not list as a worktree", func(server *headlessServer, _, _ *serverChat) { delete(server.worktrees, given) }, false},
		{"a folder of an SSH machine", func(_ *headlessServer, sub, _ *serverChat) { sub.Config.MachineID = "vm" }, false},
	} {
		sub := &serverChat{ID: "a", Config: agent.Config{Workspace: given}, Subchat: &agent.SubchatLink{Parent: "root", Branch: "subchat/a"}}
		root, other := &serverChat{ID: "root", Config: agent.Config{Workspace: "/src/app"}}, &serverChat{ID: "other", Config: agent.Config{Workspace: "/src/app"}}
		server := &headlessServer{chats: []*serverChat{sub, root, other}, projects: []string{"/src/app"}, worktrees: map[string]string{given: "/src/app"}}
		tc.change(server, sub, other)
		var want []string
		if tc.want {
			want = []string{given}
		}
		if got := server.treeWorktreesLocked([]*serverChat{root, sub}); !slices.Equal(got, want) {
			t.Errorf("%s: removes %q, want %q", tc.name, got, want)
		}
	}
}

// A subchat of an SSH machine's project makes no worktree on this computer,
// even when it has a folder of the same path: it shares its parent's.
func TestSubchatOfMachineMakesNoWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, err := newHeadlessServer(ctx, t.TempDir(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer server.close()
	project := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "start"}} {
		if out, err := exec.Command("git", append([]string{"-C", project}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	parent := &serverChat{ID: "parent", Title: "Main", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Config: agent.Config{Provider: "compatible", BaseURL: subchatModel(t), Model: "mock", Workspace: project, MachineID: "vm"}}
	server.mu.Lock()
	server.chats = []*serverChat{parent}
	server.mu.Unlock()
	info, err := server.startSubchat(ctx, parent, agent.SubchatRequest{Title: "Fix", Brief: "Fix parse.go", Isolation: "worktree"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, ".worktrees")); info.Folder != project || info.Branch != "" || info.Note == "" || !os.IsNotExist(err) {
		t.Errorf("works in %q on branch %q, note %q, worktrees here: %v", info.Folder, info.Branch, info.Note, err)
	}
}
