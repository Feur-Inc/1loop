// SPDX-License-Identifier: MPL-2.0

package browser

import (
	"context"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"1loop/internal/platform"
)

// DefaultIdleTimeout is how long the desktop's Chrome stays open with no
// tab shown or used. Then it closes to give its memory back, and its tabs
// sleep: each keeps its address and, on screen, its last frame. Showing one,
// acting in it or a tool using it starts Chrome again and reloads the page.
const DefaultIdleTimeout = 30 * time.Minute

func (engine *Engine) touch() {
	if engine != nil {
		engine.lastUsed.Store(time.Now().UnixNano())
	}
}

func (engine *Engine) running() bool {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.root != nil && engine.runCtx.Err() == nil
}

// pages are the engine's started tabs, asleep or not.
func (engine *Engine) pages() []*Page {
	var pages []*Page
	engine.Pages.Range(func(_, value any) bool {
		if page, ok := value.(*Page); ok {
			pages = append(pages, page)
		}
		return true
	})
	return pages
}

// watchIdle closes Chrome once no tab has been shown or used for
// IdleTimeout. It ends with the Chrome it watches.
func (engine *Engine) watchIdle(runCtx context.Context) {
	timeout := engine.IdleTimeout
	interval := max(min(timeout/4, 30*time.Second), 10*time.Millisecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-runCtx.Done():
			return
		case <-ticker.C:
		}
		if engine.sleepIfIdle(runCtx, timeout) {
			return
		}
	}
}

// sleepIfIdle puts the tabs to sleep and closes Chrome, when nothing has
// used them for timeout. It says whether it did.
func (engine *Engine) sleepIfIdle(runCtx context.Context, timeout time.Duration) bool {
	idle := func() bool {
		for _, page := range engine.pages() {
			if page.wanted() {
				engine.touch()
				return false
			}
		}
		return time.Since(time.Unix(0, engine.lastUsed.Load())) >= timeout
	}
	if !idle() {
		return false
	}
	engine.mu.Lock()
	// Asked again under the engine's lock: a tab waking now waits for it
	// (Session.start), and starts the next Chrome.
	if engine.runCtx != runCtx || engine.root == nil || !idle() {
		engine.mu.Unlock()
		return engine.runCtx != runCtx
	}
	pages := engine.pages()
	for _, page := range pages {
		if !page.sleep() { // starting or waking: in use after all
			engine.mu.Unlock()
			for _, slept := range pages {
				slept.unsleep()
			}
			engine.touch()
			return false
		}
	}
	platform.Devf("browser", "closing Chrome after %s with no tab in use: %d tabs sleep", timeout, len(pages))
	engine.stopLocked()
	engine.mu.Unlock()
	// A tab shown while Chrome closed wakes now.
	for _, page := range pages {
		if page.wanted() {
			page.wake()
		}
	}
	return true
}

// wanted says whether someone looks at the page: its tab on screen, or a phone.
func (browser *Page) wanted() bool {
	browser.mu.Lock()
	defer browser.mu.Unlock()
	return browser.Life.Err() == nil && (browser.visible || len(browser.phones) > 0)
}

// sleep marks the page asleep before its Chrome closes: what uses it next
// waits for wake to start it again. It is false while the page starts.
func (browser *Page) sleep() bool {
	browser.mu.Lock()
	defer browser.mu.Unlock()
	if browser.Life.Err() != nil || browser.asleep {
		return true
	}
	if browser.waking || browser.Ctx == nil || !closed(browser.ready) {
		return false
	}
	browser.asleep = true
	browser.ready = make(chan struct{})
	browser.awake, browser.Ctx = browser.Ctx, nil
	return true
}

// unsleep takes back a sleep whose Chrome did not close after all.
func (browser *Page) unsleep() {
	browser.mu.Lock()
	defer browser.mu.Unlock()
	if browser.asleep && browser.awake != nil {
		browser.asleep = false
		browser.Ctx = browser.awake
		close(browser.ready)
	}
}

// wake starts a sleeping page again, in a new Chrome, at its address. Its
// tab shows its last frame, and that it is waking, until the page is back.
func (browser *Page) wake() {
	browser.mu.Lock()
	if !browser.asleep || browser.Life.Err() != nil {
		browser.mu.Unlock()
		return
	}
	browser.asleep, browser.waking = false, true
	if closed(browser.ready) { // a wake that failed closed it
		browser.ready = make(chan struct{})
	}
	browser.mu.Unlock()
	platform.Devf("browser", "waking tab %s", browser.Snapshot().ID)
	browser.change(func(info *Info) { info.Waking, info.Error = true, "" })
	go browser.launch(false)
}

// showing says whether the page is awake in Chrome's tab id.
func (browser *Page) showing(id target.ID) bool {
	ctx := browser.context()
	return ctx != nil && chromedp.FromContext(ctx).Target != nil && chromedp.FromContext(ctx).Target.TargetID == id
}

func (browser *Page) isAsleep() bool {
	browser.mu.Lock()
	defer browser.mu.Unlock()
	return browser.asleep
}

func closed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
