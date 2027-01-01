// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/microphone"
)

// fakeMicrophone hears what it is given, and nothing by itself.
type fakeMicrophone struct {
	once  sync.Once
	ended chan struct{}
	level func(float32)
}

func (mic *fakeMicrophone) Done() <-chan struct{} { return mic.ended }
func (mic *fakeMicrophone) unplug()               { mic.once.Do(func() { close(mic.ended) }) }
func (mic *fakeMicrophone) Stop() []byte {
	mic.unplug()
	loud := make([]byte, microphone.Rate)
	for i := range loud {
		loud[i] = 0x20
	}
	return microphone.WAV(loud)
}

type written struct {
	text string
	err  error
}

// dictationUI is a window whose ChatGPT account dictates: answers are what
// ChatGPT says of each recording, mic the microphone opened last.
func dictationUI(t *testing.T) (ui *desktopUI, mic func() *fakeMicrophone, answers chan written) {
	t.Helper()
	savedMic, savedChatGPT, savedSupport, savedMotion := openMicrophone, transcribeSpeech, dictationSupported, animationsOff
	t.Cleanup(func() {
		openMicrophone, transcribeSpeech, dictationSupported, animationsOff = savedMic, savedChatGPT, savedSupport, savedMotion
	})
	dictationSupported, animationsOff = true, true
	var mu sync.Mutex
	var last *fakeMicrophone
	openMicrophone = func(ctx context.Context, level func(float32)) (microphoneRecording, error) {
		mu.Lock()
		defer mu.Unlock()
		last = &fakeMicrophone{ended: make(chan struct{}), level: level}
		return last, nil
	}
	answers = make(chan written, 4)
	transcribeSpeech = func(ctx context.Context, _ *agent.App, conn agent.Connection, _ []byte) (string, error) {
		if conn.ID != "chatgpt" {
			t.Errorf("written by %q", conn.ID)
		}
		select {
		case answer := <-answers:
			return answer.text, answer.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	ui = settingsUI(t)
	ui.connectionsList = []agent.Connection{
		{ID: "claude", Name: "Claude Code", Provider: "claudecode", Enabled: true},
		{ID: "chatgpt", Name: "ChatGPT", Provider: "openai", Dictation: true},
	}
	ui.syncDictation()
	return ui, func() *fakeMicrophone { mu.Lock(); defer mu.Unlock(); return last }, answers
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		test.Drain()
		if done() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func record(t *testing.T, ui *desktopUI) {
	t.Helper()
	test.Tap(ui.dictation.mic)
	eventually(t, "recording", func() bool { return ui.dictation.state == dictationRecording })
}

// The microphone is there for every model once a ChatGPT account dictates,
// and only then.
func TestDictationButtonFollowsTheAccount(t *testing.T) {
	ui, _, _ := dictationUI(t)
	if !ui.dictation.object.Visible() {
		t.Fatal("no microphone")
	}
	ui.connectionsList[1].Dictation = false
	ui.syncDictation()
	if ui.dictation.object.Visible() {
		t.Fatal("a microphone without an account")
	}
	ui.connectionsList[1].Dictation = true
	dictationSupported = false
	ui.syncDictation()
	if ui.dictation.object.Visible() {
		t.Fatal("a microphone on a system that cannot record")
	}
}

func TestDictationWritesAtTheCursor(t *testing.T) {
	ui, mic, answers := dictationUI(t)
	ui.prompt.SetText("Fix then commit")
	ui.prompt.CursorRow, ui.prompt.CursorColumn = 0, 3
	record(t, ui)
	if width := ui.dictation.object.MinSize().Width; width != dictationWidth() {
		t.Fatalf("the pill is %v wide", width)
	}
	mic().level(0.7)
	eventually(t, "the level", func() bool { return ui.dictation.levels[dictationBars-1] == 0.7 })
	answers <- written{text: "the test"}
	test.Tap(ui.dictation.done)
	eventually(t, "the text", func() bool { return ui.prompt.Text == "Fix the test then commit" })
	if ui.dictation.state != dictationIdle || ui.dictation.object.MinSize().Width != dictationButton {
		t.Fatal("the pill stays open")
	}
	ui.prompt.TypedShortcut(&fyne.ShortcutUndo{})
	if ui.prompt.Text != "Fix then commit" {
		t.Fatalf("undone: %q", ui.prompt.Text)
	}
}

// Enter while dictating writes the text down, then sends it.
func TestDictationThenSend(t *testing.T) {
	ui, _, answers := dictationUI(t)
	record(t, ui)
	sent := ""
	send := ui.dictation.before(func() { sent = ui.prompt.Text })
	send()
	if sent != "" || ui.dictation.state != dictationWriting {
		t.Fatalf("sent %q too early", sent)
	}
	answers <- written{text: "Hello"}
	eventually(t, "the message", func() bool { return sent == "Hello" })
	sent = ""
	if send(); sent != "Hello" {
		t.Fatal("without a dictation, it sends at once")
	}
}

func TestDictationEscapeCancels(t *testing.T) {
	ui, mic, answers := dictationUI(t)
	record(t, ui)
	focused, _ := ui.window.Canvas().Focused().(*chatEntry) // the click on the microphone took it
	if focused != ui.prompt {
		t.Fatal("the prompt does not get the keys")
	}
	focused.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if ui.dictation.state != dictationIdle || ui.dictating != nil {
		t.Fatal("still recording")
	}
	record(t, ui)
	mic().unplug() // ends by itself: what was said is written
	eventually(t, "writing", func() bool { return ui.dictation.state == dictationWriting })
	test.Tap(ui.dictation.cancel)
	answers <- written{text: "too late"}
	time.Sleep(20 * time.Millisecond)
	test.Drain()
	if ui.prompt.Text != "" {
		t.Fatalf("wrote %q after a cancel", ui.prompt.Text)
	}
}

// A failure keeps the recording, to try again.
func TestDictationTriesAgain(t *testing.T) {
	ui, _, answers := dictationUI(t)
	record(t, ui)
	answers <- written{err: errors.New("ChatGPT could not be reached")}
	test.Tap(ui.dictation.done)
	eventually(t, "the failure", func() bool { return ui.dictation.state == dictationFailed })
	answers <- written{text: "Hello"}
	test.Tap(ui.dictation.done)
	eventually(t, "the text", func() bool { return ui.prompt.Text == "Hello" })

	record(t, ui)
	answers <- written{err: agent.ErrNothingHeard}
	test.Tap(ui.dictation.done)
	eventually(t, "the end", func() bool { return ui.dictation.state == dictationIdle })
}

// What was said in a chat goes to that chat, though another one shows by
// the time it is written, and is not sent.
func TestDictationStaysWithItsChat(t *testing.T) {
	ui, _, answers := dictationUI(t)
	ui.prompt.switchDraft("one")
	ui.prompt.SetText("Look:")
	record(t, ui)
	sent := false
	ui.dictation.finish(func() { sent = true })
	ui.prompt.switchDraft("two")
	answers <- written{text: "it fails"}
	eventually(t, "the end", func() bool { return ui.dictation.state == dictationIdle })
	if ui.prompt.Text != "" || ui.drafts.get("one") != "Look: it fails" || sent {
		t.Fatalf("shown %q, draft %q, sent %v", ui.prompt.Text, ui.drafts.get("one"), sent)
	}
}

func TestJoinDictated(t *testing.T) {
	for _, test := range [][4]string{
		{"", "a", "", "a"},
		{"x", "a", "y", "x a y"},
		{"x ", "a", " y", "x a y"},
		{"x\n", "a", ".", "x\na."},
		{"(", "a", ")", "(a)"},
	} {
		if got := joinDictated(test[0], test[1], test[2]); got != test[3] {
			t.Errorf("%q: got %q", test, got)
		}
	}
}

// Whatever their order in the list, one account dictates.
func TestOneAccountDictates(t *testing.T) {
	list := func() []agent.Connection {
		return []agent.Connection{{ID: "a", Provider: "openai"}, {ID: "b", Provider: "openai", Dictation: true}, {ID: "c", Provider: "openai"}}
	}
	for _, id := range []string{"a", "b", "c", "new"} {
		kept, dictating := keepConnection(list(), agent.Connection{ID: id, Provider: "openai", Dictation: true}), []string{}
		for _, conn := range kept {
			if conn.Dictation {
				dictating = append(dictating, conn.ID)
			}
		}
		if len(dictating) != 1 || dictating[0] != id {
			t.Errorf("turned on for %s: %v dictate", id, dictating)
		}
	}
	if kept := keepConnection(list(), agent.Connection{ID: "a", Name: "Mine"}); !kept[1].Dictation || kept[0].Name != "Mine" || len(kept) != 3 {
		t.Errorf("another change: %+v", kept)
	}
}

// A new pane has the microphone at once.
// While a task runs, the microphone is left of Stop, in 1loop as in Loopy.
func TestDictationLeftOfStop(t *testing.T) {
	ui, _, _ := dictationUI(t)
	check := func(where string, mic, stop, send fyne.CanvasObject) {
		t.Helper()
		x := func(o fyne.CanvasObject) float32 { return fyne.CurrentApp().Driver().AbsolutePositionForObject(o).X }
		if !(x(mic) < x(stop) && x(stop) < x(send)) {
			t.Errorf("%s: microphone at %v, Stop at %v, send at %v", where, x(mic), x(stop), x(send))
		}
	}
	ui.steer.Show()
	ui.stop.Show()
	ui.controls.Refresh()
	check("1loop", ui.dictation.object, ui.stop, ui.send)

	loopy := newLoopyMode(ui)
	loopy.stopBtn.Show()
	window := test.NewWindow(loopy.main)
	defer window.Close()
	window.Resize(fyne.NewSize(900, 600))
	check("Loopy", loopy.dictation.object, loopy.stopBtn, loopy.sendBtn)
}

func TestDictationInANewPane(t *testing.T) {
	ui, _, _ := dictationUI(t)
	pane := ui.splitPane(nil, false)
	if pane == nil || !pane.dictation.object.Visible() {
		t.Fatal("no microphone in the new pane")
	}
}

// Loopy's microphone follows the accounts from any pane or window, and stops
// with its window.
func TestDictationOfLoopyInAnotherWindow(t *testing.T) {
	ui, mic, _ := dictationUI(t)
	other := &desktopUI{desktopApp: ui.desktopApp, window: test.NewWindow(nil)}
	ui.windows = append(ui.windows, other)
	other.window.SetContent(other.build())
	other.loopy = &loopyMode{ui: other, prompt: newChatEntry()}
	other.loopy.dictation = newDictation(other, other.loopy.prompt, func() {})
	loopy := other.loopy.dictation
	if ui.syncDictation(); !loopy.object.Visible() {
		t.Fatal("no microphone in Loopy's window")
	}
	test.Tap(loopy.mic)
	eventually(t, "recording", func() bool { return loopy.state == dictationRecording })
	other.releaseWindow()
	if loopy.state != dictationIdle || ui.dictating != nil {
		t.Errorf("the window closed: state %v", loopy.state)
	}
	mic().unplug()
}

// Esc closes a dictation that failed, as its tip says.
func TestDictationEscapeClosesAFailure(t *testing.T) {
	ui, _, answers := dictationUI(t)
	record(t, ui)
	answers <- written{err: errors.New("ChatGPT could not be reached")}
	test.Tap(ui.dictation.done)
	eventually(t, "the failure", func() bool { return ui.dictation.state == dictationFailed })
	ui.prompt.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if ui.dictation.state != dictationIdle {
		t.Error("the pill stays open")
	}
}
