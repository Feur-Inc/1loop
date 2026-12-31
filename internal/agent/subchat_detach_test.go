// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReportDue(t *testing.T) {
	link := func(reported string) *SubchatLink { return &SubchatLink{Parent: "p", Reported: reported} }
	for name, tc := range map[string]struct {
		link                *SubchatLink
		reportTo            []string
		running, background bool
		want                bool
	}{
		"a turn the parent caused":        {link(""), []string{"x", "p"}, true, false, true},
		"a turn the user drives":          {link(SubchatDone), []string{"x"}, true, false, false},
		"at work after a failure":         {link(SubchatFailed), nil, true, false, true},
		"idle after a failure it told":    {link(SubchatFailed), nil, false, false, false},
		"idle, a background task runs":    {link(SubchatDone), nil, false, true, true},
		"idle, its report given":          {link(SubchatDone), nil, false, false, false},
		"no subchat, whatever it reports": {nil, []string{"p"}, true, true, false},
	} {
		if got := tc.link.ReportDue(tc.reportTo, tc.running, tc.background); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	reportTo := []string{"p", "x"}
	if got := WithoutReportTo(reportTo, "p"); !slices.Equal(got, []string{"x"}) || !slices.Equal(reportTo, []string{"p", "x"}) {
		t.Errorf("without the parent: %v, from %v", got, reportTo)
	}
}

func TestDetachTexts(t *testing.T) {
	notice := DetachedNotice(ChatSender{ID: "s1", Title: "Fix parser"}, SubchatInfo{Branch: "subchat/fix", Folder: "/w"}, true)
	if !notice.Internal || notice.From == nil || !notice.From.Report || WakeSummary(notice) != "Subchat s1 “Fix parser” was converted to a normal chat by the user" ||
		!strings.Contains(notice.Content, "do not wait for one") || !strings.Contains(notice.Content, "Branch subchat/fix") {
		t.Errorf("notice %+v", notice)
	}
	if to := ReportTo(nil, notice, ""); len(to) != 0 { // the parent's turn answers nobody
		t.Errorf("reports to %v", to)
	}
	warning := DetachWarning("Fix parser", "Main", true, false, 1)
	for _, want := range []string{"“Main” can no longer follow it or stop it", "goes on without a break", "Its own subchat stays"} {
		if !strings.Contains(warning, want) {
			t.Errorf("%q is not in %q", want, warning)
		}
	}
	if warning := DetachWarning("Fix parser", "Main", false, true, 0); !strings.Contains(warning, "start right away") {
		t.Errorf("queued: %q", warning)
	}
	if warning := DetachWarning("Fix parser", "", true, false, 0); strings.Contains(warning, "agent") {
		t.Errorf("without a parent: %q", warning)
	}
	if !IsDetachedNote(DetachedNote("Main")) || !IsDetachedNote(DetachedNote("")) || IsDetachedNote("Forked from “Main”") {
		t.Error("the note is not recognized")
	}
}

// The parent's agent asking about a converted subchat learns why it is gone.
func TestSubchatToolAfterDetach(t *testing.T) {
	backend := &App{}
	ctx := context.WithValue(context.Background(), configContextKey{}, Config{Subchats: &SubchatAccess{
		List: func(context.Context) []SubchatInfo { return nil },
		Stop: func(context.Context, string) error { t.Error("stopped a chat that is not its subchat"); return nil },
	}})
	for _, action := range []string{"status", "stop"} {
		_, err := backend.subchatTool(ctx, `{"action":"`+action+`","id":"s1"}`, func() {}, nil)
		if err == nil || !strings.Contains(err.Error(), "converted it to a normal chat") {
			t.Errorf("%s: %v", action, err)
		}
	}
}

// A chat folder another chat works in stays when its chat moves away.
func TestSharedScratchStays(t *testing.T) {
	base, target := t.TempDir(), t.TempDir()
	folder, err := NewScratchWorkspace(base)
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(folder, ".worktrees", "fix")
	if ScratchOf(base, folder) != folder || ScratchOf(base, nested) != folder || ScratchOf(base, target) != "" || ScratchOf(base, "") != "" {
		t.Errorf("the folder of %s: %q", nested, ScratchOf(base, nested))
	}
	if !(Config{Workspace: nested}).UsesScratch(folder) || (Config{Workspace: folder + "2"}).UsesScratch(folder) || (Config{Workspace: folder, MachineID: "vm"}).UsesScratch(folder) {
		t.Error("who uses the folder")
	}
	cfg := Config{Workspace: folder, Scratch: folder}
	move := &WorkspaceMove{Shared: true}
	move.Set(target)
	if FinishMove(&cfg, move) == "" || cfg.Workspace != target || cfg.Scratch != folder {
		t.Fatalf("moved to %+v", cfg)
	}
	if _, err := os.Stat(folder); err != nil {
		t.Errorf("the other chat lost its folder: %v", err)
	}
}

// A converted subchat that worked in a worktree of the chat folder is a chat
// without a folder too: it can move, with its files, and the chat folder
// stays until it is deleted.
func TestScratchWorktreeChat(t *testing.T) {
	folder, err := NewScratchWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nested, target := filepath.Join(folder, ".worktrees", "fix"), t.TempDir()
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{".git": "gitdir: elsewhere", "a.txt": "a", "z.txt": "z"} {
		if err := os.WriteFile(filepath.Join(nested, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if (Config{Workspace: folder + "2", Scratch: folder}).InScratch() || (Config{Workspace: nested}).InScratch() {
		t.Error("a chat elsewhere is in a chat folder")
	}
	cfg := Config{Workspace: nested, Scratch: folder, Move: &WorkspaceMove{}}
	if !cfg.InScratch() {
		t.Fatal("a chat in a worktree of its chat folder is not in it")
	}
	if _, err := moveTarget(cfg, folder); err == nil {
		t.Error("it may move to the chat folder itself")
	}
	cfg.Move.Set(target)
	if note := FinishMove(&cfg, cfg.Move); !strings.Contains(note, "a.txt, z.txt") {
		t.Errorf("copied: %s", note)
	}
	if cfg.Workspace != target || cfg.Scratch != folder || !exists(filepath.Join(nested, "a.txt")) || exists(filepath.Join(target, ".git")) {
		t.Errorf("moved to %+v", cfg)
	}
}
