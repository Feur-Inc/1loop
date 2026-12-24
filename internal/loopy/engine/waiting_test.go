// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"1loop/internal/loopy"
)

// prompts records what a fake model is asked; the first answer takes its time.
type prompts struct {
	mu      sync.Mutex
	all     []string
	started chan struct{}
}

func (p *prompts) reply(m []heard) any {
	p.mu.Lock()
	p.all = append(p.all, lastUser(m))
	first := len(p.all) == 1
	p.mu.Unlock()
	if first {
		p.started <- struct{}{}
		time.Sleep(3 * time.Second)
	}
	return "ok"
}

func (p *prompts) asked(text string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.all, func(prompt string) bool { return strings.Contains(prompt, text) })
}

// Stop ends the run and starts nothing, but a routine or a card's answer
// that waited is done after the next message, not lost.
func TestStopKeepsWhatIsNotAMessage(t *testing.T) {
	p := &prompts{started: make(chan struct{}, 1)}
	e, _ := wake(t, t.TempDir(), p.reply)
	e.Send("long work", nil)
	<-p.started
	e.enqueue(queued{text: "morning check", why: "routine"}, false)
	e.Stop()
	until(t, "stopped", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.run == nil })
	time.Sleep(300 * time.Millisecond)
	if p.asked("morning check") {
		t.Fatal("something started by itself after Stop")
	}
	if e.Busy() {
		t.Error("what waits after Stop keeps the engine awake")
	}
	e.Send("hello", nil)
	until(t, "the message, then the routine", func() bool { return p.asked("hello") && p.asked("morning check") && e.idle() })
}

// What waits when 1loop closes is done at the next start.
func TestWaitingOutlivesTheApp(t *testing.T) {
	dir := t.TempDir()
	p := &prompts{started: make(chan struct{}, 1)}
	e, _ := wake(t, dir, p.reply)
	e.enqueue(queued{text: "long work", why: "routine"}, false)
	<-p.started
	e.Send("a question meanwhile", nil)
	e.enqueue(queued{text: "the user said yes"}, false)
	e.Close()

	again := &prompts{started: make(chan struct{}, 1)}
	e, _ = wake(t, dir, again.reply)
	until(t, "both", func() bool {
		return again.asked("a question meanwhile") && again.asked("the user said yes") && e.idle()
	})
	for _, m := range e.View().Messages {
		if m.Pending {
			t.Errorf("still pending: %+v", m)
		}
	}
}

// 1loop ends the context it gave before it calls Close: the message that was
// to join the run, and what waits behind it, are kept all the same.
func TestWaitingOutlivesAContextThatEndsFirst(t *testing.T) {
	dir := t.TempDir()
	p := &prompts{started: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	e, _ := wakeIn(t, ctx, dir, p.reply)
	e.Send("long work", nil)
	<-p.started
	e.Send("a question meanwhile", nil) // joins the run at its next step
	e.enqueue(queued{text: "the user said yes"}, false)
	cancel()
	until(t, "the run's end", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.run == nil })
	if _, err := e.Send("too late", nil); err == nil {
		t.Error("a message is taken while 1loop closes")
	}
	e.Close()
	if p.asked("a question meanwhile") || p.asked("the user said yes") {
		t.Fatal("something started while 1loop was closing")
	}

	again := &prompts{started: make(chan struct{}, 1)}
	e, _ = wake(t, dir, again.reply)
	until(t, "both", func() bool {
		return again.asked("a question meanwhile") && again.asked("the user said yes") && e.idle()
	})
}

// What Stop drops stays dropped when 1loop closes before the run has ended.
func TestStopThenCloseForgetsTheMessage(t *testing.T) {
	dir := t.TempDir()
	p := &prompts{started: make(chan struct{}, 1)}
	e, _ := wake(t, dir, p.reply)
	e.Send("long work", nil)
	<-p.started
	e.Send("never mind", nil)
	e.Stop()
	e.Close()
	for _, m := range e.View().Messages {
		if m.Pending {
			t.Errorf("still pending: %+v", m)
		}
	}
}

// A message sent before what waited at the last close has started waits
// behind it, and is marked so.
func TestMessageBehindARestoredOneIsPending(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	first := e.add(loopy.Message{From: "me", Text: "restored", Pending: true})
	e.mu.Lock()
	e.queue = append(e.queue, queued{text: "restored", message: first.ID})
	e.mu.Unlock()
	if message, _ := e.Send("new", nil); !message.Pending {
		t.Error("the message waits and does not say so")
	}
	until(t, "both answered", e.idle)
}

// A routine that waits after Stop goes on when its time comes again, once.
func TestStoppedRoutineGoesOnAtItsNextTime(t *testing.T) {
	p := &prompts{started: make(chan struct{}, 1)}
	e, _ := wake(t, t.TempDir(), p.reply)
	routine := loopy.Routine{ID: "r1", Title: "Check", Task: "morning check", When: "every 1h", On: true, LastRun: e.now()}
	e.store.Lock()
	e.store.Routines = append(e.store.Routines, routine)
	e.store.Unlock()
	e.Send("long work", nil)
	<-p.started
	e.start(routine, "schedule", "")
	e.Stop()
	until(t, "stopped", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.run == nil })
	e.store.Lock()
	e.store.Routines[0].LastRun = e.now().Add(-2 * time.Hour)
	e.store.Unlock()
	e.tick(e.now())
	until(t, "the routine", func() bool { return p.asked("morning check") && e.idle() })
	if r, _ := e.routine("r1"); e.now().Sub(r.LastRun) > time.Hour {
		t.Error("the routine is due again right after it ran")
	}
}
