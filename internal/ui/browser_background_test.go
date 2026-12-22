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
		{1, "browser_read", map[string]string{"action": "screenshot"}, "other"}, // the model's, not the one on show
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
