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
	if chat.Away != nil || chat.Twin == nil || !a.awayBar.Visible() || !strings.Contains(a.awayText.spans[0].text, "also on B") || strings.Contains(a.notReady(), "on B") {
		t.Fatalf("the chat does not say where its copy is, or cannot be used: %+v, %+v, %q", chat.Away, chat.Twin, a.notReady())
	}
	if row := a.sideChatOf(chat); row.status != "" {
		t.Fatalf("the sidebar says %q under it", row.status)
	}
	if saved, _ := os.ReadFile(a.statePath); !strings.Contains(string(saved), chat.Twin.Transfer) {
		t.Fatal("where it is was not saved")
	}

	b.chats[0].History = append(b.chats[0].History, agent.Message{Role: "assistant", Content: "from B"})
	os.WriteFile(filepath.Join(there, "plan.md"), []byte("beds and paths"), 0644)
	transfer(false, true, chat.Twin.Folder, []string{"chat-1"})
	came := slices.ContainsFunc(chat.History, func(message agent.Message) bool { return message.Content == "from B" })
	if data, _ := os.ReadFile(filepath.Join(folder, "plan.md")); string(data) != "beds and paths" || chat.Away != nil || chat.Twin != nil || b.chats[0].Twin == nil || !came || a.awayBar.Visible() {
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
		{[]projectsync.Progress{{ID: "1", To: "debian", Here: true, Phase: projectsync.PhaseDone, Report: "Now on debian."}}, "Transferred to this computer"},
		{[]projectsync.Progress{{ID: "1", To: "studio", Phase: projectsync.PhaseSending, Again: true}}, "Synchronizing with studio"},
		{[]projectsync.Progress{{ID: "1", To: "studio", Phase: projectsync.PhaseDone, Again: true, Report: "Up to date on studio."}}, "Synchronized with studio"},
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
		tapText(t, offer.content, start.text)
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
	tapText(t, ask().content, "Transfer everything")
	wait("it does not end", over)
	if len(b.chats) != 1 || len(b.chats[0].Items) < len(chat.Items) { // the folder's note is added
		t.Fatalf("not all of it went: %+v", a.leader.Progress())
	}
	topSheet(t, a).dismiss()

	// Used there since: nothing is replaced before the user says so.
	a.leader.Dismiss()
	b.chats[0].Items = append(b.chats[0].Items, agent.ChatItem{Kind: "user", Text: "said there"})
	a.transferChat(chat)
	offer := topSheet(t, a)
	rows := tapRows(offer.content)
	start := rows[slices.IndexFunc(rows, func(row *tapRow) bool { return row.text == "Transfer" })]
	wait("both devices are not compared", func() bool { return !start.disabled })
	tapText(t, offer.content, "Synchronize")
	question := topSheet(t, a)
	if question == offer {
		t.Fatal("it does not ask before it overwrites")
	}
	tapText(t, question.content, "Cancel")
	if len(a.leader.Progress()) > 0 || b.chats[0].Items[len(b.chats[0].Items)-1].Text != "said there" {
		t.Fatal("it was overwritten anyway")
	}
	tapText(t, offer.content, "Synchronize")
	tapText(t, topSheet(t, a).content, "Overwrite everything")
	wait("it does not end", over)
	if items := b.chats[0].Items; items[len(items)-1].Text == "said there" {
		t.Fatal("it was not overwritten")
	}
	topSheet(t, a).dismiss()
}

// The open chat says that another device has its copy, and only says it: it
// is used as before, leads to the copy, and can be told to say no more.
func TestTheCopyOnAnotherDevice(t *testing.T) {
	ui, _, _ := serverWindow(t, nil)
	remote := ui.server
	address := remote.client.address
	address.Token, address.Fingerprint = "secret", strings.Repeat("AB:", 31)+"AB"
	if err := saveServerAddress(address); err != nil {
		t.Fatal(err)
	}
	peer := pairedPeer(address)
	there := &projectsync.Away{State: projectsync.Gone, Device: "its old name", Folder: "/srv/garden", Chat: "chat-1", Between: projectsync.Between(ui.syncEngine().ID(), peer.ID())}
	ui.server = nil
	ui.projects = []string{"/src/garden", "/src/other"}
	ui.worktrees = map[string]string{"/src/garden/.worktrees/x": "/src/garden"}
	first, second, other := ui.addTestChat("chat-1", "/src/garden"), ui.addTestChat("chat-2", "/src/garden/.worktrees/x"), ui.addTestChat("chat-3", "/src/other")
	for _, chat := range []*conversation{first, second, other} {
		chat.Twin = there.Copy()
	}
	said := func(chat *conversation) string {
		ui.openLocalChat(chat)
		if !ui.awayBar.Visible() {
			return ""
		}
		return ui.awayText.spans[0].text
	}
	want := "This project is also on " + serverName(address.URL) + ". You are in the copy of this computer."
	if text := said(first); text != want || strings.Contains(ui.notReady(), "its old name") {
		t.Fatalf("it says %q, and %q", text, ui.notReady())
	}
	labels := func(menu []menuAction) (list []string) {
		for _, action := range menu {
			list = append(list, action.label)
		}
		return list
	}
	both := []string{"Synchronize " + serverName(address.URL) + "…", "Copy back from " + serverName(address.URL) + "…"}
	if got := labels(ui.transferActions(first)); !slices.Equal(got, both) {
		t.Errorf("the chat offers %q", got)
	}
	if got := labels(ui.projectTransfers("/src/garden")); !slices.Equal(got, both) {
		t.Errorf("the project offers %q", got)
	}
	if got := labels(ui.projectTransfers("/src/empty")); !slices.Equal(got, []string{"Transfer to another device…"}) {
		t.Errorf("another project offers %q", got)
	}
	tapText(t, ui.awayActions, "Don't remind me for this project")
	if said(first) != "" || said(second) != "" || said(other) != want {
		t.Error("the whole project is not quiet, or another is")
	}

	// The same bar on the server's side, for a copy this computer has.
	ui.server = remote
	remote.meta.Twin = &remoteapi.Away{Device: "me", State: projectsync.Gone, Chat: "chat-3", Peer: first.Twin.Peer(&projectsync.Local{Identity: peer.ID()})}
	ui.current = &conversation{ID: "r", server: remote, serverID: "r"}
	ui.renderAway()
	if text := ui.awayText.spans[0].text; !ui.awayBar.Visible() || text != "This project is also on this computer. You are in the copy of "+serverName(address.URL)+"." {
		t.Errorf("on the server it says %q", text)
	}
}

// What a transfer brings is listed as it was; without a copy it also keeps
// its pins.
func TestTransferKeepsThePlaces(t *testing.T) {
	ui, _, _ := serverWindow(t, nil)
	server := serverAddress{URL: "https://studio:47100"}
	here, there := "/src/garden", "/srv/garden"
	ui.addTestChat("a", here)
	ui.addTestChat("b", here)
	ui.addTestChat("c", "/src/other")
	ui.sideRank = map[string]int64{projectKey(localTarget, here): -7, chatKey("", "a"): -5, chatKey("", "c"): -9}
	ui.pinned = []string{chatKey("", "b"), chatKey("", "c")}
	for _, keep := range []bool{true, false} {
		transfer := &projectsync.Transfer{Push: true, Project: here, Keep: keep}
		ui.keepPlaces([]*projectsync.Transfer{transfer}, server)
		ui.transferPlaces[transfer.ID()](there)
		if ui.sideRank[projectKey(serverTarget(server.URL), there)] != -7 || ui.sideRank[chatKey(server.URL, "a")] != -5 || ui.sideRank[chatKey(server.URL, "c")] != 0 {
			t.Errorf("places there: %v", ui.sideRank)
		}
		want := []string{chatKey("", "b"), chatKey("", "c")}
		if !keep {
			want[0] = chatKey(server.URL, "b")
		}
		if !slices.Equal(ui.pinned, want) {
			t.Errorf("pins, a copy stays %v: %v", keep, ui.pinned)
		}
	}
	ui.sideRank[chatKey(server.URL, "a")], ui.sideRank[chatKey(server.URL, "else")] = -11, -12
	back := &projectsync.Transfer{Project: there, Keep: true}
	ui.keepPlaces([]*projectsync.Transfer{back}, server)
	ui.transferPlaces[back.ID()](here)
	if _, known := ui.sideRank[chatKey("", "else")]; known || ui.sideRank[chatKey("", "a")] != -11 {
		t.Errorf("places here: %v", ui.sideRank)
	}
}
