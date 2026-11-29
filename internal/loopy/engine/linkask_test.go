// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"strings"
	"testing"

	"1loop/internal/loopy"
)

// A security question: the script asks the user in the chat (the model is
// not woken), keeps the answer in the vault entry, and the next time finds
// it there with no card; the model never reads it.
func TestLinkAsksAndKeepsTheAnswer(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	havePython(t, e)
	e.CreateVault(testMaster)
	e.SaveSecret(loopy.VaultEntry{Kind: "signin", Site: "ecole.example", Name: "École"}, map[string]string{"user": "eleve", "password": "S3crét-hunter"})
	code := `
import autolink
s = autolink.secret("École")
print("first", s.answer("Quel est votre mois de naissance ?", options=["janvier", "juillet"]))
print("again", s.answer("Quel est votre MOIS de naissance"))
print("plain", autolink.ask("Quelle classe ?", options=["2nde", "1ère"]))
`
	link := made(t, e, m{"code": code, "secrets": []string{"École"}, "sites": []string{"ecole.example"}}, linkAuto)
	running(e, "")
	go func() {
		answers(e, "choice", "juillet")
		answers(e, "choice", "1ère")
	}()
	got, err := use(t, e, "loopy_autolink_run", m{"id": link.ID, "seconds": 60})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Text, "juillet") || !strings.Contains(got.Text, "first ••••") || !strings.Contains(got.Text, "again ••••") || !strings.Contains(got.Text, "plain 1ère") {
		t.Errorf("the model read: %s", got.Text)
	}
	entry, _ := e.safe.named("École")
	if entry.Values[answerKey("Quel est votre mois de naissance ?")] != "juillet" {
		t.Errorf("the answer was not kept: %v", entry.Values)
	}
	asked := 0
	e.store.Lock()
	for _, message := range e.store.Messages {
		if message.Card != nil && message.Card.Kind == "choice" {
			asked++
		}
	}
	e.store.Unlock()
	if asked != 2 {
		t.Errorf("%d questions shown, want 2 (the kept answer is not asked again)", asked)
	}
}

// The card says how it works, however the script takes its browser.
func TestLinkKind(t *testing.T) {
	for code, want := range map[string]string{
		"import autolink\npage = autolink.browser.open('https://a.example')":        "a script that drives a browser",
		"from autolink import browser, secret\npage = browser.open('https://a.ex')": "a script that drives a browser",
		"import autolink, urllib.request\nurllib.request.urlopen('https://a.ex')":   "a script that asks the site directly",
	} {
		if got := linkKind(code); got != want {
			t.Errorf("%q: %s", code, got)
		}
	}
}
