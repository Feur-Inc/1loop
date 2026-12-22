// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"1loop/internal/agent"
)

func TestClearIgnoresLateEventsAndFinishOfStaleRun(t *testing.T) {
	firstStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{}, 1)
	var mu sync.Mutex
	calls := 0

	e, _ := wake(t, t.TempDir(), func([]heard) any {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			firstStarted <- struct{}{}
			<-releaseFirst
			return "stale reply"
		}
		secondStarted <- struct{}{}
		return "unexpected second turn"
	})
	e.clearWait = 30 * time.Millisecond

	if _, err := e.Send("before clear", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first run did not start")
	}
	// Steer a message while turn 1 is active; Clear() must drop it.
	if _, err := e.Send("steered before clear", nil); err != nil {
		t.Fatal(err)
	}

	e.mu.Lock()
	oldRun := e.run
	e.mu.Unlock()
	if oldRun == nil {
		t.Fatal("expected active run before Clear()")
	}

	e.Clear()

	// Clear() returned while oldRun is still blocked; simulate late events
	// from the dying run.
	e.event(context.Background(), oldRun, "delta", "stale text")
	e.event(context.Background(), oldRun, "message_end", nil)
	e.event(context.Background(), oldRun, "history", []agent.Message{{Role: "assistant", Content: "stale"}})
	e.event(context.Background(), oldRun, "session", "stale-session")
	e.event(context.Background(), oldRun, "usage", 1234)
	e.event(context.Background(), oldRun, "context_note", "stale note")

	// Let the slow run finish and run finish().
	close(releaseFirst)
	select {
	case <-oldRun.done:
	case <-time.After(3 * time.Second):
		t.Fatal("old run did not exit")
	}

	select {
	case <-secondStarted:
		t.Fatal("stale run restarted a new turn after Clear()")
	case <-time.After(150 * time.Millisecond):
	}

	e.store.Lock()
	msgs := len(e.store.Messages)
	hist := len(e.store.History)
	recs := len(e.store.Records)
	sess := e.store.Session
	e.store.Unlock()
	e.mu.Lock()
	used := e.used
	running := e.run != nil
	e.mu.Unlock()

	if msgs != 0 || hist != 0 || recs != 0 || sess != "" || used != 0 || running {
		t.Fatalf("store/engine repopulated after Clear: msgs=%d hist=%d recs=%d sess=%q used=%d running=%v",
			msgs, hist, recs, sess, used, running)
	}
}

func TestClearAllowsImmediateNewRunWhileOldRunUnwinds(t *testing.T) {
	firstStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	calls := 0

	e, _ := wake(t, t.TempDir(), func(m []heard) any {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			firstStarted <- struct{}{}
			<-releaseFirst
			return "stale answer"
		}
		return "fresh answer"
	})
	e.clearWait = 30 * time.Millisecond

	if _, err := e.Send("old message", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first run did not start")
	}

	e.mu.Lock()
	oldRun := e.run
	e.mu.Unlock()

	e.Clear()

	if _, err := e.Send("fresh message", nil); err != nil {
		t.Fatal(err)
	}
	close(releaseFirst)
	select {
	case <-oldRun.done:
	case <-time.After(3 * time.Second):
		t.Fatal("old run did not exit")
	}
	until(t, "fresh reply", func() bool {
		if !e.idle() {
			return false
		}
		for _, m := range e.View().Messages {
			if m.From == "loopy" && m.Text == "fresh answer" {
				return true
			}
		}
		return false
	})

	for _, m := range e.View().Messages {
		if m.Text == "old message" || m.Text == "stale answer" || m.Note == "Stopped" {
			t.Fatalf("unexpected stale message after Clear: %+v", m)
		}
	}
}
