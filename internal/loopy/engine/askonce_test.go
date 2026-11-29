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
	for _, address := range []string{"https://www.ecoledirecte.com/login", "https://kopilote.app/#/login", "https://example.com/auth/verify?step=2", "https://id.example.com/u/2fa"} {
		if !signingIn(address, false, "send") {
			t.Errorf("%s is a sign-in step", address)
		}
	}
	if !signingIn("https://example.com/compte", true, "publish") {
		t.Error("a form with a password, to publish (\"Se connecter\"), is signing in")
	}
	// Only the path counts: a host, a query or a page past the sign-in is not one.
	for _, address := range []string{"https://www.ecoledirecte.com/E/4264/Messagerie", "https://auth.example.com/inbox", "https://mail.example.com/compose?next=/login", "https://shop.example.com/checkout?return=/auth/cb", "https://connect.garmin.com/modern/activities", "https://example.com/loginhelp/send", "https://mail.example.com/compose#login", "https://mail.example.com/compose#/login", "https://shop.example.com/checkout#auth", "https://example.com/#login"} {
		if signingIn(address, false, "send") {
			t.Errorf("%s is taken for signing in", address)
		}
	}
	// Sending from a form that asks the password again still asks.
	if signingIn("https://bank.example.com/transfer", true, "send") {
		t.Error("a send with a password field is taken for signing in")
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
