// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// A flagged request shows its card: the choices when the turn ended, the
// model that took over when there is one.
func TestFlagCard(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	chat.Config = agent.Config{Provider: "claudecode", ConnectionID: "claude", Model: "opus"}
	ui.cfg = chat.Config
	card := func(item agent.ChatItem) (shown []string, view fyne.CanvasObject) {
		fyne.DoAndWait(func() {
			chat.Items = append(chat.Items, item)
			view = ui.flagCard(chat, len(chat.Items)-1)
			shown = texts(view)
		})
		return shown, view
	}
	flag := agent.ModelFlag{Model: "claude-opus-5-6", Category: "frontier_llm"}
	paused, view := card(agent.FailureItem(&agent.FlaggedError{Flag: flag, Text: "flagged"}))
	for _, want := range []string{"Session paused", "Edit prompt and retry", "Switch to Opus 5.5", "Details: frontier AI development safeguards"} {
		if !slices.Contains(paused, want) {
			t.Errorf("no %q in %q", want, paused)
		}
	}
	// Narrow, the buttons go one under the other: none leaves the card.
	fyne.DoAndWait(func() {
		view.Resize(fyne.NewSize(900, 200))
		wide := view.MinSize().Height
		view.Resize(fyne.NewSize(260, 400))
		if narrow := view.MinSize().Height; narrow <= wide {
			t.Errorf("%v high at 260, %v at 900", narrow, wide)
		}
	})

	flag.Fallback = "claude-opus-5-5"
	switched, _ := card(agent.ChatItem{Kind: "note", Text: flag.Notice(), Flag: &flag})
	if !slices.Contains(switched, "Switched to Opus 5.5") || slices.Contains(switched, "Edit prompt and retry") {
		t.Errorf("switched: %q", switched)
	}
	turn := ui.newTurn(chat, chat.Config)
	turn.handle(uiEvent{"model_flag", agent.ChatItem{Kind: "note", Text: flag.Notice(), Flag: &flag}})
	fyne.DoAndWait(func() {
		if chat.Config.Model != "claude-opus-5-5" || ui.cfg.Model != "claude-opus-5-5" || ui.model.row.text != "Opus 5.5" {
			t.Errorf("the chat has %q, the window %q, the picker says %q", chat.Config.Model, ui.cfg.Model, ui.model.row.text)
		}
	})
}

// On a server, the model offered is the one asked for, with the chat's own
// account, or none.
func TestServerModelForAFlag(t *testing.T) {
	model := func(account, id, name string) remoteapi.Model {
		return remoteapi.Model{ID: id, Name: name, Label: name + " · " + account, Account: account}
	}
	remote := &remoteDesktop{accounts: []remoteapi.Account{{ID: "claude", Provider: "claudecode"}, {ID: "api", Provider: "anthropic"}}}
	remote.models = []remoteapi.Model{
		model("api", "claude-opus-5-5", "Claude Opus 5.5"),
		model("claude", "default", "Opus 5 · Claude Code"),
		model("claude", "opus", "Opus 5.6 · Claude Code"),
		model("claude", "claude-opus-5-5", "Opus 5.5 · Claude Code"),
	}
	chat := &conversation{server: remote, serverID: "c"}
	chat.Config.Model = "Opus 5.6 · Claude Code · claude" // as last heard: the chat has just opened
	for id, want := range map[string]string{
		"claude-opus-5":   "", // neither 5.6, whose name starts the same, nor the default
		"claude-opus-5-5": "Opus 5.5 · Claude Code · claude",
		"claude-opus-5-6": "Opus 5.6 · Claude Code · claude",
	} {
		if got := remote.serverModel(chat, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	chat.Config.Model = "claude-sonnet-5" // in no list: the one Claude Code account
	if got := remote.serverModel(chat, "claude-opus-5-5"); got != "Opus 5.5 · Claude Code · claude" {
		t.Errorf("unlisted: %q", got)
	}
	remote.accounts = append(remote.accounts, remoteapi.Account{ID: "other", Provider: "claudecode"})
	if got := remote.serverModel(chat, "claude-opus-5-5"); got != "" {
		t.Errorf("two accounts it could be: %q", got)
	}
}

// Once another model answered, the card still leads to that answer.
func TestFlagCardKeepsTheVersions(t *testing.T) {
	ui, chat := perfWindow(t, 4)
	fyne.DoAndWait(func() {
		flag := agent.ModelFlag{Model: "claude-opus-5-6"}
		at := userItemBefore(chat, len(chat.Items)-1)
		if at < 0 {
			t.Fatal("no message to answer")
		}
		chat.Items = append(chat.Items[:at+1], agent.FailureItem(&agent.FlaggedError{Flag: flag, Text: "flagged"}))
		asked := chat.Items[at]
		asked.ID = chat.forkMessage(at, true)
		chat.Items = append(chat.Items, asked, agent.ChatItem{Kind: "assistant", Text: "answered"})
		if !chat.selectVersion(chat.Items[at].ID+":reply", -1) {
			t.Fatal("no other version")
		}
		ui.reloadChat(chat)
		if shown := texts(ui.transcript); !slices.Contains(shown, "Session paused") || !slices.Contains(shown, "1 / 2") {
			t.Errorf("shown: %q", shown)
		}
	})
}
