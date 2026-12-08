// SPDX-License-Identifier: MPL-2.0

package browser

import (
	"context"
	"testing"
	"time"
)

func TestEngineIdleTimeoutAndTouch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	engine := NewBrowserEngine(ctx)
	if got := engine.idleTimeout(); got != defaultBrowserIdleTimeout {
		t.Fatalf("default idleTimeout = %v, want %v", got, defaultBrowserIdleTimeout)
	}

	engine.IdleTimeout = 60 * time.Millisecond
	engine.mu.Lock()
	engine.root = engine.runCtx
	runCtx := engine.runCtx
	engine.mu.Unlock()

	if !engine.running() {
		t.Fatal("expected engine to report running")
	}

	go engine.watchIdle(runCtx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !engine.running() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("expected idle watchdog to stop the engine after IdleTimeout")
}

func TestEngineIdleRespectsVisiblePage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	engine := NewBrowserEngine(ctx)
	engine.IdleTimeout = 60 * time.Millisecond
	engine.mu.Lock()
	engine.root = engine.runCtx
	runCtx := engine.runCtx
	engine.mu.Unlock()

	session := NewBrowserSession(engine)
	p := &Page{Session: session, visible: true}
	engine.Pages.Store("p1", p)
	defer engine.Pages.Delete("p1")

	go engine.watchIdle(runCtx)
	time.Sleep(140 * time.Millisecond)
	if !engine.running() {
		t.Fatal("engine stopped while a page was still visible")
	}
}
