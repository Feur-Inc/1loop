// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"testing"

	"1loop/internal/loopy"
)

// A step of signing in is not "sent in your name": a sign-in page (a
// security question over it) or a form with a password. A page past it is
// not one: sending a message there still asks.
func TestSignInStepsAreNotSending(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	if !e.signingIn("https://www.ecoledirecte.com/login", false) || !e.signingIn("https://example.com/compte", true) {
		t.Error("a sign-in page, or a password form, is not taken for signing in")
	}
	if e.signingIn("https://www.ecoledirecte.com/E/4264/Messagerie", false) {
		t.Error("a page past the sign-in is taken for signing in")
	}
}

// "Unlock, and keep it open here" opens the vault and keeps it open on
// this machine: no master password again at the next start.
func TestUnlockAndStay(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	if err := e.CreateVault(testMaster); err != nil {
		t.Fatal(err)
	}
	e.LockVault()
	done := make(chan error, 1)
	go func() { done <- e.openVaultFor(context.Background(), "to test") }()
	card := waitingCard(t, e)
	if card.Card.Kind != "unlock" || card.Card.Actions[1] != unlockStay {
		t.Fatalf("%+v", card.Card)
	}
	if err := e.Answer(loopy.Answer{Message: card.ID, Answer: unlockStay, Values: map[string]string{"master": testMaster}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if e.safe.State() != "unlocked" || !e.safe.Stays() {
		t.Errorf("state %s, stays %v", e.safe.State(), e.safe.Stays())
	}
}
