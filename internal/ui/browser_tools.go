// SPDX-License-Identifier: MPL-2.0

package ui

// Browser Use on the desktop: the model's browser tools act on the chat's
// tabs in the side panel, behind the tab the user has on show: a tab the
// model opens joins the strip, and the user looks at it when they want to.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"1loop/internal/agent"
	"1loop/internal/browser"
)

// Resolve tabs on the UI thread, but run Chromium work off that thread.
// The returned handler captures one conversation, never the currently open chat.
func (ui *desktopUI) browserTools(chat *conversation) agent.PanelToolHandler {
	return func(ctx context.Context, name string, raw json.RawMessage) (agent.PanelToolResult, error) {
		var args agent.BrowserToolArgs
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&args); err != nil {
			return agent.PanelToolResult{}, err
		}
		var page *browser.Page
		var infos []browser.Info
		var problem error
		ui.onUI(ctx, func() {
			panel := ui.panel
			state := panel.stateOf(chat)
			tabs, active := state.tabs, state.active
			if chat == panel.owner {
				tabs, active = panel.tabs, panel.active
			}
			at := -1
			for i, tab := range tabs {
				if tab.browser == nil {
					continue
				}
				infos = append(infos, tab.browser.Snapshot())
				if tab.browser.Snapshot().ID == args.TabID && args.TabID != "" {
					at = i
				}
			}
			if args.TabID == "" {
				shown := active
				if shown >= 0 && shown < len(tabs) && browserID(tabs[shown]) != "" && browserID(tabs[shown]) == state.overBrowser {
					shown = -1 // the model works on another tab, behind this one
				}
				at = toolTab(tabs, shown, state.lastBrowser, browserID)
			}
			update := func() {
				if active < 0 && len(tabs) > 0 {
					active = len(tabs) - 1 // the panel had no tab
				}
				state.tabs, state.active = tabs, active
				if chat == panel.owner {
					state.open = panel.target > 0
					panel.tabs, panel.active = tabs, active
					panel.render()
				}
				chat.Panel = state.saved()
				ui.save()
			}
			// use makes a tab the model's, without showing it.
			use := func(tab panelTab) {
				page = tab.browser
				state.lastBrowser, state.overBrowser = page.Snapshot().ID, ""
				if active >= 0 && active < len(tabs) {
					if id := browserID(tabs[active]); id != state.lastBrowser {
						state.overBrowser = id
					}
				}
			}
			if name == "browser_tabs" {
				switch args.Action {
				case "list":
					return
				case "open":
					url, err := browser.URL(args.URL)
					if err != nil {
						problem = err
						return
					}
					tab := panel.browserTab(chat, browser.Info{URL: url, Adaptive: true}, tabs)
					tabs = append(tabs, tab)
					use(tab)
					update()
					return
				case "close":
					if at < 0 {
						problem = fmt.Errorf("No browser tab with this ID in this chat")
						return
					}
					tabs[at].dispose()
					tabs = append(tabs[:at], tabs[at+1:]...)
					active = activeAfterClose(active, at, len(tabs))
					update()
					return
				case "select":
					if at < 0 {
						problem = fmt.Errorf("No browser tab with this ID in this chat")
						return
					}
					use(tabs[at])
					return
				default:
					problem = fmt.Errorf("Unknown browser tab action")
					return
				}
			}
			if at < 0 {
				problem = fmt.Errorf("No browser tab in this chat; open one with browser_tabs first")
				return
			}
			page = tabs[at].browser
			state.lastBrowser = page.Snapshot().ID
		})
		if ctx.Err() != nil {
			return agent.PanelToolResult{}, ctx.Err()
		}
		if problem != nil {
			return agent.PanelToolResult{}, problem
		}
		encode := func(v any) string { data, _ := json.Marshal(v); return string(data) }
		if name == "browser_tabs" {
			if args.Action == "list" {
				return agent.PanelToolResult{Text: encode(map[string]any{"tabs": infos})}, nil
			}
			if args.Action == "close" {
				return agent.PanelToolResult{Text: "Browser tab closed."}, nil
			}
			if err := page.Run(ctx); err != nil {
				return agent.PanelToolResult{}, err
			}
			return agent.PanelToolResult{Text: encode(page.Snapshot())}, nil
		}
		return agent.ExecuteBrowserTool(ctx, page, name, args)
	}
}
