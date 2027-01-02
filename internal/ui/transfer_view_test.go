// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"1loop/internal/agent"
	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
)

// desk is a desktop of its own, that other devices can reach.
func desk(t *testing.T, name string) (*desktopUI, projectsync.Peer) {
	t.Helper()
	app := &desktopApp{ctx: context.Background(), statePath: filepath.Join(t.TempDir(), "state.json"), foldedProjects: map[string]bool{}, shortcutKeys: map[string]string{}}
	ui := &desktopUI{desktopApp: app}
	app.windows = []*desktopUI{ui}
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1180, 760))
	ui.cfg = agent.Config{Provider: "compatible", Model: "m"}
	ui.setDevices([]remoteapi.PairedDevice{{Name: "the other", TokenHash: remoteapi.TokenHash("secret")}})
	web := httptest.NewTLSServer(remoteapi.NewMux(ui.ensureRemote(), true))
	t.Cleanup(web.Close)
	ui.syncEngine()
	ui.identity = name // both have this machine's certificate
	return ui, projectsync.Peer{URL: web.URL, Token: "secret", Fingerprint: remoteapi.Fingerprint(web.TLS.Certificates[0])}
}

func (ui *desktopUI) addTestChat(id, folder string) *conversation {
	chat := &conversation{ID: id, Title: "Chat " + id, Config: agent.Config{Provider: "compatible", Model: "m", Workspace: folder}, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Items: []agent.ChatItem{{Kind: "user", Text: "hello"}}, History: []agent.Message{{Role: "user", Content: "hello"}}}
	ui.chats = append(ui.chats, chat)
	return chat
}

// Between two desktops, over the network: a chat that goes and comes back,
// then its project for good.
func TestTransferBetweenDesktops(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	a, _ := desk(t, "a")
	b, peer := desk(t, "b")
	folder := filepath.Join(t.TempDir(), "garden")
	os.MkdirAll(folder, 0755)
	os.WriteFile(filepath.Join(folder, "plan.md"), []byte("beds"), 0644)
	a.projects = []string{folder}
	a.current = a.addTestChat("chat-1", folder)
	a.addTestChat("chat-2", folder)
	there := filepath.Join(home, "1loop-projects", "garden")
	transfer := func(push, keep bool, project string, chats []string) {
		t.Helper()
		going := &projectsync.Transfer{Local: a.syncEngine(), Peer: peer, Name: "A", PeerName: "B", Push: push, Keep: keep, Project: project, Chats: chats, Title: "garden"}
		if err := going.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	transfer(true, true, folder, []string{"chat-1"})
	if data, _ := os.ReadFile(filepath.Join(there, "plan.md")); string(data) != "beds" || len(b.chats) != 1 || !slices.Contains(b.projects, there) {
		t.Fatalf("there: %q, %d chats, %v", data, len(b.chats), b.projects)
	}
	chat := a.chatByID("chat-1")
	if chat.Away == nil || chat.Away.State != projectsync.Gone || !a.awayBar.Visible() || !strings.Contains(a.awayText.spans[0].text, "now on B") {
		t.Fatalf("the chat does not say where it is: %+v", chat.Away)
	}
	if saved, _ := os.ReadFile(a.statePath); !strings.Contains(string(saved), chat.Away.Transfer) {
		t.Fatal("where it is was not saved")
	}

	b.chats[0].History = append(b.chats[0].History, agent.Message{Role: "assistant", Content: "from B"})
	os.WriteFile(filepath.Join(there, "plan.md"), []byte("beds and paths"), 0644)
	transfer(false, true, chat.Away.Folder, []string{"chat-1"})
	came := slices.ContainsFunc(chat.History, func(message agent.Message) bool { return message.Content == "from B" })
	if data, _ := os.ReadFile(filepath.Join(folder, "plan.md")); string(data) != "beds and paths" || chat.Away != nil || !came || a.awayBar.Visible() {
		t.Fatalf("back: %q, away %+v, its message %v, bar %v", data, chat.Away, came, a.awayBar.Visible())
	}

	transfer(true, false, folder, nil)
	if _, err := os.Stat(folder); !os.IsNotExist(err) || len(a.chats) != 0 || slices.Contains(a.projects, folder) || len(b.chats) != 2 {
		t.Fatalf("not for good: %v, %d chats here, %v, %d there", err, len(a.chats), a.projects, len(b.chats))
	}
}

func TestTransferTexts(t *testing.T) {
	sending := projectsync.Progress{ID: "1", To: "studio", Phase: projectsync.PhaseSending, Bytes: 50, Total: 100}
	queued := projectsync.Progress{ID: "2", To: "studio", Phase: projectsync.PhaseQueued}
	done := projectsync.Progress{ID: "1", To: "studio", Phase: projectsync.PhaseDone, Report: "Now on studio."}
	failed := projectsync.Progress{ID: "2", To: "studio", Phase: projectsync.PhaseFailed, Error: "no room"}
	for _, c := range []struct {
		states []projectsync.Progress
		want   string
	}{
		{[]projectsync.Progress{sending, queued}, "Transferring to studio"},
		{[]projectsync.Progress{done, queued}, "Transferring to studio"},
		{[]projectsync.Progress{done}, "Transferred to studio"},
		{[]projectsync.Progress{done, failed}, "1 of 2 transferred to studio"},
		{[]projectsync.Progress{failed}, "Not transferred"},
	} {
		if title, text, _ := transferTexts(c.states); !strings.HasPrefix(title, c.want) || text == "" {
			t.Errorf("%q, %q instead of %q", title, text, c.want)
		}
	}
}

// Only the chats at work are offered, and those that cannot go are said.
func TestTransferRunningWork(t *testing.T) {
	ui, _, _ := serverWindow(t, nil)
	ui.server = nil
	ui.renderWork()
	if ui.workRow.Visible() {
		t.Fatal("offered while nothing works")
	}
	ui.addTestChat("idle", "/src/a")
	ui.addTestChat("busy", "/src/a").run = &chatRun{}
	machine := ui.addTestChat("ssh", "/srv/b")
	machine.run, machine.Config.MachineID = &chatRun{}, "box"
	ui.addTestChat("asks", "/src/a")
	below := ui.addTestChat("below", "/src/a")
	below.run, below.Subchat = &chatRun{}, &agent.SubchatLink{Parent: "asks"}
	ui.renderWork()
	working := ui.workingChats()
	work, stays := projectsync.Working(working), projectsync.Staying(working)
	if !ui.workRow.Visible() || len(work) != 1 || !slices.Equal(slices.Sorted(slices.Values(work[0].Chats)), []string{"asks", "busy"}) || len(stays) != 1 {
		t.Fatalf("offered: %+v, stays: %v", work, stays)
	}
}

// A large chat is asked about: nothing goes, its recent part, or all of it.
func TestTransferAsksAboutALargeChat(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	a, _ := desk(t, "a")
	b, peer := desk(t, "b")
	if err := saveServerAddress(serverAddress{URL: peer.URL, Token: peer.Token, Fingerprint: peer.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(t.TempDir(), "garden")
	os.MkdirAll(folder, 0755)
	a.projects = []string{folder}
	chat := a.addTestChat("chat-1", folder)
	for range 3 {
		chat.Items = append(chat.Items, agent.ChatItem{Kind: "user", Text: strings.Repeat("long ", int(projectsync.LargeChat/10))})
	}
	wait := func(what string, done func() bool) {
		t.Helper()
		ok := false
		for limit := time.Now().Add(30 * time.Second); !ok; time.Sleep(20 * time.Millisecond) {
			fyne.DoAndWait(func() { ok = done() }) // what waits for the interface is done first
			if !ok && time.Now().After(limit) {
				t.Fatal(what)
			}
		}
	}
	ask := func() *sheet {
		t.Helper()
		a.transferChat(chat)
		offer := topSheet(t, a)
		rows := tapRows(offer.content)
		start := rows[slices.IndexFunc(rows, func(row *tapRow) bool { return row.text == "Transfer" })]
		wait("both devices are not compared", func() bool { return !start.disabled })
		tapText(t, offer.content, "Transfer")
		large := topSheet(t, a)
		if large == offer {
			t.Fatal("it does not ask")
		}
		return large
	}
	over := func() bool { return len(a.leader.Progress()) > 0 && !a.leader.Busy() }

	tapText(t, ask().content, "Cancel")
	if len(a.leader.Progress()) > 0 {
		t.Fatal("it went anyway")
	}
	topSheet(t, a).dismiss()

	tapText(t, ask().content, "Recent part only")
	wait("it does not end", over)
	if len(b.chats) != 1 || len(b.chats[0].Items) >= len(chat.Items) {
		t.Fatalf("more than the recent part went: %+v", a.leader.Progress())
	}
	topSheet(t, a).dismiss()

	a.leader.Dismiss()
	a.continueHere(chat)
	tapText(t, ask().content, "Transfer everything")
	wait("it does not end", over)
	if len(b.chats) != 1 || len(b.chats[0].Items) < len(chat.Items) { // the folder's note is added
		t.Fatalf("not all of it went: %+v", a.leader.Progress())
	}
	topSheet(t, a).dismiss()
}
