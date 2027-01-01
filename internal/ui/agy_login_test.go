// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

// A server signs its connection in to Google with this computer's browser:
// the link, the code and the plan go back and forth until it is done.
func TestRemoteAgySignIn(t *testing.T) {
	saved := agyLoginPoll
	agyLoginPoll = time.Millisecond
	t.Cleanup(func() { agyLoginPoll = saved })
	var mu sync.Mutex
	var asked []string
	var login *connectionLogin
	remote := relayRemote(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/connections":
			row := serverConnection{Connection: agent.Connection{ID: "c1"}, Login: login}
			json.NewEncoder(w).Encode(map[string]any{"connections": []serverConnection{{Connection: agent.Connection{ID: "c0"}}, row}})
		case "POST /api/connections/c1/login":
			var body struct {
				Code   string
				Plan   int
				Cancel bool
			}
			json.NewDecoder(r.Body).Decode(&body)
			switch {
			case body.Cancel:
				asked, login = append(asked, "cancel"), nil
			case body.Code != "":
				asked, login = append(asked, body.Code), &connectionLogin{State: "pending", Plans: []string{"Pro", "Team"}}
			case body.Plan != 0:
				asked, login = append(asked, []string{"", "Pro", "Team"}[body.Plan]), &connectionLogin{State: "connected"}
			default:
				asked, login = append(asked, "begin"), &connectionLogin{State: "pending", URL: "https://accounts.google.com/x"}
			}
			w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	steps := make(chan agent.AgySignInStep, 4)
	signIn, err := remote.remoteAgySignIn("c1")(ctx, func(step agent.AgySignInStep) { steps <- step })
	if err != nil {
		t.Fatal(err)
	}
	if step := <-steps; step.URL != "https://accounts.google.com/x" {
		t.Fatalf("first step: %+v", step)
	}
	if err := signIn.submitCode("the-code"); err != nil {
		t.Fatal(err)
	}
	if step := <-steps; len(step.Plans) != 2 {
		t.Fatalf("second step: %+v", step)
	}
	if err := signIn.choosePlan(1); err != nil {
		t.Fatal(err)
	}
	if err := <-signIn.done; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(asked, " "); got != "cancel begin the-code Team" {
		t.Fatalf("asked the server: %s", got)
	}

	// Closed here: the server stops waiting for the code.
	closed, stop := context.WithCancel(ctx)
	signIn, err = remote.remoteAgySignIn("c1")(closed, func(step agent.AgySignInStep) { steps <- step })
	if err != nil {
		t.Fatal(err)
	}
	<-steps
	stop()
	<-signIn.done
	mu.Lock()
	defer mu.Unlock()
	if login != nil || asked[len(asked)-1] != "cancel" {
		t.Fatalf("still waiting after the window closed: %v", asked)
	}
}

// The Access card of a server's Antigravity connection: the server's own
// sign-in stays its own, a further connection signs in from here, and an
// older server is not asked to.
func TestAgySignInFields(t *testing.T) {
	ui := sidebarUI(t)
	ui.window = test.NewWindow(nil)
	t.Cleanup(ui.window.Close)
	const system = "Uses the server's agy. Run agy there once to sign in."
	own := agent.Connection{ID: "c2", Name: "Gemini 2", Provider: "antigravity", AgyLogin: agent.AgyOwnLogin}
	for _, example := range []struct {
		name           string
		row            serverConnection
		capable, other bool
		account, login string
	}{
		{"the server's sign-in", serverConnection{Connection: agent.Connection{ID: "c1", Provider: "antigravity"}}, true, true, "", ""},
		{"an account, not signed in", serverConnection{Connection: own, OwnLogin: true}, true, true, "Not signed in on the server.", "Sign in"},
		{"an account, signed in", serverConnection{Connection: own, OwnLogin: true, SignedIn: true, Email: "b@example.com"}, true, true, "b@example.com", "Change account"},
		{"a new one, the first", serverConnection{}, true, false, "", ""},
		{"a new one, the second", serverConnection{}, true, true, "Not signed in on the server.", "Sign in"},
		{"an older server", serverConnection{}, false, true, "", ""},
	} {
		remote := &remoteDesktop{parent: ui, ctx: context.Background(), agySignIn: example.capable, serverAgySystem: example.other}
		draft := example.row.Connection
		fields := remote.agySignInFields(&draft, example.row, widget.NewEntry(), func(string) {}, nil)
		if hasLabel(fields, system) != (example.login == "") {
			t.Errorf("%s: the server's own sign-in is said: %v", example.name, hasLabel(fields, system))
		}
		if example.login == "" {
			continue
		}
		button, _ := findButton(fields, fyne.Position{}, example.login)
		account, _ := findFlow(fields, fyne.Position{}, example.account)
		if button == nil || account == nil {
			t.Errorf("%s: no %q or no %q", example.name, example.login, example.account)
		}
	}
}
