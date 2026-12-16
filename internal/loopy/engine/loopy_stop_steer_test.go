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
