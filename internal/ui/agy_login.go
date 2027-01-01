// SPDX-License-Identifier: MPL-2.0

package ui

// Signing an Antigravity connection with a login of its own in to Google
// (agent/agy_accounts.go): agy runs its sign-in here, or on a server, and
// this window shows what it asks for.

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/platform"
)

// agySignIn is a sign-in begun, here or on a server.
type agySignIn struct {
	submitCode func(string) error
	choosePlan func(int) error
	done       <-chan error
}

// beginAgySignIn starts one; step is called each time it needs the user.
type beginAgySignIn func(ctx context.Context, step func(agent.AgySignInStep)) (agySignIn, error)

// localAgySignIn runs agy on this computer.
func localAgySignIn(conn agent.Connection) beginAgySignIn {
	return func(ctx context.Context, step func(agent.AgySignInStep)) (agySignIn, error) {
		process, err := agent.StartAgySignIn(ctx, conn, step)
		if err != nil {
			return agySignIn{}, err
		}
		return agySignIn{process.SubmitCode, process.ChoosePlan, process.Done}, nil
	}
}

// signInAgy is the sign-in's window. signedIn runs once it is done.
func (ui *desktopUI) signInAgy(parent context.Context, begin beginAgySignIn, signedIn func()) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	status := plainFlow("Starting the sign-in…", 12.5, colMuted)
	link := widget.NewHyperlink("Open Google sign-in in your browser", nil)
	link.Hide()
	code := widget.NewEntry()
	code.SetPlaceHolder("The code that page gives you")
	plans := container.NewVBox()
	submit := newRow("Submit code", nil, stylePrimary, nil)
	submit.Disable()
	var dialog *sheet
	dismiss := newRow("Close", nil, styleOutline, func() { dialog.dismiss() })
	dialog = ui.modal("Sign in to Antigravity", container.NewVBox(
		note("Choose the Google account of this connection in your browser, then paste the code here. Your other accounts stay signed in."),
		link, code, plans, status), 620, cancel, dismiss, submit)
	go func() {
		var signIn agySignIn
		ready := make(chan struct{}) // signIn is set
		answer := func(send func() error, waiting string) {
			go func() {
				<-ready
				err := send()
				fyne.Do(func() {
					switch {
					case ctx.Err() != nil:
					case err != nil:
						submit.Enable()
						setFlow(status, err.Error())
					default:
						setFlow(status, waiting)
					}
				})
			}()
		}
		submit.onTap = func() {
			value := strings.TrimSpace(code.Text)
			if value == "" {
				setFlow(status, "Paste the code from the sign-in page first.")
				return
			}
			submit.Disable()
			answer(func() error { return signIn.submitCode(value) }, "Checking the code…")
		}
		started, err := begin(ctx, func(step agent.AgySignInStep) {
			parsed, _ := url.Parse(step.URL)
			fyne.Do(func() {
				if ctx.Err() != nil {
					return
				}
				if step.URL != "" {
					link.SetURL(parsed)
					link.Show()
					submit.Enable()
					setFlow(status, "Open the page, sign in, then paste its code here.")
				}
				plans.Objects = nil
				for i, plan := range step.Plans {
					plans.Add(newRow(plan, iconChevronRight, styleOutline, func() {
						plans.Objects = nil
						plans.Refresh()
						answer(func() error { return signIn.choosePlan(i) }, "Finishing the sign-in…")
					}))
				}
				if len(step.Plans) > 0 {
					link.Hide()
					code.Hide()
					submit.Disable()
					setFlow(status, "This account has several plans. Choose the one to use.")
				}
				plans.Refresh()
			})
		})
		if err == nil {
			signIn = started
			close(ready)
			err = <-started.done
		}
		fyne.Do(func() {
			if errors.Is(ctx.Err(), context.Canceled) {
				return
			}
			submit.Disable()
			link.Hide()
			code.Hide()
			plans.Objects = nil
			plans.Refresh()
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				setFlow(status, "The sign-in timed out. Close this window and try again.")
			case err != nil:
				setFlow(status, "The sign-in did not complete: "+agent.FirstLine(err.Error()))
			default:
				setFlow(status, "Signed in. You can close this window.")
				signedIn()
			}
			cancel()
		})
	}()
}

// agyAccountText says which account an Antigravity connection uses.
func agyAccountText(conn agent.Connection) string {
	if conn.AgyHome() == "" {
		return "system agy login"
	}
	if email := agent.AgyAccountOf(conn); email != "" {
		return email + " · own login"
	}
	if agent.AgySignedIn(conn) {
		return "Signed in · own login"
	}
	return "Not signed in · own login"
}

// dropAgyLogin signs the connection's own agy login out once nothing uses
// it: a connection left unsaved, removed, or moved to the system login.
func (ui *desktopUI) dropAgyLogin(id string, done func(error)) {
	if slices.ContainsFunc(ui.connectionsList, func(conn agent.Connection) bool { return conn.ID == id && conn.AgyHome() != "" }) {
		return
	}
	login := agent.Connection{ID: id, Provider: "antigravity", AgyLogin: agent.AgyOwnLogin}
	if !agent.AgySignedIn(login) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 25*time.Second)
		defer cancel()
		err := agent.SignOutAgy(ctx, login)
		if err != nil {
			platform.Devf("agy", "sign-out: %v", err)
		}
		if done != nil {
			fyne.Do(func() { done(err) })
		}
	}()
}
