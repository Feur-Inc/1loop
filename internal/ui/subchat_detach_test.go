// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// Converting a subchat at work on the desktop: its turn and what waits in it
// go on, its own subchats stay, its parent's agent is told and its parent's
// deletion no longer takes it. The button beside its title goes.
func TestDetachWorkingSubchat(t *testing.T) {
	window, stopped := deleteTreeWindow(t)
	window.modelsLoading = true // a woken chat keeps its message rather than run
	root, a, a1 := window.chatByID("root"), window.chatByID("a"), window.chatByID("a1")
	run := a1.run
	a1.ReportTo = []string{"a", "x"}
	a1.queue, a1.steer = []agent.Message{{Role: "user", Content: "next"}}, []agent.Message{{Role: "user", Content: "now"}}
	window.openLocalChat(a1)
	if !window.parentLink.Visible() || !window.detachButton.Visible() {
		t.Fatal("no button beside an open subchat's title")
	}

	window.detach(a1)
	if a1.Subchat != nil || a1.run != run || *stopped || len(a1.queue) != 1 || len(a1.steer) != 1 || !slices.Equal(a1.ReportTo, []string{"x"}) {
		t.Fatalf("link %+v, same turn %v, stopped %v, waiting %d and %d, reports to %v", a1.Subchat, a1.run == run, *stopped, len(a1.queue), len(a1.steer), a1.ReportTo)
	}
	if window.parentLink.Visible() || window.detachButton.Visible() || window.current != a1 {
		t.Fatal("it still shows as a subchat")
	}
	if len(a.queue) != 1 || !strings.Contains(a.queue[0].Content, "converted to a normal chat") {
		t.Fatalf("its parent was not told: %+v", a.queue)
	}
	if len(root.queue)+len(root.steer) != 0 {
		t.Fatal("another chat was told")
	}
	if last := a1.Items[len(a1.Items)-1]; last.Kind != "note" || last.Text != "Converted to a normal chat: “a” no longer manages it" {
		t.Fatalf("its note: %+v", last)
	}
	window.detach(a1) // twice: nothing more
	if len(a.queue) != 1 {
		t.Fatal("its parent was told twice")
	}
	if got := chatIDs(window.subtreeOf(a1)); !slices.Equal(got, []string{"a1x"}) {
		t.Fatalf("its own subchats: %v", got)
	}

	// It ends: nothing reports to the old parent.
	a1.run = nil
	window.turnEnded(a1, agent.SubchatDone)
	if len(a.queue) != 1 {
		t.Fatalf("its old parent got a report: %+v", a.queue)
	}
	window.removeTree(root)
	if left := chatIDs(window.chats); !slices.Equal(left, []string{"a1", "a1x", "other", "o1"}) {
		t.Fatalf("after deleting its old parent: %v", left)
	}
}

// A subchat that ended wakes no idle parent; a parent at work is told.
func TestDetachIdleSubchat(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	window.modelsLoading = true
	root, b, a := window.chatByID("root"), window.chatByID("b"), window.chatByID("a")
	a.Subchat.Reported, b.Subchat.Reported = agent.SubchatDone, agent.SubchatDone
	window.chatByID("a1").run = nil
	window.detach(b)
	if len(root.queue)+len(root.steer) != 0 {
		t.Fatal("an idle parent was woken for nothing")
	}
	root.run = &chatRun{cancel: func() {}}
	window.detach(a)
	if len(root.steer) != 1 {
		t.Fatal("a parent at work was not told")
	}
}

// The menu of a subchat offers it, on this computer and on a server; a
// normal chat's does not. The phone's request does the same.
func TestDetachIsOffered(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	offered := func(menu []menuAction) bool {
		return slices.ContainsFunc(menu, func(action menuAction) bool { return action.label == agent.DetachAction })
	}
	if !offered(window.sideChatOf(window.chatByID("a")).menu) || offered(window.sideChatOf(window.chatByID("root")).menu) {
		t.Fatal("offered to the wrong chats of this computer")
	}
	for _, chat := range window.serverSideChats(projectTarget{kind: targetServer, id: "https://x"}, []remoteapi.Chat{{ID: "root"}, {ID: "sub", Parent: "root"}}) {
		if offered(chat.menu) != (chat.parent != "") {
			t.Fatalf("offered to the wrong chats of a server: %s", chat.id)
		}
	}

	server := &remoteServer{ui: window, dirty: map[*conversation]map[int]bool{}, meta: map[*conversation]bool{}}
	for id, want := range map[string]int{"b": 200, "root": 200, "nope": 404} {
		request := httptest.NewRequest("POST", "/api/chats/"+id+"/detach", nil)
		request.SetPathValue("id", id)
		response := httptest.NewRecorder()
		server.detachChat(response, request)
		if response.Code != want {
			t.Fatalf("%s: %d %s", id, response.Code, response.Body)
		}
	}
	if window.chatByID("b").Subchat != nil {
		t.Fatal("the phone's request changed nothing")
	}
}

// A chat that is gone is not an old server.
func TestServerThatCannotDetach(t *testing.T) {
	for answer, want := range map[remoteError]bool{
		{404, "404 page not found"}:         true,
		{405, "Method Not Allowed"}:         true,
		{404, "Chat not found"}:             false,
		{404, "This chat no longer exists"}: false,
		{500, "404 lines"}:                  false,
	} {
		if cannotDetach(answer) != want {
			t.Errorf("%+v: %v", answer, !want)
		}
	}
}

// A subchat converted while the deletion of its parent is asked stays, and
// the folder it works in with it.
func TestDetachWhileDeletionIsAsked(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	window.modelsLoading = true
	project := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", project, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "start")
	window.worktrees = map[string]string{}
	folders := map[string]string{}
	for _, id := range []string{"a", "b"} {
		folder := filepath.Join(project, ".worktrees", id)
		git("worktree", "add", "-q", "-b", "subchat/"+id, folder)
		chat := window.chatByID(id)
		chat.Config.Workspace, chat.Subchat.Branch = folder, "subchat/"+id
		window.worktrees[folder], folders[id] = project, folder
	}
	root := window.chatByID("root")
	window.confirmDeleteSubchat(root, "Delete it?")
	window.detach(window.chatByID("a"))
	var press *tapRow
	walkObjects(window.window.Canvas().Overlays().Top(), func(object fyne.CanvasObject) {
		if row, ok := object.(*tapRow); ok && row.text == "Delete" {
			press = row
		}
	})
	if press == nil {
		t.Fatal("no Delete button")
	}
	press.onTap()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(folders["b"]); err != nil {
			break
		}
		if fyne.DoAndWait(func() {}); time.Now().After(end) {
			t.Fatal("the deleted subchat's folder is still there")
		}
	}
	fyne.DoAndWait(func() {})
	if _, err := os.Stat(folders["a"]); err != nil || window.chatByID("a") == nil || window.worktrees[folders["a"]] == "" {
		t.Fatalf("the converted chat lost its folder: %v", err)
	}
}
