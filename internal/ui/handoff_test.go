// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// The dialog says which account the chat leaves, which one it goes to, and
// who can write the summary, even when all of them run the same model.
func TestHandoffDialogNamesAccounts(t *testing.T) {
	ui := settingsUI(t)
	name := "Opus 5.6 · Claude Code"
	plan := agent.HandoffPlan{From: name, To: name, FromAccount: "Perso", ToAccount: "Work", FromLeft: "5h 4 % left", ToLeft: "5h 91 % left",
		AsIsNote: "Work reads it all.", Reason: "Perso writes the summary.",
		Summarizers: []agent.HandoffSummarizer{{ID: "previous", Name: name, Account: "Perso", Cached: true}, {ID: "next", Name: name, Account: "Work", Window: 200000},
			{ID: "twin", Name: name, Account: "Work", Problem: "Signed out."}},
		Levels:      []agent.HandoffLevel{{ID: agent.LevelEverything, Name: "Everything", Tokens: 1000}, {ID: agent.LevelNoOutputs, Name: "Without tool outputs", Tokens: 500}},
		Recommended: agent.HandoffChoice{Mode: "summary", Summarizer: "previous", Level: agent.LevelEverything}}
	var got *agent.HandoffChoice
	showHandoffDialog(ui.window, plan, func(choice agent.HandoffChoice) { got = &choice }, nil)
	dialog := ui.window.Canvas().Overlays().Top()
	var texts []string
	var rows []*tapRow
	var options []*questionOption
	for _, object := range test.LaidOutObjects(dialog) {
		switch object := object.(type) {
		case *canvas.Text:
			texts = append(texts, object.Text)
		case *tapRow:
			rows = append(rows, object)
		case *questionOption:
			options = append(options, object)
		}
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{"Continue on Work", "Opus 5.6 · Perso", "Opus 5.6 · Work", "Until now · 5h 4 % left", "From now on · 5h 91 % left", "Recommended"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q is not shown in:\n%s", want, all)
		}
	}
	if len(options) != 2 || !options[1].picked {
		t.Fatalf("the recommended choice is not picked: %d options", len(options))
	}
	// A click on a card's text picks the card.
	for i, want := range []int{0, 1} {
		at := fyne.CurrentApp().Driver().AbsolutePositionForObject(options[i])
		test.TapCanvas(ui.window.Canvas(), at.AddXY(120, options[i].Size().Height-14))
		if !options[want].picked || options[1-want].picked {
			t.Fatalf("a click on card %d does not pick it", i+1)
		}
	}
	written := slices.IndexFunc(rows, func(row *tapRow) bool { return row.text == "Opus 5.6 · Perso" })
	if written < 0 {
		t.Fatal("the list does not name who writes the summary")
	}
	rows[written].Tapped(&fyne.PointEvent{})
	menu := ui.window.Canvas().Overlays().Top().(*sheet)
	var offered []string
	for _, item := range menu.items {
		offered = append(offered, item.text+" | "+item.detail)
	}
	want := []string{"Opus 5.6 · Perso | Already has the conversation", "Opus 5.6 · Work | Has to read it first", "Opus 5.6 · Work (2) | Not available: Signed out."}
	if !slices.Equal(offered, want) {
		t.Errorf("offered %q", offered)
	}
	menu.items[1].Tapped(&fyne.PointEvent{})
	for _, row := range rows {
		if row.text == "Continue" {
			row.Tapped(&fyne.PointEvent{})
		}
	}
	if got == nil || got.Summarizer != "next" || got.Mode != "summary" || got.Target == nil {
		t.Errorf("chosen %+v", got)
	}
}

// Another account that stands for the previous one in the list does not make
// that one available.
func TestHandoffDialogPreviousAway(t *testing.T) {
	ui := settingsUI(t)
	plan := agent.HandoffPlan{From: "GPT", To: "GPT", FromAccount: "Perso", ToAccount: "Work",
		Summarizers: []agent.HandoffSummarizer{{ID: "model:third|m", Name: "GPT", Account: "Third", Window: 200000}, {ID: "next", Name: "GPT", Account: "Work", Window: 200000}},
		Levels:      []agent.HandoffLevel{{ID: agent.LevelEverything, Name: "Everything", Tokens: 1000}},
		Recommended: agent.HandoffChoice{Mode: "summary", Summarizer: "model:third|m", Level: agent.LevelEverything}}
	showHandoffDialog(ui.window, plan, func(agent.HandoffChoice) {}, nil)
	var texts []string
	for _, object := range test.LaidOutObjects(ui.window.Canvas().Overlays().Top()) {
		if text, ok := object.(*canvas.Text); ok {
			texts = append(texts, text.Text)
		}
	}
	if slices.Contains(texts, "Recommended") { // the plan gives no reason: nothing works
		t.Error("a choice is marked as recommended without a reason")
	}
	if !slices.Contains(texts, "Not available now") || slices.Contains(texts, "Has the conversation") {
		t.Errorf("shown: %q", texts)
	}
}
