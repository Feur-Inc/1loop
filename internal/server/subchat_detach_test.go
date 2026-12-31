// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
)

// detachServer is a server with a chat to start subchats from, whose model
// answers once gate is closed when its prompt says HOLD.
func detachServer(t *testing.T, gate <-chan struct{}) (*headlessServer, *serverChat) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	server, err := newHeadlessServer(ctx, t.TempDir(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.close(); cancel() })
	server.readMemory = func() platform.MemoryStatus {
		return platform.MemoryStatus{TotalBytes: 32 << 30, AvailableBytes: 16 << 30}
	}
	parent := &serverChat{ID: "parent", Title: "Main", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Config: agent.Config{Provider: "compatible", BaseURL: blockingSubchatModel(t, gate), Model: "mock", Workspace: server.root}}
	server.mu.Lock()
	server.chats = []*serverChat{parent}
	server.mu.Unlock()
	return server, parent
}

func startShared(t *testing.T, server *headlessServer, parent *serverChat, title, brief string) *serverChat {
	t.Helper()
	info, err := server.startSubchat(server.ctx, parent, agent.SubchatRequest{Title: title, Brief: brief, Context: "fresh", Isolation: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.chatLocked(info.ID)
}

// detach is the clients' request.
func detach(t *testing.T, server *headlessServer, id string, want int) {
	t.Helper()
	request := httptest.NewRequest("POST", "/api/chats/"+id+"/detach", strings.NewReader("{}"))
	request.SetPathValue("id", id)
	response := httptest.NewRecorder()
	server.detachChat(response, request)
	if response.Code != want {
		t.Fatalf("detach %s: %d %s", id, response.Code, response.Body)
	}
}

const detachedPrefix, endedPrefix = "Subchat ", " ended its turn"

// told are the notes about a subchat its parent got: that it was converted,
// and that a turn of it ended.
func told(parent *serverChat) (converted, ended int) {
	for _, item := range parent.Items {
		if item.Kind == "note" && strings.HasPrefix(item.Text, detachedPrefix) {
			if strings.Contains(item.Text, "was converted to a normal chat by the user") {
				converted++
			} else if strings.Contains(item.Text, endedPrefix) {
				ended++
			}
		}
	}
	return converted, ended
}

// A subchat converted while it works keeps its turn, what waits in it and
// what it asks the user. Its parent hears it once, gets no report, and no
// longer lists, stops or deletes it. It is still a normal chat after a
// restart.
func TestDetachWorkingSubchat(t *testing.T) {
	gate := make(chan struct{})
	server, parent := detachServer(t, gate)
	sub := startShared(t, server, parent, "Fix parser", "HOLD on")
	server.mu.Lock()
	run := sub.run
	sub.queue = []agent.Message{{Role: "user", Content: "then this"}}
	run.approval = &remoteapi.Approval{Chat: sub.ID, ID: "ask", Title: "Run it?"}
	server.mu.Unlock()

	detach(t, server, sub.ID, 200)
	detach(t, server, sub.ID, 200) // clicked twice: nothing more
	detach(t, server, "nope", 404)

	server.mu.Lock()
	if sub.Subchat != nil || sub.run != run || len(sub.queue) != 1 || run.approval == nil || len(sub.ReportTo) != 0 {
		t.Fatalf("after converting: link %+v, same turn %v, queue %d, approval %v, reports to %v", sub.Subchat, sub.run == run, len(sub.queue), run.approval, sub.ReportTo)
	}
	if n := countNotes(sub, "Converted to a normal chat: “Main”"); n != 1 {
		t.Fatalf("%d notes in the converted chat", n)
	}
	if first := server.sidebarLocked().Rank[remoteapi.ChatKey(sub.ID)]; first >= 0 {
		t.Fatalf("not first among the chats: rank %d", first)
	}
	if server.runningSubchatsLocked() != 0 || len(server.metaLocked(parent).Subchats) != 0 || server.metaLocked(sub).Parent != "" {
		t.Fatal("it still counts as a subchat")
	}
	server.stopTreeLocked(parent, 0) // its old parent's Stop does not reach it
	run.approval = nil
	server.mu.Unlock()
	if err := server.subchatAccess(parent).Stop(server.ctx, sub.ID); err == nil {
		t.Fatal("the parent's agent stopped it")
	}

	close(gate)
	waitFor(t, server, "both turns of the converted chat, and its parent's", func() bool {
		return sub.run == nil && len(sub.queue) == 0 && parent.run == nil
	})
	server.mu.Lock()
	if last := agent.LastAnswer(sub.Items); last != "done" {
		t.Fatalf("its work was cut: %q in %+v", last, sub.Items)
	}
	if converted, ended := told(parent); converted != 1 || ended != 0 {
		t.Fatalf("the parent heard %d conversions and %d reports", converted, ended)
	}
	err := server.saveLocked()
	server.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	again, err := newHeadlessServer(server.ctx, server.root, server.dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer again.close()
	if err := again.removeChat("parent"); err != nil {
		t.Fatal(err)
	}
	again.mu.Lock()
	defer again.mu.Unlock()
	if kept := again.chatLocked(sub.ID); kept == nil || kept.Subchat != nil || kept.Config.Workspace != sub.Config.Workspace || len(kept.Items) != len(sub.Items) {
		t.Fatalf("after a restart, its old parent deleted: %+v", kept)
	}
}

// A queued subchat converted starts right away, whatever the subchats at
// work; one at work leaves its place to the next in the queue.
func TestDetachQueuedSubchat(t *testing.T) {
	gate := make(chan struct{})
	server, parent := detachServer(t, gate)
	server.maxSubchats = 1
	first := startShared(t, server, parent, "First", "HOLD first")
	second := startShared(t, server, parent, "Second", "HOLD second")
	third := startShared(t, server, parent, "Third", "HOLD third")
	server.mu.Lock()
	if second.QueuedSubchat == nil || third.QueuedSubchat == nil {
		t.Fatal("they are not queued")
	}
	server.mu.Unlock()

	detach(t, server, second.ID, 200)
	server.mu.Lock()
	if second.QueuedSubchat != nil || second.run == nil || third.QueuedSubchat == nil || len(server.subchatQueue) != 1 {
		t.Fatalf("second runs %v, third queued %v, queue %d", second.run != nil, third.QueuedSubchat != nil, len(server.subchatQueue))
	}
	server.mu.Unlock()
	detach(t, server, first.ID, 200)
	server.mu.Lock()
	if third.run == nil {
		t.Fatal("the next in the queue did not start")
	}
	server.mu.Unlock()
	close(gate)
	waitFor(t, server, "every chat to end", func() bool {
		return first.run == nil && second.run == nil && third.run == nil && parent.run == nil && third.Subchat.Ended == agent.SubchatDone
	})
	server.mu.Lock()
	defer server.mu.Unlock()
	if converted, ended := told(parent); converted != 2 || ended != 1 {
		t.Fatalf("the parent heard %d conversions and %d reports", converted, ended)
	}
}

// A converted subchat keeps its own subchats, which still report to it.
func TestDetachKeepsItsOwnSubchats(t *testing.T) {
	gate := make(chan struct{})
	server, parent := detachServer(t, gate)
	sub := startShared(t, server, parent, "Middle", "quick")
	waitFor(t, server, "the middle chat's report", func() bool { return sub.run == nil && parent.run == nil })
	under := startShared(t, server, sub, "Under", "HOLD under")

	detach(t, server, sub.ID, 200)
	server.mu.Lock()
	if server.parentLocked(under) != sub || server.subchatDepthLocked(under) != 1 || server.subchatDepthLocked(sub) != 0 {
		t.Fatal("its own subchat left it")
	}
	server.mu.Unlock()
	close(gate)
	waitFor(t, server, "the subchat's report to the converted chat", func() bool {
		_, ended := told(sub)
		return ended == 1 && sub.run == nil && under.run == nil && parent.run == nil
	})
	server.mu.Lock()
	defer server.mu.Unlock()
	// Its subchat's end would have woken it, and that turn reported: the
	// parent was told, after the first report.
	if converted, ended := told(parent); converted != 1 || ended != 1 {
		t.Fatalf("the parent heard %d conversions and %d reports", converted, ended)
	}
}

// Converting a subchat that ended wakes no idle parent: it has its report.
func TestDetachEndedSubchatWakesNobody(t *testing.T) {
	server, parent := detachServer(t, nil)
	sub := startShared(t, server, parent, "Done", "quick")
	waitFor(t, server, "the report", func() bool { return sub.run == nil && parent.run == nil })
	server.mu.Lock()
	items := len(parent.Items)
	server.mu.Unlock()
	detach(t, server, sub.ID, 200)
	server.mu.Lock()
	defer server.mu.Unlock()
	if parent.run != nil || len(parent.Items) != items {
		t.Fatalf("the parent was woken: %+v", parent.Items[items:])
	}
}

// Converted at the very moment its turn ends, a subchat either reported or
// is told of as converted: its parent never hears nothing, nor a report
// after the conversion.
func TestDetachAsTheTurnEnds(t *testing.T) {
	for i := range 20 {
		gate := make(chan struct{})
		server, parent := detachServer(t, gate)
		sub := startShared(t, server, parent, "Racing", "HOLD on")
		go func() {
			time.Sleep(time.Duration(i) * 500 * time.Microsecond)
			detach(t, server, sub.ID, 200)
		}()
		close(gate)
		waitFor(t, server, "both to settle", func() bool {
			converted, ended := told(parent)
			return sub.Subchat == nil && sub.run == nil && parent.run == nil && len(parent.steer) == 0 && converted+ended > 0
		})
		server.mu.Lock()
		converted := false
		for _, item := range parent.Items {
			if strings.Contains(item.Text, "was converted to a normal chat") {
				converted = true
			} else if converted && strings.Contains(item.Text, endedPrefix) {
				t.Errorf("a report came after the conversion: %+v", parent.Items)
			}
		}
		server.mu.Unlock()
	}
}

// A subchat whose parent was deleted becomes a normal chat too.
func TestDetachWithoutParent(t *testing.T) {
	server, _ := detachServer(t, nil)
	lost := &serverChat{ID: "lost", Title: "Lost", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Config: agent.Config{Workspace: server.root}, Subchat: &agent.SubchatLink{Parent: "gone"}, ReportTo: []string{"gone"}}
	server.mu.Lock()
	server.chats = append(server.chats, lost)
	server.mu.Unlock()
	detach(t, server, "lost", 200)
	server.mu.Lock()
	defer server.mu.Unlock()
	if lost.Subchat != nil || len(lost.ReportTo) != 0 || countNotes(lost, "Converted to a normal chat") != 1 {
		t.Fatalf("%+v", lost)
	}
}

// Converted after a restart that cut both turns off, before they resume:
// the chat resumes and reports to nobody, and the parent resumes its own
// turn, which reads that the chat was converted.
func TestDetachBeforeResuming(t *testing.T) {
	server, parent := detachServer(t, nil)
	sub := &serverChat{ID: "sub", Title: "Cut", Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Config: parent.Config, Subchat: &agent.SubchatLink{Parent: "parent"}}
	resume := agent.Message{Role: "user", Internal: true, Content: "[Resumed]"}
	server.mu.Lock()
	server.chats = append(server.chats, sub)
	server.cutOffs = []cutOffTurn{{chat: sub, reportTo: []string{"parent"}, resume: &resume}, {chat: parent, resume: &resume}}
	server.mu.Unlock()
	detach(t, server, "sub", 200)
	server.mu.Lock()
	defer server.mu.Unlock()
	if parent.run != nil || len(parent.steer) != 1 {
		t.Fatalf("the parent started a turn before its own resumed: %v, %d waiting", parent.run != nil, len(parent.steer))
	}
	var started []string
	server.resumeCutOffLocked(func(chat *serverChat, _ agent.Message) { started = append(started, chat.ID) })
	if !slices.Equal(started, []string{"sub", "parent"}) || len(sub.ReportTo) != 0 || len(parent.steer) != 1 {
		t.Fatalf("resumed %v, reports to %v, %d waiting in the parent", started, sub.ReportTo, len(parent.steer))
	}
}

// A subchat that shares the folder 1loop made for its parent keeps it once
// converted: the folder goes with the last chat in it.
func TestDetachKeepsTheChatFolder(t *testing.T) {
	server, parent := detachServer(t, nil)
	folder, err := agent.NewScratchWorkspace(server.scratchBase())
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	parent.Config.Workspace, parent.Config.Scratch = folder, folder
	server.mu.Unlock()
	sub := startShared(t, server, parent, "Notes", "quick")
	waitFor(t, server, "the report", func() bool { return sub.run == nil && parent.run == nil })
	detach(t, server, sub.ID, 200)
	server.mu.Lock()
	if !sub.Config.InScratch() || !server.scratchUsedLocked(folder, parent) {
		t.Fatalf("its folder: %+v", sub.Config)
	}
	server.mu.Unlock()
	if err := server.removeChat("parent"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(folder); err != nil {
		t.Fatalf("the folder went with the parent: %v", err)
	}
	if err := server.removeChat(sub.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(folder); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the folder stays after its last chat")
		}
	}
}
