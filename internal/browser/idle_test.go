// SPDX-License-Identifier: MPL-2.0

package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// A tab shown keeps Chrome open; a hidden one sleeps after IdleTimeout,
// with its address, and wakes at the next use.
func TestIdleSleepAndWake(t *testing.T) {
	path := ""
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if found, err := exec.LookPath(name); err == nil {
			path = found
			break
		}
	}
	if path == "" {
		t.Skip("no Chromium to run the page in")
	}
	t.Setenv("ONELOOP_CHROMIUM", path)
	t.Setenv("ONELOOP_CHROMIUM_NO_SANDBOX", "1")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<title>" + strings.TrimPrefix(r.URL.Path, "/") + "</title>"))
	}))
	defer site.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine := NewBrowserEngine(ctx)
	engine.Profile = filepath.Join(t.TempDir(), "profile")
	engine.IdleTimeout = 400 * time.Millisecond
	defer engine.WaitClosed()
	defer engine.Cancel()
	page := NewBrowserPage(NewBrowserSession(engine), Info{URL: site.URL + "/first"})
	defer page.Close()
	page.SetVisible(true)
	page.Start()
	if err := page.Run(ctx, chromedp.Navigate(site.URL+"/second")); err != nil {
		t.Skipf("%s does not start here: %v", path, err)
	}
	time.Sleep(3 * engine.IdleTimeout)
	if !engine.running() || page.isAsleep() {
		t.Fatal("Chrome closed while its tab was shown")
	}
	if runtime.GOOS == "linux" && chromeProcesses(engine.Profile) == 0 {
		t.Fatal("no Chrome process found for the profile while it runs")
	}

	var wokeMu sync.Mutex
	woke := false
	page.OnChange = func(info Info) {
		wokeMu.Lock()
		woke = woke || info.Waking
		wokeMu.Unlock()
	}
	var closedTab atomic.Bool
	page.OnClosed = func() { closedTab.Store(true) } // the desktop removes the tab
	page.SetVisible(false)
	deadline := time.Now().Add(10 * time.Second)
	for engine.running() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if engine.running() || !page.isAsleep() {
		t.Fatal("Chrome stayed open with its only tab hidden and unused")
	}
	if closedTab.Load() {
		t.Fatal("the sleeping tab was reported closed: the desktop would remove it")
	}
	if runtime.GOOS == "linux" {
		if left := chromeProcesses(engine.Profile); left != 0 {
			t.Fatalf("%d Chrome processes left after it closed", left)
		}
	}
	if got := page.Snapshot().URL; got != site.URL+"/second" {
		t.Fatalf("asleep, the tab is at %q, want %q", got, site.URL+"/second")
	}

	// A tool's next action wakes it, at the address it had.
	var location string
	if err := page.Run(ctx, chromedp.Location(&location)); err != nil {
		t.Fatalf("Run on a sleeping tab: %v", err)
	}
	if location != site.URL+"/second" || page.isAsleep() || !engine.running() {
		t.Fatalf("woke at %q (asleep %v, running %v), want %q", location, page.isAsleep(), engine.running(), site.URL+"/second")
	}
	if info := page.Snapshot(); info.Waking || info.Error != "" {
		t.Fatalf("after waking: %+v", info)
	}
	wokeMu.Lock()
	sawWaking := woke
	wokeMu.Unlock()
	if !sawWaking {
		t.Fatal("the tab never said it was waking")
	}
	raw, err := page.Evaluate(ctx, "document.title")
	if err != nil {
		t.Fatal(err)
	}
	var title string
	if json.Unmarshal(raw, &title); title != "second" {
		t.Fatalf("title %q after waking, want second", title)
	}
}

// Without IdleTimeout, Chrome stays open with its tabs hidden.
func TestNoIdleTimeoutKeepsChrome(t *testing.T) {
	engine := NewBrowserEngine(context.Background())
	defer engine.Cancel()
	engine.mu.Lock()
	engine.root = engine.runCtx
	engine.mu.Unlock()
	if engine.sleepIfIdle(engine.runCtx, time.Hour) {
		t.Fatal("slept although used just now")
	}
}

// chromeProcesses counts the processes started with the profile.
func chromeProcesses(profile string) int {
	entries, _ := os.ReadDir("/proc")
	count := 0
	for _, entry := range entries {
		cmdline, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err == nil && strings.Contains(string(cmdline), profile) {
			count++
		}
	}
	return count
}
