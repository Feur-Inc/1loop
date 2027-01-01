// SPDX-License-Identifier: MPL-2.0

package ui

// A server's Antigravity connection with a Google account of its own: agy
// signs in there, and this computer only shows its page and sends the code
// back (server/mobile_agy.go).

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

// connectionLogin is a sign-in going on at the server.
type connectionLogin struct {
	State, URL, Problem string
	Plans               []string
}

// agyLoginPoll is how often the server is asked how its sign-in goes.
var agyLoginPoll = time.Second

// remoteAgySignIn has the server sign its connection id in.
func (remote *remoteDesktop) remoteAgySignIn(id string) beginAgySignIn {
	path := "/api/connections/" + url.PathEscape(id) + "/login"
	return func(ctx context.Context, step func(agent.AgySignInStep)) (agySignIn, error) {
		send := func(body map[string]any) error {
			return remote.client.json(ctx, "POST", path, body, nil)
		}
		if err := send(map[string]any{"cancel": true}); err != nil { // one left by another window
			return agySignIn{}, err
		}
		if err := send(map[string]any{}); err != nil {
			return agySignIn{}, err
		}
		done := make(chan error, 1)
		go func() {
			err := remote.followAgySignIn(ctx, id, step)
			if ctx.Err() != nil { // closed here: the server need not wait for it
				stop, cancel := context.WithTimeout(remote.ctx, 10*time.Second)
				defer cancel()
				_ = remote.client.json(stop, "POST", path, map[string]any{"cancel": true}, nil)
			}
			done <- err
		}()
		return agySignIn{
			submitCode: func(code string) error { return send(map[string]any{"code": code}) },
			choosePlan: func(index int) error { return send(map[string]any{"plan": index + 1}) },
			done:       done,
		}, nil
	}
}

func (remote *remoteDesktop) followAgySignIn(ctx context.Context, id string, step func(agent.AgySignInStep)) error {
	shown := ""
	missed := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(agyLoginPoll):
		}
		var list struct{ Connections []serverConnection }
		if err := remote.client.json(ctx, "GET", "/api/connections", nil, &list); err != nil {
			if missed++; missed > 10 {
				return err
			}
			continue
		}
		missed = 0
		var login *connectionLogin
		for _, row := range list.Connections {
			if row.Connection.ID == id {
				login = row.Login
			}
		}
		switch {
		case login == nil:
			return errors.New("the sign-in was canceled")
		case login.State == "connected":
			return nil
		case login.State == "failed":
			return errors.New(login.Problem)
		}
		if now := login.URL + "\n" + strings.Join(login.Plans, "\n"); now != shown {
			shown = now
			if login.URL != "" || len(login.Plans) > 0 {
				step(agent.AgySignInStep{URL: login.URL, Plans: login.Plans})
			}
		}
	}
}

// agySignInFields are an Antigravity connection's Access card in the
// server's editor. The server's own agy sign-in stays the server's; a
// connection with a login of its own signs in from here, saved first.
func (remote *remoteDesktop) agySignInFields(draft *agent.Connection, row serverConnection, name *widget.Entry, say func(string), loadModels func()) fyne.CanvasObject {
	const system = "Uses the server's agy. Run agy there once to sign in."
	own := row.OwnLogin || row.Connection.Provider != "antigravity" && remote.serverAgySystem
	if !own || !remote.agySignIn {
		return card(settingStack("On the server", "", note(system)))
	}
	account := plainFlow("", 12.5, colMuted)
	login := newRow("Sign in", nil, styleOutline, nil)
	show := func(signedIn bool, email string) {
		switch {
		case email != "":
			setFlow(account, email)
		case signedIn:
			setFlow(account, "Signed in on the server.")
		default:
			setFlow(account, "Not signed in on the server.")
			return
		}
		login.SetText("Change account")
	}
	show(row.SignedIn, row.Email)
	login.onTap = func() {
		snapshot := cloneConnection(*draft)
		snapshot.Name = strings.TrimSpace(name.Text)
		if snapshot.Name == "" {
			say("Enter a connection name.")
			return
		}
		login.Disable()
		go func() {
			ctx, cancel := context.WithTimeout(remote.ctx, 30*time.Second)
			defer cancel()
			var saved struct{ Connection agent.Connection }
			saved.Connection = snapshot
			var err error
			if snapshot.ID == "" || row.Connection.Provider != "antigravity" { // the sign-in belongs to a connection the server keeps
				err = remote.client.json(ctx, "POST", "/api/connections", map[string]any{"connection": snapshot}, &saved)
				remote.notify()
			}
			fyne.Do(func() {
				login.Enable()
				if err != nil {
					say(err.Error())
					return
				}
				draft.ID, draft.AuthProfile, draft.AgyLogin = saved.Connection.ID, saved.Connection.AuthProfile, saved.Connection.AgyLogin
				row.Connection.Provider = "antigravity"
				remote.parent.signInAgy(remote.ctx, remote.remoteAgySignIn(draft.ID), func() {
					remote.notify() // the picker: the server reads the models again
					show(true, "")
					remote.showAgyAccount(draft.ID, show)
					loadModels()
				})
			})
		}()
	}
	return card(settingStack("Google account", "This connection's own, in the server's agy. Sign in here.",
		container.NewVBox(account, container.NewHBox(login))))
}

// showAgyAccount asks the server who signed in.
func (remote *remoteDesktop) showAgyAccount(id string, show func(bool, string)) {
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 20*time.Second)
		defer cancel()
		var list struct{ Connections []serverConnection }
		if remote.client.json(ctx, "GET", "/api/connections", nil, &list) != nil {
			return
		}
		for _, row := range list.Connections {
			if row.Connection.ID == id {
				fyne.Do(func() { show(row.SignedIn, row.Email) })
			}
		}
	}()
}
