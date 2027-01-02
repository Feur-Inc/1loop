// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"encoding/json"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/platform"
)

// offerClaudeCode adds a Claude Code connection the first time 1loop finds
// Claude Code installed, with its current models; the user can edit or
// remove it like any other connection, and it is never added again.
func (ui *desktopUI) offerClaudeCode() {
	if ui.claudeOffered {
		return
	}
	for _, conn := range ui.connectionsList {
		if conn.Provider == "claudecode" {
			ui.claudeOffered = true
			return
		}
	}
	if _, err := agent.ClaudeExecutable(); err != nil {
		return
	}
	ui.claudeOffered = true
	id := core.Identifier()
	ui.connectionsList = append(ui.connectionsList, agent.Connection{ID: id, AuthProfile: id, Name: "Claude Code", Provider: "claudecode",
		Enabled: true, Models: []string{"opus", "sonnet", "fable", "haiku"}})
}

// claudeAccountText says which Claude account a Claude Code connection
// uses, and through which login.
func claudeAccountText(conn agent.Connection) string {
	login := "system Claude Code login"
	if conn.ClaudeLogin == agent.ClaudeOwnLogin {
		login = "own login"
	}
	if email := agent.ClaudeAccountOf(conn).Email; email != "" {
		return email + " · " + login
	}
	return "Not signed in · " + login
}

func (ui *desktopUI) initializeConnections() {
	if len(ui.connectionsList) > 0 || ui.cfg.Model != "" || ui.cfg.BaseURL != "" {
		defer ui.offerClaudeCode()
	}
	if ui.connectionsList == nil && (ui.cfg.Model != "" || ui.cfg.BaseURL != "") {
		id := core.Identifier()
		ui.connectionsList = []agent.Connection{{
			ID:        id,
			Name:      agent.ProviderName(ui.cfg.Provider),
			Provider:  ui.cfg.Provider,
			BaseURL:   ui.cfg.BaseURL,
			Enabled:   true,
			AllModels: true,
		}}
		ui.cfg.ConnectionID = id
		for _, chat := range ui.chats {
			found := ""
			for _, conn := range ui.connectionsList {
				if conn.Provider == chat.Config.Provider && conn.BaseURL == chat.Config.BaseURL {
					found = conn.ID
					break
				}
			}
			if found == "" {
				found = core.Identifier()
				ui.connectionsList = append(ui.connectionsList, agent.Connection{
					ID:        found,
					Name:      agent.ProviderName(chat.Config.Provider),
					Provider:  chat.Config.Provider,
					BaseURL:   chat.Config.BaseURL,
					Enabled:   true,
					AllModels: true,
				})
			}
			chat.Config.ConnectionID = found
		}
	}
	if ui.approvalMode == "" {
		ui.approvalMode = "approval"
	}
}

// choiceConfig is the configuration of a chat that goes on with choice after
// previous.
func choiceConfig(choice agent.ModelChoice, previous agent.Config) agent.Config {
	cfg := choice.Connection.Config(previous.Workspace)
	cfg.MachineID = previous.MachineID // the project stays on its SSH machine
	cfg.Model = choice.ID
	cfg.DefaultPreset = choice.IsDefaultPreset()
	cfg.ReasoningMode = choice.ReasoningMode
	cfg.Effort = nearestModelEffort(choice, previous.Effort)
	cfg.ServiceTier = agent.TierFor(choice, previous.ServiceTier)
	options := choice.Connection.ModelOptions[choice.ID]
	cfg.Routing = agent.MergeOptions(cfg.Routing, options.Provider)
	cfg.Parameters = agent.MergeOptions(cfg.Parameters, options.Parameters)
	cfg.InheritSession(previous)   // the chat keeps its Claude Code session across model changes
	cfg.RanWith = previous.RanWith // its next turn knows the model changed
	if cfg.RanWith == nil && previous.Provider != "" && previous.Model != "" {
		identity := agent.IdentityOf(previous)
		cfg.RanWith = &identity
	}
	return cfg
}

func (ui *desktopUI) selectModel(choice agent.ModelChoice) {
	previous := ui.cfg
	// The catalog, loaded again at each start, selects the model already
	// chosen: nothing then changes in what is saved, and the whole state
	// file (megabytes of chats) need not be written again.
	before := savedConfigs(ui)
	platform.Devf("ui", "model %s (%s)", choice.ID, choice.Display())
	cfg := choiceConfig(choice, previous)
	ui.cfg = cfg
	display := choice.Display()
	if runes := []rune(display); len(runes) > 32 {
		display = string(runes[:32]) + "…"
	}
	ui.model.row.SetText(display)
	if ui.current != nil {
		ui.current.Config = cfg
	}
	ui.showModelTrailing(choice, cfg)
	ui.updateApprovalControl() // Auto mode exists only with Claude Code
	if ui.model.relayout != nil {
		ui.model.relayout()
	}
	ui.updateHeader()
	if savedConfigs(ui) != before {
		ui.save()
	}
	ui.remote.settingsChanged()
	ui.remote.metaChanged(ui.current)
}

// savedConfigs is the window's and the open chat's settings as the state
// file holds them.
func savedConfigs(ui *desktopUI) string {
	global, _ := json.Marshal(ui.cfg)
	if ui.current == nil {
		return string(global)
	}
	chat, _ := json.Marshal(ui.current.Config)
	return string(global) + "\n" + string(chat)
}

// showChatModel puts the open chat's model in the picker, from the catalog
// already loaded; it fetches the catalog only when none is loaded yet.
// Unlike selectModel (a user choice), opening a chat never mutates RanWith,
// triggers ui.save, or overwrites the chat's model on a catalog miss.
func (ui *desktopUI) showChatModel() {
	if ui.server != nil { // the server names it (remote_desktop.go)
		return
	}
	for label, choice := range ui.choices {
		if choice.Connection.ID == ui.cfg.ConnectionID && choice.ID == ui.cfg.Model {
			ui.model.Selected = label
			display := choice.Display()
			if runes := []rune(display); len(runes) > 32 {
				display = string(runes[:32]) + "…"
			}
			ui.model.row.SetText(display)
			ui.showModelTrailing(choice, ui.cfg)
			ui.updateApprovalControl()
			if ui.model.relayout != nil {
				ui.model.relayout()
			}
			return
		}
	}
	if ui.cfg.Model != "" && len(ui.choices) > 0 {
		ui.displayMissingChatModel(ui.cfg.Model)
		return
	}
	if !ui.modelsLoading {
		ui.refreshModels()
	}
}

func (ui *desktopUI) displayMissingChatModel(model string) {
	ui.model.Selected = ""
	display := model
	if runes := []rune(display); len(runes) > 32 {
		display = string(runes[:32]) + "…"
	}
	ui.model.row.SetText(display)
	ui.updateApprovalControl()
	if ui.model.relayout != nil {
		ui.model.relayout()
	}
}

func (ui *desktopUI) resolveModel(cfg agent.Config) agent.Config {
	for _, conn := range ui.connectionsList {
		if conn.ID == cfg.ConnectionID {
			return agent.ResolveDefault(cfg, conn, ui.choices)
		}
	}
	return cfg
}
