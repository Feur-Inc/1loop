// SPDX-License-Identifier: MPL-2.0

package ui

// The models of the picker: what each connection lists, and a connection
// asked again when its list could not be read.

import (
	"errors"
	"fmt"
	"net"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/platform"
)

// modelListing is a connection's models, or why there are none.
type modelListing struct {
	choices []agent.ModelChoice
	problem string
}

// listModels asks a connection for its models. It may take seconds: never on
// the UI thread.
func (ui *desktopUI) listModels(conn agent.Connection, key string) modelListing {
	choices, err := ui.backend.ConnectionModels(ui.ctx, conn, key)
	var timeout net.Error
	if conn.Provider == "openai" && errors.As(err, &timeout) && timeout.Timeout() && ui.ctx.Err() == nil {
		choices, err = ui.backend.ConnectionModels(ui.ctx, conn, key)
	}
	ui.prices.Learn(agent.ListedPrices(choices)) // what the catalog says its models cost
	if err == nil {
		agent.SortModels(choices)
		return modelListing{choices: choices}
	}
	platform.Devf("ui", "models of %q unavailable: %v", conn.Name, err)
	problem := "Models unavailable"
	if agent.CLIHarness(conn.Provider) {
		problem = agent.FirstLine(err.Error())
	} else if conn.Provider == "vllm" {
		problem = "Unavailable"
	} else if errors.As(err, &timeout) && timeout.Timeout() {
		problem = "Network timeout"
	}
	return modelListing{problem: problem}
}

// showModelLists fills the picker with what the connections listed, and
// selects previous' model in it.
func (ui *desktopUI) showModelLists(connections []agent.Connection, previous agent.Config) {
	ui.selectListed(ui.fillModels(connections, previous), previous)
	ui.shareModels()
}

// shareModels gives the models ui's picker lists to the other panes and
// windows (adoptModels).
func (ui *desktopUI) shareModels() {
	for _, view := range ui.allPanes() {
		if view != ui {
			view.adoptModels(ui)
		}
	}
}

// fillModels lists the connections' models in the picker, and gives the
// label of previous' model among them.
func (ui *desktopUI) fillModels(connections []agent.Connection, previous agent.Config) (selected string) {
	ui.choices = map[string]agent.ModelChoice{}
	ui.model.Details = map[string]string{}
	ui.modelUnavailable = map[string]string{}
	var options []string
	for _, conn := range connections {
		listing := ui.modelLists[conn.ID]
		if !conn.Enabled {
			continue
		}
		if listing.problem != "" {
			ui.modelUnavailable[conn.ID] = listing.problem
			continue
		}
		for _, choice := range listing.choices {
			if !choice.Connection.Includes(choice.ID) {
				continue
			}
			name := choice.Name
			if runes := []rune(name); len(runes) > 38 {
				name = string(runes[:38]) + "…"
			}
			label := name + " · " + choice.Connection.Name
			if _, exists := ui.choices[label]; exists {
				label += fmt.Sprintf(" · %d", len(options)+1)
			}
			options = append(options, label)
			ui.choices[label] = choice
			ui.model.Details[label] = choice.Connection.Name + " · " + choice.ID
			if choice.Connection.Provider == "claudecode" {
				ui.model.Details[label] = "Runs in Claude Code's own harness · " + choice.ID
				if choice.Account != "" {
					ui.model.Details[label] = "Claude Code · " + choice.Account + " · " + choice.ID
				}
			}
			if choice.Connection.Provider == "antigravity" {
				ui.model.Details[label] = "Runs in Antigravity's own harness · " + choice.ID
			}
			if choice.Connection.ID == previous.ConnectionID && choice.ID == previous.Model {
				selected = label
			}
		}
	}
	ui.model.Options = options
	ui.remote.settingsChanged()
	return selected
}

// selectListed selects the model at label, or what stands for it when it is
// not listed.
func (ui *desktopUI) selectListed(selected string, previous agent.Config) {
	ui.model.Enable()
	if len(ui.model.Options) == 0 {
		ui.cfg.Model = ""
		ui.model.placeholder = "No model available"
		if conn, ok := ui.keyNeededConnection(); ok {
			ui.model.placeholder = conn.Name + " needs its API key again"
		}
		ui.model.refresh()
		return
	}
	if selected == "" {
		if ui.current != nil && previous.Model != "" {
			// Keep the open chat's saved model instead of overwriting it
			// with options[0] when its provider catalog missed or failed.
			ui.displayMissingChatModel(previous.Model)
			ui.send.Enable()
			ui.refreshContextUsage()
			return
		}
		selected = ui.model.Options[0]
	}
	ui.model.SetSelected(selected)
	ui.send.Enable()
	ui.refreshContextUsage()
}

// retryModels asks one connection again for its models, after its list could
// not be read. The other connections' models stay, and can be used meanwhile.
func (ui *desktopUI) retryModels(conn agent.Connection) {
	if ui.modelsLoading || ui.modelRetries[conn.ID] {
		return
	}
	if ui.modelRetries == nil {
		ui.modelRetries = map[string]bool{}
	}
	ui.modelRetries[conn.ID] = true
	generation, key := ui.modelLoad, ui.keys[conn.ID]
	go func() {
		listing := ui.listModels(conn, key)
		fyne.Do(func() {
			delete(ui.modelRetries, conn.ID)
			if ui.ctx.Err() != nil {
				return
			}
			if listing.problem == "" {
				// What kept its models from being read often did the same to
				// its limits: that error is not kept for its minute.
				ui.staleAccountLimits(conn.ID)
			}
			// Every connection was read again meanwhile: that is newer.
			if generation == ui.modelLoad {
				ui.modelLists[conn.ID] = listing
				if listing.problem != "" {
					ui.modelUnavailable[conn.ID] = listing.problem
					ui.remote.settingsChanged()
				} else if ui.server != nil { // the window moved to a server: its model stays shown
					ui.fillModels(ui.connectionsList, ui.localCfg)
					ui.shareModels()
				} else {
					ui.showModelLists(ui.connectionsList, ui.cfg)
				}
			}
			for _, view := range ui.allPanes() {
				if view.modelMenuListed != nil {
					view.modelMenuListed(conn.ID)
				}
			}
		})
	}()
}
