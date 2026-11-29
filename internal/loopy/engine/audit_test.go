// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"strings"
	"testing"

	"1loop/internal/loopy"
)

// Quiet means quiet: words written after loopy_quiet are not shown, on the
// user's runs too ("Carte fermée…" after a summary's button).
func TestQuietRunsSayNothing(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func(m []heard) any {
		if m[len(m)-1].Role == "tool" {
			return "Carte fermée. Les deux AutoLinks restent prêts."
		}
		return call{"loopy_quiet", map[string]any{"note": "nothing to add"}}
	})
	if _, err := e.Send("ferme la carte", nil); err != nil {
		t.Fatal(err)
	}
	until(t, "the run's end", func() bool { return e.idle() })
	for _, text := range said(e) {
		if strings.Contains(text, "Carte fermée") {
			t.Errorf("shown after loopy_quiet: %q", text)
		}
	}
}

// A "needs you" card no run waits on is closed when the user writes: they
// answered in the chat ("juillet" under EcoleDirecte's question).
func TestNeedsYouCardsCloseWhenTheUserWrites(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	card := e.add(loopy.Message{From: "loopy", Card: &loopy.Card{Kind: "needs_you", Title: "EcoleDirecte demande une confirmation", Actions: []string{"Je suis fait"}}})
	if _, err := e.Send("juillet", nil); err != nil {
		t.Fatal(err)
	}
	e.store.Lock()
	defer e.store.Unlock()
	for _, m := range e.store.Messages {
		if m.ID == card.ID && (m.Card.Waiting() || m.Card.Answer != answeredInChat) {
			t.Errorf("the card still waits: %+v", m.Card)
		}
	}
}

// The morning summary is given the AutoLinks as they are: one waiting for
// the user's yes says so; one removed is not there to be announced.
func TestSummaryKnowsTheAutoLinks(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	e.store.Lock()
	e.store.Links = append(e.store.Links, loopy.AutoLink{ID: "a", Name: "Kopilote leçons"}, loopy.AutoLink{ID: "b", Name: "Notes", Allowed: true})
	e.store.Unlock()
	got := e.gather(context.Background())
	if !strings.Contains(got, `AutoLink "Kopilote leçons" waits for their yes`) || strings.Contains(got, `"Notes"`) {
		t.Errorf("%s", got)
	}
}
