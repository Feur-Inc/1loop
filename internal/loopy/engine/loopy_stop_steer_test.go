// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"sync"
	"testing"
	"time"
)

func TestStopDoesNotRestartSteeredMessage(t *testing.T) {
	firstStarted := make(chan struct{}, 1)
	secondStarted := make(chan struct{}, 1)
	calls := 0
	var mu sync.Mutex

	e, _ := wake(t, t.TempDir(), func([]heard) any {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			firstStarted <- struct{}{}
			time.Sleep(5 * time.Second)
			return "late"
		}
		secondStarted <- struct{}{}
		return "unexpected second turn"
	})

	e.Send("first message", nil)
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first run did not start")
	}

	// Send a second message while turn 1 is still running (stored in r.steer).
	e.Send("steered while running", nil)
	e.Stop()
	until(t, "stopped and idle", e.idle)

	select {
	case <-secondStarted:
		t.Fatal("Stop() launched a new run for the pending steered message")
	case <-time.After(250 * time.Millisecond):
	}

	for _, m := range e.View().Messages {
		if m.Pending {
			t.Errorf("steered message remained pending after Stop: %+v", m)
		}
	}
}

func TestStopDropsQueuedUserMessageDuringRoutine(t *testing.T) {
	routineStarted := make(chan struct{}, 1)
	var mu sync.Mutex
	var prompts []string

	e, _ := wake(t, t.TempDir(), func(m []heard) any {
		prompt := lastUser(m)
		mu.Lock()
		prompts = append(prompts, prompt)
		n := len(prompts)
		mu.Unlock()
		if n == 1 {
			routineStarted <- struct{}{}
			time.Sleep(5 * time.Second)
			return "late routine"
		}
		return "ok"
	})

	// Start a Loopy-initiated run (why != ""): user messages sent during it
	// go into e.queue with Pending: true rather than r.steer.
	e.enqueue(queued{text: "morning check", why: "routine"}, false)
	select {
	case <-routineStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("routine run did not start")
	}

	e.Send("queued during routine", nil)
	e.Stop()
	until(t, "stopped and idle", e.idle)

	for _, m := range e.View().Messages {
		if m.Pending {
			t.Errorf("queued user message remained pending after Stop: %+v", m)
		}
	}

	// Trigger a later routine and verify the dropped user message does not
	// fire ahead of it.
	e.enqueue(queued{text: "later routine", why: "routine"}, false)
	until(t, "later routine done", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return e.idle() && len(prompts) >= 2
	})

	mu.Lock()
	defer mu.Unlock()
	for _, p := range prompts {
		if len(p) >= len("queued during routine") && p[:len("queued during routine")] == "queued during routine" {
			t.Fatalf("dropped queued user message unexpectedly ran later: %q", prompts)
		}
	}
	if len(prompts) != 2 {
		t.Fatalf("expected exactly 2 runs (stopped routine + later routine), got %d: %q", len(prompts), prompts)
	}
}
