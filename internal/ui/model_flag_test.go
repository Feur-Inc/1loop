// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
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
