// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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
