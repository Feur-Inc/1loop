// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"1loop/internal/loopy"
)

func TestRunFlagsConcurrentAccess(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	e.add(loopy.Message{From: "me", Text: "hello"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &run{cancel: cancel, why: "routine"}
	e.mu.Lock()
	e.run = r
	e.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 50 {
			_, _ = e.tool(ctx, "loopy_react", json.RawMessage(`{"reaction":"ok","quiet":true}`))
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			_, _ = e.tool(ctx, "loopy_quiet", json.RawMessage(`{"note":"nothing"}`))
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			e.event(ctx, r, "delta", "hi")
			e.event(ctx, r, "message_end", nil)
		}
	}()
	wg.Wait()

	e.finish(ctx, r, nil)
}
