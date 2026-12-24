// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"slices"
	"testing"

	"1loop/internal/agent"
)

// The worktrees deleting a chat offers to remove, by the rule the server
// has too (agent.SubchatTree, #522; TestServerTreeWorktrees there).
func TestDesktopTreeWorktrees(t *testing.T) {
	const given = "/src/app/.worktrees/a"
	for _, tc := range []struct {
		name   string
		change func(ui *desktopUI, sub, other *conversation)
		want   bool
	}{
		{"its own", func(*desktopUI, *conversation, *conversation) {}, true},
		{"no branch: a shared folder", func(_ *desktopUI, sub, _ *conversation) { sub.Subchat.Branch = "" }, false},
		{"another chat works there", func(_ *desktopUI, _, other *conversation) { other.Config.Workspace = given }, false},
		{"the same path on an SSH machine", func(_ *desktopUI, _, other *conversation) {
			other.Config.Workspace, other.Config.MachineID = given, "vm"
		}, true},
		{"a folder 1loop does not list as a worktree", func(ui *desktopUI, _, _ *conversation) { delete(ui.worktrees, given) }, false},
		{"a folder of an SSH machine", func(_ *desktopUI, sub, _ *conversation) { sub.Config.MachineID = "vm" }, false},
	} {
		window, _ := twoWindows(t)
		sub := &conversation{ID: "a", Config: agent.Config{Workspace: given}, Subchat: &agent.SubchatLink{Parent: "root", Branch: "subchat/a"}}
		root, other := &conversation{ID: "root", Config: agent.Config{Workspace: "/src/app"}}, &conversation{ID: "other", Config: agent.Config{Workspace: "/src/app"}}
		window.chats, window.worktrees = []*conversation{sub, root, other}, map[string]string{given: "/src/app"}
		tc.change(window, sub, other)
		var want []string
		if tc.want {
			want = []string{given}
		}
		if got := window.treeWorktrees(root); !slices.Equal(got, want) {
			t.Errorf("%s: removes %q, want %q", tc.name, got, want)
		}
	}
}
