// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image"
	"math"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// sidebarRow is the row of that title, drawn again from the chats as they are.
func sidebarRow(t *testing.T, ui *desktopUI, title string) *tapRow {
	t.Helper()
	ui.renderChats()
	for _, object := range ui.projectList.Objects {
		if row := firstRow(object); row != nil && row.text == title {
			return row
		}
	}
	t.Fatalf("no row %q", title)
	return nil
}

func withMotion(t *testing.T, on bool) {
	off, reduced := animationsOff, systemReduced
	t.Cleanup(func() { animationsOff, systemReduced = off, reduced })
	animationsOff, systemReduced = !on, false
}

// A chat whose run asks something has an outline that fades in and out, from the question or
// the approval to its answer, and nothing moves in the sidebar otherwise.
func TestWaitingChatOutlineFades(t *testing.T) {
	withMotion(t, true)
	ui := sidebarUI(t)
	chat := &conversation{ID: "c", Title: "A chat", Config: ui.cfg, run: &chatRun{cancel: func() {}}}
	ui.chats = []*conversation{chat}
	pulse := &ui.sideGlide.waiting
	row := sidebarRow(t, ui, chat.Title)
	if row.waiting || pulse.anim != nil {
		t.Fatal("a chat at work, which asks nothing, has the outline of one that waits")
	}
	for _, ask := range []func(on string){func(id string) { chat.run.questionID = id }, func(id string) { chat.run.approvalID = id }} {
		ask("q")
		if kept := sidebarRow(t, ui, chat.Title); kept != row || !row.waiting || row.glow == nil {
			t.Fatalf("waiting %v, outline %v", row.waiting, row.glow)
		}
		if pulse.anim == nil || !slices.Equal(pulse.rows, []*tapRow{row}) {
			t.Fatal("its outline does not move")
		}
		ask("")
		if sidebarRow(t, ui, chat.Title); row.waiting || pulse.anim != nil || len(pulse.rows) != 0 {
			t.Fatal("the outline still moves once answered")
		}
	}
}

// The question card itself starts and ends it.
func TestQuestionCardOutlinesItsChat(t *testing.T) {
	ui := sidebarUI(t)
	chat := &conversation{ID: "c", Title: "A chat", Config: ui.cfg, run: &chatRun{cancel: func() {}}}
	ui.chats = []*conversation{chat}
	row := sidebarRow(t, ui, chat.Title)
	card := newQuestionCard(ui, chat, agent.QuestionRequest{ID: "q", Questions: testQuestions()})
	chat.asking, chat.run.questions, chat.run.questionID = card, card, "q"
	ui.waitsChanged(chat)
	if !row.waiting {
		t.Fatal("the row did not follow the question")
	}
	card.close()
	if row.waiting {
		t.Fatal("the row still waits once the card is gone")
	}
}

// A folded project, and the row that stands for many subchats, show that a
// chat hidden under them waits; a server's chats say it themselves.
func TestHiddenWaitingChatShows(t *testing.T) {
	ui := sidebarUI(t)
	asks := func(id, parent string) *conversation {
		chat := &conversation{ID: id, Title: id, Config: agent.Config{Workspace: "/home/u/app"}}
		if parent != "" {
			chat.Subchat = &agent.SubchatLink{Parent: parent}
		}
		return chat
	}
	ui.chats = []*conversation{asks("top", ""), asks("s1", "top"), asks("s2", "top"), asks("s3", "top"), asks("s4", "top")}
	ui.chats[4].run = &chatRun{cancel: func() {}, questionID: "q"}
	if !sidebarRow(t, ui, nestedSummary(4, 0)).waiting || sidebarRow(t, ui, "top").waiting {
		t.Error("the subchats' summary does not show that one of them waits")
	}
	ui.foldedProjects["/home/u/app"] = true
	if !sidebarRow(t, ui, "app").waiting {
		t.Error("the folded project does not show that a chat in it waits")
	}
	listed := ui.serverSideChats(projectTarget{id: "https://box"}, []remoteapi.Chat{{ID: "s", Running: true, Waiting: true}})
	if !listed[0].waiting || listed[0].subchatState() != agent.SubchatWaiting {
		t.Error("a server's waiting chat is not listed as waiting")
	}
}

// The outline fades slowly in and out, never to nothing and with no jump, and
// stands still with the animations off.
func TestWaitingOutlineFades(t *testing.T) {
	withMotion(t, true)
	start := time.Unix(0, 0)
	lowest, highest, last := 1.0, 0.0, glowLevel(start)
	for at := time.Duration(0); at <= 2*glowBreath; at += glowFrame {
		level := glowLevel(start.Add(at))
		if step := math.Abs(level - last); step > 0.1 {
			t.Errorf("at %v it jumps by %.2f", at, step)
		}
		lowest, highest, last = min(lowest, level), max(highest, level), level
	}
	if lowest < 0.05 || lowest > 0.2 || highest < 0.95 {
		t.Errorf("it fades between %.2f and %.2f", lowest, highest)
	}
	withMotion(t, false)
	if first := glowLevel(start); first != glowLevel(start.Add(glowBreath/2)) || first < 0.5 {
		t.Error("it moves, or hardly shows, with the animations off")
	}
}

// A fade is cheap: the picture is drawn once, its frames come far enough
// apart for the window to paint the row alone, and none is drawn that would
// look the same or while the sidebar is folded.
func TestWaitingOutlineIsCheap(t *testing.T) {
	withMotion(t, true)
	ui := sidebarUI(t)
	chat := &conversation{ID: "c", Title: "A chat", Config: ui.cfg, run: &chatRun{cancel: func() {}, questionID: "q"}}
	ui.chats = []*conversation{chat}
	row := sidebarRow(t, ui, chat.Title)
	test.WidgetRenderer(row).Layout(fyne.NewSize(345, 33))
	picture := row.glow.image.Image
	if picture == nil {
		t.Fatal("no outline")
	}
	if centre := picture.(*image.NRGBA).NRGBAAt(172, 16).A; centre != 0 {
		t.Errorf("the glow covers the text: %d", centre)
	}
	pulse, shown := &waitingPulse{rows: []*tapRow{row}}, true
	pulse.shown = func() bool { return shown }
	start := time.Unix(1000, 0)
	frames, last := 0, time.Time{}
	for at := time.Duration(0); at < time.Minute; at += time.Second / 60 {
		if pulse.tick(start.Add(at)) {
			if gap := start.Add(at).Sub(last); gap < 50*time.Millisecond {
				t.Fatalf("two frames %v apart: each paints the whole window", gap)
			}
			frames, last = frames+1, start.Add(at)
			if got := 1 - row.glow.image.Translucency; math.Abs(got-pulse.level) > 1e-9 {
				t.Fatalf("the row is at %.2f, not %.2f", got, pulse.level)
			}
		}
	}
	if perSecond := float64(frames) / 60; perSecond < 8 || perSecond > 15 {
		t.Errorf("%.1f frames a second", perSecond)
	}
	if row.glow.image.Image != picture {
		t.Error("the picture was drawn again")
	}
	shown = false
	for at := time.Minute; at < time.Minute+glowBreath; at += time.Second / 60 {
		if pulse.tick(start.Add(at)) {
			t.Fatal("it draws while the sidebar is folded")
		}
	}
}
