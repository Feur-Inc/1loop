// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// agySignInLimit is how long a sign-in waits for the user.
const agySignInLimit = 10 * time.Minute

// agyLoginLocked is POST …/connections/{id}/login for an Antigravity
// connection with a login of its own (agy_accounts.go): agy runs here, and
// the device that asks opens the link and sends back the code the page
// gives. An empty body starts the sign-in; code, plan (from 1) and cancel
// carry it on; each answers where it stands, as the connections' list does.
func (server *headlessServer) agyLoginLocked(w http.ResponseWriter, r *http.Request, connection agent.Connection) {
	var args struct {
		Code   string `json:"code"`
		Plan   int    `json:"plan"`
		Cancel bool   `json:"cancel"`
	}
	if r.ContentLength != 0 && core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid sign-in request")
		return
	}
	if connection.AgyHome() == "" {
		core.Fail(w, 409, "This connection uses the system agy login: run agy login where 1loop runs")
		return
	}
	current := server.logins[connection.ID]
	pending := current != nil && current.State == "pending"
	switch {
	case args.Cancel:
		if current != nil && current.cancel != nil {
			current.cancel()
		}
		delete(server.logins, connection.ID)
		core.WriteJSON(w, 200, map[string]string{"state": "idle"})
		return
	case (args.Code != "" || args.Plan != 0) && (!pending || current.agy == nil):
		core.Fail(w, 409, "Start the sign-in first")
		return
	case args.Code != "":
		if err := current.agy.SubmitCode(args.Code); err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		current.URL = ""
		core.WriteJSON(w, 200, current)
		return
	case args.Plan != 0:
		if args.Plan < 1 || args.Plan > len(current.Plans) {
			core.Fail(w, 400, "Choose one of the plans")
			return
		}
		if err := current.agy.ChoosePlan(args.Plan - 1); err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		current.Plans = nil
		core.WriteJSON(w, 200, current)
		return
	case pending:
		core.WriteJSON(w, 200, current)
		return
	}
	ctx, cancel := context.WithTimeout(server.ctx, agySignInLimit)
	login := &mobileLogin{State: "pending", cancel: cancel}
	if server.logins == nil {
		server.logins = map[string]*mobileLogin{}
	}
	server.logins[connection.ID] = login
	go server.followAgyLogin(ctx, cancel, connection, login)
	core.WriteJSON(w, 200, login)
}

func (server *headlessServer) followAgyLogin(ctx context.Context, cancel context.CancelFunc, connection agent.Connection, login *mobileLogin) {
	defer cancel()
	signIn, err := agent.StartAgySignIn(ctx, connection, func(step agent.AgySignInStep) {
		server.mu.Lock()
		login.URL, login.Plans = step.URL, step.Plans
		server.mu.Unlock()
	})
	if err == nil {
		server.mu.Lock()
		login.agy = signIn
		server.mu.Unlock()
		err = <-signIn.Done
	}
	server.mu.Lock()
	if server.logins[connection.ID] != login { // canceled, or the connection is gone
		server.mu.Unlock()
		return
	}
	login.URL, login.Plans, login.State = "", nil, "connected"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		login.State, login.Problem = "failed", "The sign-in timed out. Start it again."
	case err != nil:
		login.State, login.Problem = "failed", err.Error()
	default:
		delete(server.limitsCache, connection.ID)
		delete(server.modelProblems, connection.ID) // from before the sign-in; the models are read again below
		server.modelRevision++                      // a reading begun before the sign-in is stale
		server.loading = true
		server.broadcastLocked("settings", server.settingsLocked())
	}
	server.mu.Unlock()
	if err == nil {
		server.loadModels()
	}
}
