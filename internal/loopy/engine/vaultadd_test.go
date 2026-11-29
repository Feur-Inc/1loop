// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"strings"
	"testing"

	"1loop/internal/loopy"
)

// loopy_vault_add shows a form in the chat; with no vault yet, it makes
// one with the master password typed there; what is typed is saved and
// never reaches the model.
func TestVaultAddMakesTheEntryInTheChat(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	running(e, "")
	got := make(chan string, 1)
	go func() {
		out, err := use(t, e, "loopy_vault_add", m{"name": "Kopilote", "site": "https://kopilote.app/#/login", "kind": "signin", "why": "Pour ton planning de conduite."})
		if err != nil {
			got <- "error: " + err.Error()
			return
		}
		got <- out.Text
	}()
	card := waitingCard(t, e)
	if card.Card.Kind != "vault" || len(card.Card.Fields) != 3 || card.Card.Fields[0].Label != "master" || !strings.Contains(card.Card.Subtitle, "kopilote.app") {
		t.Fatalf("%+v", card.Card)
	}
	// Empty fields are refused, and the form stays open with what was typed.
	for _, values := range []map[string]string{{"user": "eleve", "password": "x"}, {"master": testMaster, "user": "eleve"}} {
		if err := e.Answer(loopy.Answer{Message: card.ID, Answer: "Save", Values: values}); err == nil || !strings.Contains(err.Error(), "first") {
			t.Errorf("%v saved: %v", values, err)
		}
	}
	if e.safe.State() != "none" {
		t.Error("the vault was made from a form that was not filled")
	}
	if err := e.Answer(loopy.Answer{Message: card.ID, Answer: "Save", Values: map[string]string{"master": testMaster, "user": "eleve", "password": "tres-secret-42"}}); err != nil {
		t.Fatal(err)
	}
	text := <-got
	if !strings.Contains(text, `"Kopilote"`) || strings.Contains(text, "tres-secret") || strings.Contains(text, "eleve") {
		t.Errorf("the model got: %s", text)
	}
	entry, err := e.safe.named("kopilote")
	if err != nil || entry.Site != "kopilote.app" || entry.Values["password"] != "tres-secret-42" {
		t.Errorf("%+v %v", entry, err)
	}
}

// An AutoLink finds its entry by its site when the name differs: the user
// saved "kopilot" for kopilote.app, the AutoLink says "Kopilote".
func TestLinkFindsItsEntryBySite(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	e.CreateVault(testMaster)
	e.SaveSecret(loopy.VaultEntry{Kind: "signin", Site: "kopilote.app", Name: "kopilot"}, map[string]string{"user": "u", "password": "p"})
	entry, err := e.safe.forLink("Kopilote", []string{"kopilote.app"})
	if err != nil || entry.Name != "kopilot" {
		t.Errorf("%+v %v", entry, err)
	}
	if _, err := e.safe.forLink("Kopilote", []string{"autre.example"}); err == nil {
		t.Error("an entry of another site answered")
	}
}

// The vault form opens a locked vault to save an entry: "Save, and keep it
// open here" also keeps it open on this machine, as the unlock card does.
func TestVaultAddCanKeepTheVaultOpen(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	running(e, "")
	if err := e.CreateVault(testMaster); err != nil {
		t.Fatal(err)
	}
	e.LockVault()
	got := make(chan string, 1)
	go func() {
		out, err := use(t, e, "loopy_vault_add", m{"name": "Kopilote", "site": "kopilote.app", "kind": "signin"})
		if err != nil {
			got <- "error: " + err.Error()
			return
		}
		got <- out.Text
	}()
	card := waitingCard(t, e)
	if card.Card.Kind != "vault" || len(card.Card.Actions) != 3 || card.Card.Actions[1] != saveStay {
		t.Fatalf("%+v", card.Card)
	}
	if err := e.Answer(loopy.Answer{Message: card.ID, Answer: saveStay, Values: map[string]string{"master": testMaster, "user": "eleve", "password": "p"}}); err != nil {
		t.Fatal(err)
	}
	if text := <-got; !strings.Contains(text, `"Kopilote"`) {
		t.Fatalf("the model got: %s", text)
	}
	if e.safe.State() != "unlocked" || !e.safe.Stays() {
		t.Errorf("state %s, stays %v", e.safe.State(), e.safe.Stays())
	}
}
