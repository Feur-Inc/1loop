// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"encoding/json"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"

	"1loop/internal/browser"
)

// The model's browser works behind the tab the user looks at: neither
// opening, selecting nor using a page changes the tab on show, nor opens a
// panel the user closed (a call with an empty ID still reaches its tab).
func TestBrowserToolsKeepTheShownTab(t *testing.T) {
	ui := sidebarUI(t)
	ctx := context.Background()
	chat := ui.chats[0]
	session := browser.NewBrowserSession(browser.NewBrowserEngine(ctx))
	page := func(id string) panelTab {
		page := browser.NewBrowserPage(session, browser.Info{ID: id})
		page.Close() // no Chrome: the tabs only, each call then says it is closed
		return panelTab{kind: "browser", title: "Browser", content: container.NewVBox(), browser: page}
	}
	call := func(name string, args map[string]string) {
		raw, _ := json.Marshal(args)
		_, _ = ui.browserTools(chat)(ctx, name, raw)
	}
	fyne.DoAndWait(func() {
		ui.panel = &toolPanel{ui: ui}
		ui.panel.owner = chat
		ui.panel.tabs = []panelTab{{kind: "todo", content: container.NewVBox()}, page("mine"), page("other")}
		ui.panel.active = 0
	})
	state := ui.panel.stateOf(chat)
	for _, step := range []struct {
		shown int
		name  string
		args  map[string]string
		last  string
	}{
		{0, "browser_tabs", map[string]string{"action": "select", "tab_id": "other"}, "other"},
		{0, "browser_interact", map[string]string{"action": "click", "tab_id": "mine", "selector": "a"}, "mine"},
		{0, "browser_read", map[string]string{"action": "screenshot", "tab_id": "other"}, "other"},
		{1, "browser_tabs", map[string]string{"action": "select", "tab_id": "other"}, "other"},
		{1, "browser_read", map[string]string{"action": "screenshot"}, "other"},                    // the model's, not the one on show
		{2, "browser_read", map[string]string{"action": "screenshot"}, "other"},                    // now on show
		{1, "browser_read", map[string]string{"action": "screenshot"}, "mine"},                     // the user came back to this one since
		{1, "browser_read", map[string]string{"action": "screenshot", "tab_id": "other"}, "other"}, // named, not selected first
		{1, "browser_interact", map[string]string{"action": "click", "selector": "a"}, "other"},
	} {
		ui.panel.active = step.shown
		call(step.name, step.args)
		if ui.panel.active != step.shown || ui.panel.target != 0 {
			t.Errorf("%s %v: tab %d is on show, not %d (panel %v)", step.name, step.args, ui.panel.active, step.shown, ui.panel.target)
		}
		if state.lastBrowser != step.last {
			t.Errorf("%s %v used %q, not %q", step.name, step.args, state.lastBrowser, step.last)
		}
	}
}

// Loopy has no tab strip: its browser pane and the page its tools read are
// the tab it used last, not the first one opened.
func TestLoopyPageFollowsItsTools(t *testing.T) {
	ui := sidebarUI(t)
	chat := ui.chats[0]
	ui.loopyHome.chat = chat
	ui.panel = &toolPanel{ui: ui, active: -1}
	session := browser.NewBrowserSession(browser.NewBrowserEngine(context.Background()))
	state := ui.panel.stateOf(chat)
	for _, id := range []string{"script", "first", "second"} {
		page := browser.NewBrowserPage(session, browser.Info{ID: id})
		page.Close()
		state.tabs = append(state.tabs, panelTab{kind: "browser", content: container.NewVBox(), browser: page})
	}
	state.active = 0
	for _, step := range []struct{ name, action, tab string }{{"browser_tabs", "select", "second"}, {"browser_read", "screenshot", "first"}, {"browser_tabs", "close", "first"}} {
		raw, _ := json.Marshal(map[string]string{"action": step.action, "tab_id": step.tab})
		_, _ = ui.browserTools(chat)(context.Background(), step.name, raw)
		want := step.tab
		if step.action == "close" {
			want = "script" // the tab on show
		}
		if page := ui.loopyPage(); page == nil || page.Snapshot().ID != want {
			t.Errorf("after %v, Loopy is on %v", step, page)
		}
	}
}
