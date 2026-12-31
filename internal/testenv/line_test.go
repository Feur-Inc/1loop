// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMachine is a machine several links reach, as two 1loops do.
type fakeMachine struct {
	mu       sync.Mutex
	down     error // what connect answers
	dirty    error // what clean answers
	connects int
	owner    string
	beats    string
	folders  map[string]bool
	cleaned  []string
	known    []string // what the last clean was told was there before
	put      []string
	running  int
}

func (machine *fakeMachine) set(change func()) {
	machine.mu.Lock()
	defer machine.mu.Unlock()
	change()
}

type fakeLink struct{ *fakeMachine }

func (link fakeLink) connect(ctx context.Context) (string, error) {
	link.mu.Lock()
	defer link.mu.Unlock()
	link.connects++
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "Linux", link.down
}

func (link fakeLink) lock(ctx context.Context, me, stale string) (string, error) {
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.owner != "" && stale == link.owner+"|"+link.beats {
		link.owner = ""
	}
	if link.owner != "" && link.owner != me {
		return link.owner + "|" + link.beats, nil
	}
	link.owner, link.beats = me, "0"
	return "", nil
}

func (link fakeLink) beat(ctx context.Context, me string, count int) (bool, error) {
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.down != nil {
		return false, link.down
	}
	if link.owner != me {
		return false, nil
	}
	link.beats = fmt.Sprint(count)
	return true, nil
}

func (link fakeLink) unlock(ctx context.Context, me string) error {
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.owner == me {
		link.owner = ""
	}
	return link.down
}

func (link fakeLink) prepare(ctx context.Context, turn string) ([]string, error) {
	link.mu.Lock()
	defer link.mu.Unlock()
	link.folders[turn] = true
	return []string{"app.before"}, link.down
}

func (link fakeLink) folder(turn string) string { return "/home/box/.1loop-tests/" + turn }

func (link fakeLink) start(ctx context.Context, turn, command string, stdout, stderr io.Writer) (func() (int, error), error) {
	link.set(func() { link.running++ })
	fmt.Fprint(stdout, command)
	return func() (int, error) {
		defer link.set(func() { link.running-- })
		if command == "forever" {
			<-ctx.Done()
			return -1, ctx.Err()
		}
		return 0, nil
	}, nil
}

func (link fakeLink) put(ctx context.Context, local, remote string) error {
	link.set(func() { link.fakeMachine.put = append(link.fakeMachine.put, remote) })
	return nil
}
func (link fakeLink) get(ctx context.Context, remote, local string) error { return nil }

func (link fakeLink) clean(ctx context.Context, turn string, before []string) error {
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.dirty != nil {
		return link.dirty
	}
	delete(link.folders, turn)
	link.cleaned, link.known = append(link.cleaned, turn), before
	return nil
}
func (link fakeLink) close() {}

// fakeHost is a 1loop with chats.
type fakeHost struct {
	mu    sync.Mutex
	chats map[string]ChatState
	told  map[string][]Message
}

func (host *fakeHost) host() Host {
	return Host{Chats: func(ids []string) map[string]ChatState {
		host.mu.Lock()
		defer host.mu.Unlock()
		out := map[string]ChatState{}
		for _, id := range ids {
			if state, ok := host.chats[id]; ok {
				out[id] = state
			}
		}
		return out
	}, Tell: func(chat string, message Message) {
		host.mu.Lock()
		defer host.mu.Unlock()
		host.told[chat] = append(host.told[chat], message)
	}, Changed: func([]string) {}}
}

func (host *fakeHost) set(chat string, change func(*ChatState)) {
	host.mu.Lock()
	defer host.mu.Unlock()
	state := host.chats[chat]
	change(&state)
	host.chats[chat] = state
}

func (host *fakeHost) heard(chat, text string) bool {
	host.mu.Lock()
	defer host.mu.Unlock()
	return slices.ContainsFunc(host.told[chat], func(message Message) bool { return strings.Contains(message.Text, text) })
}

func quick() timing {
	const ms = time.Millisecond
	return timing{poll: 5 * ms, idle: time.Hour, unused: time.Hour, warn: time.Millisecond, beat: 10 * ms, stale: 150 * ms, busyRetry: 10 * ms, connect: time.Second, connectWait: 5 * ms, boot: 300 * ms, prepare: time.Second, clean: time.Second, cleanWait: 5 * ms, hook: 5 * time.Second}
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("not in time: %s", what)
}

// bench is a manager on a fake machine, with the chats a, b and c of a
// project that may use the environment “Box”.
type bench struct {
	*Manager
	t       *testing.T
	machine *fakeMachine
	chats   *fakeHost
	env     Environment
}

func newMachine() *fakeMachine { return &fakeMachine{folders: map[string]bool{}} }

func newBench(t *testing.T, dir string, machine *fakeMachine, pace func(*timing)) *bench {
	t.Helper()
	manager := Open(dir)
	manager.time = quick()
	if pace != nil {
		pace(&manager.time)
	}
	manager.open = func(Environment, Secrets) (link, error) { return fakeLink{machine}, nil }
	host := &fakeHost{chats: map[string]ChatState{}, told: map[string][]Message{}}
	for _, chat := range []string{"a", "b", "c"} {
		host.chats[chat] = ChatState{Title: "Chat " + chat, Project: "project", Busy: true}
	}
	b := &bench{Manager: manager, t: t, machine: machine, chats: host}
	if overview := manager.Overview(); len(overview.Environments) > 0 {
		b.env = overview.Environments[0].Environment
	} else {
		var err error
		if b.env, err = manager.Save(Environment{Name: "Box", Kind: SSH, Host: "10.1.2.3", User: "root", Auth: "password"}, Secrets{Password: "hunter22"}, false); err != nil {
			t.Fatal(err)
		}
		if err := manager.SetAccess("project", []string{b.env.ID}); err != nil {
			t.Fatal(err)
		}
	}
	manager.Start(host.host())
	t.Cleanup(manager.Close)
	return b
}

func (b *bench) request(chat string) string {
	b.t.Helper()
	text, err := b.Request(chat, "project", "box", "try it", 0)
	if err != nil {
		b.t.Fatal(err)
	}
	return text
}

func (b *bench) state(chat string) string {
	if all := b.Chat(chat); len(all) > 0 {
		return all[0].State
	}
	return ""
}

func (b *bench) until(chat, state string) {
	b.t.Helper()
	eventually(b.t, chat+" is "+state, func() bool { return b.state(chat) == state })
}

func TestLineGivesTurnsInOrder(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.request("a")
	b.until("a", Active)
	eventually(t, "a is told", func() bool { return b.chats.heard("a", "it is yours for 30 minutes") })
	if text := b.request("b"); !strings.Contains(text, "number 1 in line") || !strings.Contains(text, "Chat a") {
		t.Fatalf("b: %s", text)
	}
	if text := b.request("c"); !strings.Contains(text, "number 2 in line") {
		t.Fatalf("c: %s", text)
	}
	b.request("b") // asked again, it keeps its place
	if got := b.Chat("b"); len(got) != 1 || got[0].Position != 1 || got[0].AheadUntil == 0 {
		t.Fatalf("b: %+v", got)
	}
	if _, _, err := b.Run(t.Context(), "b", "project", "Box", "x", io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "Not yet") {
		t.Fatalf("b ran before its turn: %v", err)
	}
	text, err := b.Release(t.Context(), "a", "project", "Box")
	if err != nil || !strings.Contains(text, "returned and clean") {
		t.Fatalf("release: %q %v", text, err)
	}
	b.until("b", Active)
	if b.state("c") != Waiting || b.Chat("c")[0].Position != 1 {
		t.Fatalf("c: %+v", b.Chat("c"))
	}
	if _, err := b.Release(t.Context(), "b", "project", "Box"); err != nil {
		t.Fatal(err)
	}
	b.until("c", Active)
	b.machine.set(func() {
		if len(b.machine.cleaned) != 2 || len(b.machine.folders) != 1 {
			t.Errorf("cleaned %v, left %v", b.machine.cleaned, b.machine.folders)
		}
	})
}

func TestProjectWithoutAccessSeesNothing(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	if b.Offered("other") || !b.Offered("project") {
		t.Fatal("offered to the wrong project")
	}
	_, err := b.Request("a", "other", "Box", "", 0)
	if err == nil || strings.Contains(err.Error(), "“Box”") {
		t.Fatalf("a project without access: %v", err)
	}
	if text := b.Describe("a", "other"); strings.Contains(text, "Box") {
		t.Fatal(text)
	}
	b.request("a")
	b.until("a", Active)
	_ = b.SetAccess("project", nil)
	eventually(t, "a loses it", func() bool { return b.state("a") == "" })
	eventually(t, "a is told", func() bool { return b.chats.heard("a", "no longer lets this project") })
}

func TestTurnEndsAtItsTimeAndStopsItsCommands(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.request("a")
	b.until("a", Active)
	wait, folder, err := b.Run(t.Context(), "a", "project", "Box", "forever", io.Discard, io.Discard)
	if err != nil || !strings.Contains(folder, turnPrefix) {
		t.Fatalf("%q %v", folder, err)
	}
	b.Manager.mu.Lock()
	b.tickets[0].Until = time.Now()
	b.Manager.mu.Unlock()
	if _, err := wait(); err == nil || !strings.Contains(err.Error(), "its time was up") {
		t.Fatalf("the command: %v", err)
	}
	eventually(t, "cleaned", func() bool { return b.state("a") == "" })
	if _, _, err := b.Run(t.Context(), "a", "project", "Box", "x", io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "its time was up") {
		t.Fatalf("after the end: %v", err)
	}
	b.machine.set(func() {
		if b.machine.running != 0 || len(b.machine.folders) != 0 || b.machine.owner != "" {
			t.Errorf("left behind: %+v", b.machine)
		}
	})
}

func TestTurnOfAnAgentAtRestIsReturned(t *testing.T) {
	b := newBench(t, "", newMachine(), func(pace *timing) { pace.idle = 60 * time.Millisecond })
	b.request("a")
	b.until("a", Active)
	b.chats.set("a", func(state *ChatState) { state.Busy = false })
	wait, _, err := b.Run(t.Context(), "a", "project", "Box", "forever", io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if b.state("a") != Active { // a command still runs
		t.Fatal("ended during a command")
	}
	go wait()
	b.request("b")
	b.Manager.mu.Lock()
	b.tickets[0].running = 0 // it ended
	b.Manager.mu.Unlock()
	b.until("b", Active)
	if b.chats.heard("a", "had stopped working") == false {
		t.Fatal("a's chat does not say why")
	}
}

func TestUnusedTurnPassesOnlyWhenOthersWait(t *testing.T) {
	b := newBench(t, "", newMachine(), func(pace *timing) { pace.unused = 40 * time.Millisecond })
	b.request("a")
	b.request("b")
	b.until("a", Active)
	if _, err := b.Send(t.Context(), "a", "project", "Box", "x", "y"); err != nil {
		t.Fatal(err)
	}
	_, _ = b.Release(t.Context(), "a", "project", "Box")
	b.until("b", Active) // it waited, and does nothing
	time.Sleep(100 * time.Millisecond)
	if b.state("b") != Active {
		t.Fatal("b lost it although nobody waits")
	}
	b.request("c")
	b.until("c", Active)
	eventually(t, "b is told", func() bool { return b.chats.heard("b", "it was not used and others wait") })
}

func TestRenew(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.request("a")
	b.until("a", Active)
	if _, err := b.Renew("a", "project", "Box", 500); err == nil {
		t.Fatal("renewed past the limit")
	}
	if _, err := b.Renew("a", "project", "Box", 100); err != nil {
		t.Fatal(err)
	}
	if left := time.Until(time.UnixMilli(b.Chat("a")[0].Until)); left < 99*time.Minute {
		t.Fatalf("%v left", left)
	}
	b.Manager.mu.Lock()
	b.tickets[0].Since = time.Now().Add(-119 * time.Minute)
	b.tickets[0].Until = time.Now().Add(20 * time.Second)
	b.Manager.mu.Unlock()
	b.request("b")
	text, err := b.Renew("a", "project", "Box", 100)
	if err != nil || !strings.Contains(text, "Others wait") {
		t.Fatalf("%q %v", text, err)
	}
	if left := time.Until(time.UnixMilli(b.Chat("a")[0].Until)); left > 2*time.Minute {
		t.Fatalf("%v left while b waits", left)
	}
}

func TestUnreachableMachine(t *testing.T) {
	machine := newMachine()
	machine.down = errors.New("dial tcp 10.1.2.3:22: no route to host, password hunter22")
	b := newBench(t, "", machine, nil)
	b.request("a")
	eventually(t, "a is told", func() bool { return b.chats.heard("a", "could not be prepared") })
	b.chats.mu.Lock()
	message := b.chats.told["a"][0]
	b.chats.mu.Unlock()
	if !message.Wake || strings.Contains(message.Text, "10.1.2.3") || strings.Contains(message.Text, "hunter22") {
		t.Fatalf("%+v", message)
	}
	if b.state("a") != "" || machine.connects != 3 {
		t.Fatalf("state %q after %d tries", b.state("a"), machine.connects)
	}
	machine.set(func() { machine.down = nil })
	b.request("a")
	b.until("a", Active)
	// It goes away during the turn, then comes back.
	machine.set(func() { machine.down = errors.New("gone") })
	time.Sleep(50 * time.Millisecond)
	machine.set(func() { machine.down = nil })
	if b.state("a") != Active {
		t.Fatal("a restart of the machine ended the turn")
	}
}

func TestFailedCleaningIsDoneBeforeTheNextTurn(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.request("a")
	b.until("a", Active)
	first := b.Chat("a")[0].Ticket
	b.machine.set(func() { b.machine.dirty = errors.New("busy file") })
	text, err := b.Release(t.Context(), "a", "project", "Box")
	if err != nil || !strings.Contains(text, "busy file") {
		t.Fatalf("%q %v", text, err)
	}
	if view := b.Overview().Environments[0]; view.Trouble != "busy file" {
		t.Fatalf("%+v", view)
	}
	b.machine.set(func() { b.machine.dirty = nil })
	b.request("b")
	b.until("b", Active)
	b.machine.set(func() {
		if !slices.Contains(b.machine.cleaned, first) {
			t.Errorf("cleaned: %v", b.machine.cleaned)
		}
	})
	if view := b.Overview().Environments[0]; view.Trouble != "" {
		t.Fatalf("still in trouble: %q", view.Trouble)
	}
}

func TestStopDeleteAndUserReturn(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.request("a")
	b.until("a", Active)
	b.request("b")
	b.request("c")
	b.Stopped("b")
	if b.state("b") != "" || b.state("c") != Waiting || b.state("a") != Active {
		t.Fatal("Stop: only b leaves the line")
	}
	b.Stopped("a")
	if b.state("a") != Active {
		t.Fatal("Stop took a's turn away at once")
	}
	b.chats.mu.Lock()
	delete(b.chats.chats, "a")
	b.chats.mu.Unlock()
	b.until("c", Active)
	if err := b.End(b.Chat("c")[0].Ticket); err != nil {
		t.Fatal(err)
	}
	eventually(t, "c returned", func() bool { return b.state("c") == "" })
	eventually(t, "c is told", func() bool { return b.chats.heard("c", "the user took it back") })
	b.request("c")
	b.until("c", Active)
	b.request("b")
	if err := b.End(b.Chat("b")[0].Ticket); err != nil || b.state("b") != "" {
		t.Fatalf("b is still in line: %v", err)
	}
	eventually(t, "b is told", func() bool { return b.chats.heard("b", "You are no longer in line: the user left it for this chat") })
	if _, err := b.Release(t.Context(), "c", "project", "Box"); err != nil {
		t.Fatal(err)
	}
	if b.End("1loop-gone") == nil {
		t.Fatal("ended twice")
	}
	b.request("b")
	b.until("b", Active)
	if err := b.Delete(b.env.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "b ended", func() bool { return b.state("b") == "" })
	b.machine.set(func() {
		if len(b.machine.folders) != 0 || b.machine.owner != "" {
			t.Errorf("left behind: %+v", b.machine)
		}
	})
	if len(b.Overview().Environments) != 0 || len(b.secrets) != 0 || b.Offered("project") {
		t.Fatal("the environment is not gone")
	}
}

func TestLineSurvivesARestart(t *testing.T) {
	dir, machine := t.TempDir(), newMachine()
	first := newBench(t, dir, machine, nil)
	first.request("a")
	first.until("a", Active)
	first.request("b")
	first.request("c")
	before := first.Chat("a")[0]
	first.Close()
	if machine.folders[before.Ticket] == false {
		t.Fatal("closing cleaned the turn")
	}
	second := newBench(t, dir, machine, nil)
	second.until("a", Active)
	if after := second.Chat("a")[0]; after.Ticket != before.Ticket || after.Until != before.Until {
		t.Fatalf("%+v became %+v", before, after)
	}
	if got := second.Chat("c")[0]; got.Position != 2 {
		t.Fatalf("c: %+v", got)
	}
	second.Close()
	// Its time ends while 1loop is closed.
	time.Sleep(10 * time.Millisecond)
	third := Open(dir)
	third.mu.Lock()
	third.tickets[0].Until = time.Now().Add(-time.Minute)
	third.saveLineLocked()
	third.mu.Unlock()
	last := newBench(t, dir, machine, nil)
	last.until("b", Active)
	if last.state("a") != "" || !slices.Contains(machine.cleaned, before.Ticket) {
		t.Fatalf("a's turn was not cleaned: %v", machine.cleaned)
	}
}

// The chats are there before the line moves: 1loop first loads its models.
func TestLineBeforeTheStart(t *testing.T) {
	dir, machine := t.TempDir(), newMachine()
	first := newBench(t, dir, machine, nil)
	first.request("a")
	first.until("a", Active)
	first.request("b")
	held := first.Chat("a")[0].Ticket
	first.Close()
	early := Open(dir)
	early.time, early.open = quick(), func(Environment, Secrets) (link, error) { return fakeLink{machine}, nil }
	t.Cleanup(early.Close)
	if _, err := early.Request("c", "project", "Box", "", 0); err != nil {
		t.Fatal(err)
	}
	if err := early.Holds("a", "project", "Box"); err == nil {
		t.Fatal("a turn was used before it was taken up")
	}
	if got := early.Chat("c")[0]; got.State != Waiting || got.Position != 2 {
		t.Fatalf("%+v", got)
	}
	if err := early.End(held); err != nil { // the user takes it back meanwhile
		t.Fatal(err)
	}
	early.Stopped("b")
	early.Start(first.chats.host())
	eventually(t, "c has its turn", func() bool { all := early.Chat("c"); return len(all) == 1 && all[0].State == Active })
	if !slices.Contains(machine.cleaned, held) || len(early.Chat("a"))+len(early.Chat("b")) != 0 {
		t.Fatalf("cleaned %v, a %v, b %v", machine.cleaned, early.Chat("a"), early.Chat("b"))
	}
}

func TestTwo1loopsShareAMachine(t *testing.T) {
	machine := newMachine()
	desktop, server := newBench(t, "", machine, nil), newBench(t, "", machine, nil)
	desktop.request("a")
	desktop.until("a", Active)
	server.request("b")
	eventually(t, "b waits for the other 1loop", func() bool {
		all := server.Chat("b")
		return len(all) == 1 && all[0].State == Waiting && strings.HasPrefix(all[0].Ahead, "1loop on ")
	})
	time.Sleep(200 * time.Millisecond) // longer than a lock without life lasts
	if server.state("b") == Active {
		t.Fatal("two turns at once")
	}
	if _, err := desktop.Release(t.Context(), "a", "project", "Box"); err != nil {
		t.Fatal(err)
	}
	server.until("b", Active)
	left := server.Chat("b")[0].Ticket
	server.Close() // as if it crashed: its lock stays, without life
	desktop.request("a")
	desktop.until("a", Active)
	machine.set(func() {
		if !slices.Contains(machine.cleaned, left) {
			t.Errorf("the lost turn was not cleaned: %v", machine.cleaned)
		}
	})
}

// This computer slept, and another 1loop took the machine meanwhile: the end
// of the turn must not disturb it, whatever ends it.
func TestTakenMachineIsLeftAlone(t *testing.T) {
	for name, end := range map[string]func(*bench){
		"the lock is lost": func(*bench) {},
		"its time is up": func(b *bench) {
			b.Manager.mu.Lock()
			defer b.Manager.mu.Unlock()
			b.tickets[0].Until = time.Now().Add(-time.Minute)
		},
	} {
		t.Run(name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "log")
			b := newBench(t, "", newMachine(), func(pace *timing) {
				if name != "the lock is lost" {
					pace.beat = time.Hour
				}
			})
			b.env.After = "echo after >> " + log
			if _, err := b.Save(b.env, Secrets{}, true); err != nil {
				t.Fatal(err)
			}
			b.request("a")
			b.until("a", Active)
			b.machine.set(func() { b.machine.owner = "other 1loop-other 1loop on server" })
			end(b)
			eventually(t, "a's turn is over", func() bool { return b.state("a") == "" && len(b.Chat("a")) == 0 })
			eventually(t, "a is told", func() bool { return b.chats.heard("a", "Your turn ended") })
			b.machine.set(func() {
				if len(b.machine.cleaned) != 0 || !strings.HasPrefix(b.machine.owner, "other ") {
					t.Errorf("the other 1loop's machine was touched: cleaned %v, owner %q", b.machine.cleaned, b.machine.owner)
				}
			})
			if data, _ := os.ReadFile(log); len(data) != 0 {
				t.Error("the after command ran under the other 1loop")
			}
		})
	}
}

// A lock that is only gone (a snapshot, an emptied folder) is nobody's: the
// turn is cleaned as usual.
func TestVanishedLockIsCleaned(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.request("a")
	b.until("a", Active)
	held := b.Chat("a")[0].Ticket
	b.machine.set(func() { b.machine.owner = "" })
	eventually(t, "a's turn is over", func() bool { return len(b.Chat("a")) == 0 })
	b.machine.set(func() {
		if !slices.Contains(b.machine.cleaned, held) || b.machine.owner != "" {
			t.Errorf("cleaned %v, owner %q", b.machine.cleaned, b.machine.owner)
		}
	})
}

// A turn taken up at the start and ended before the machine answers still
// knows what was there before it.
func TestResumedTurnEndedEarlyKeepsWhatWasThere(t *testing.T) {
	dir, machine := t.TempDir(), newMachine()
	first := newBench(t, dir, machine, nil)
	first.request("a")
	first.until("a", Active)
	held := first.Chat("a")[0].Ticket
	first.Close()
	machine.set(func() { machine.down = errors.New("starting") })
	second := newBench(t, dir, machine, func(pace *timing) { pace.connectWait = time.Second })
	eventually(t, "it is tried", func() bool { machine.mu.Lock(); defer machine.mu.Unlock(); return machine.connects > 1 })
	machine.set(func() { machine.down = nil })
	if err := second.End(held); err != nil {
		t.Fatal(err)
	}
	eventually(t, "cleaned", func() bool { return len(second.Chat("a")) == 0 })
	machine.set(func() {
		if !slices.Equal(machine.known, []string{"app.before"}) {
			t.Errorf("the cleaning was told %q", machine.known)
		}
	})
}

func TestSameMachineTwice(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	twin, err := b.Save(Environment{Name: "Twin", Kind: SSH, Host: "10.1.2.3", User: "root", Auth: "agent"}, Secrets{}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = b.SetAccess("project", []string{b.env.ID, twin.ID})
	b.request("a")
	b.until("a", Active)
	if _, err := b.Request("b", "project", "Twin", "", 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if b.state("b") == Active {
		t.Fatal("two turns on the same machine")
	}
	_, _ = b.Release(t.Context(), "a", "project", "Box")
	b.until("b", Active)
}

func TestSeveralContainersAtOnce(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.Manager.open = func(Environment, Secrets) (link, error) { return fakeLink{newMachine()}, nil }
	image, err := b.Save(Environment{Name: "Debian", Kind: Docker, Image: "debian", Slots: 2}, Secrets{}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = b.SetAccess("project", []string{image.ID})
	for _, chat := range []string{"a", "b", "c"} {
		if _, err := b.Request(chat, "project", "Debian", "", 5); err != nil {
			t.Fatal(err)
		}
	}
	b.until("a", Active)
	b.until("b", Active)
	if b.state("c") != Waiting {
		t.Fatal("three containers for two places")
	}
}

func TestBeforeAndAfterCommands(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	b := newBench(t, "", newMachine(), nil)
	b.env.Before, b.env.After = `echo "before $ONELOOP_ENVIRONMENT" >> `+log, "echo after >> "+log
	if _, err := b.Save(b.env, Secrets{}, true); err != nil {
		t.Fatal(err)
	}
	b.request("a")
	b.until("a", Active)
	_, _ = b.Release(t.Context(), "a", "project", "Box")
	if data, _ := os.ReadFile(log); string(data) != "before Box\nafter\n" {
		t.Fatalf("%q", data)
	}
	b.env.Before = "echo no such VM; exit 3"
	if _, err := b.Save(b.env, Secrets{}, true); err != nil {
		t.Fatal(err)
	}
	b.request("b")
	eventually(t, "b is told", func() bool { return b.chats.heard("b", "no such VM") })
	eventually(t, "b is out", func() bool { return b.state("b") == "" })
}

func TestSecretsStayWithTheirMachine(t *testing.T) {
	dir := t.TempDir()
	b := newBench(t, dir, newMachine(), nil)
	if info, err := os.Stat(filepath.Join(dir, secretsName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	for _, name := range []string{settingsName, lineName} {
		if data, _ := os.ReadFile(filepath.Join(dir, name)); strings.Contains(string(data), "hunter22") {
			t.Fatalf("%s has the password", name)
		}
	}
	b.env.Notes = "has Go"
	if _, err := b.Save(b.env, Secrets{}, true); err != nil || b.secrets[b.env.ID].Password != "hunter22" {
		t.Fatalf("the password was lost: %v", err)
	}
	b.env.Host = "evil.example"
	if _, err := b.Save(b.env, Secrets{}, true); err == nil {
		t.Fatal("the password follows another address")
	}
	if _, err := b.Test(t.Context(), b.env, Secrets{}, true); err == nil {
		t.Fatal("the password is tried at another address")
	}
	if _, err := b.Save(Environment{Name: "BOX", Kind: Android, Serial: "x"}, Secrets{}, false); err == nil {
		t.Fatal("two environments with one name")
	}
	if text := b.Describe("a", "project") + strings.Join(b.Names("project"), ""); strings.Contains(text, "10.1.2.3") || strings.Contains(text, "root") {
		t.Fatalf("the agent reads the address: %s", text)
	}
}

func TestDamagedSettingsAreNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsName)
	_ = os.WriteFile(path, []byte("{broken"), 0o600)
	manager := Open(dir)
	if _, err := manager.Save(Environment{Name: "x", Kind: Android, Serial: "x"}, Secrets{}, false); err == nil {
		t.Fatal("saved over a file that could not be read")
	}
	if data, _ := os.ReadFile(path); string(data) != "{broken" || manager.Overview().Problem == "" {
		t.Fatal("the damaged file changed, or the page does not say it")
	}
}

func TestMoveProjects(t *testing.T) {
	b := newBench(t, "", newMachine(), nil)
	b.MoveProjects(func(project string) string { return strings.Replace(project, "project", "renamed", 1) })
	if b.Offered("project") || !b.Offered("renamed") {
		t.Fatal("access did not follow the project")
	}
	b.MoveProjects(func(string) string { return "" })
	if b.Offered("renamed") {
		t.Fatal("a deleted project keeps its access")
	}
}

func TestWhatAnEnvironmentIsCalled(t *testing.T) {
	for want, env := range map[string]Environment{
		"reached by a command":             {Kind: Command, Command: "podman exec -i box"},
		"Linux":                            {Kind: Command, System: "Linux"},
		"SSH":                              {Kind: SSH},
		"Windows, SSH":                     {Kind: SSH, System: "Windows"},
		"Android device":                   {Kind: Android, System: "Android"},
		"a new Docker container of debian": {Kind: Docker, Image: "debian", System: "Linux"},
		"Linux, Docker":                    {Kind: Docker, Container: "box", System: "Linux"},
	} {
		if got := env.what(); got != want {
			t.Errorf("%+v is %q, not %q", env, got, want)
		}
	}
}

func TestInside(t *testing.T) {
	for name, want := range map[string]bool{"app.exe": true, "a/b": true, `a\b`: true, "": false, "/etc": false, "../x": false, "a/../../x": false, `C:\x`: false, "~/x": false, `..\x`: false, "a/..b": true} {
		if Inside(name) != want {
			t.Errorf("Inside(%q) = %v", name, !want)
		}
	}
}
