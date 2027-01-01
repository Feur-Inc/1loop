// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

type mobileLogin struct {
	State      string   `json:"state"`
	URL        string   `json:"url,omitempty"`
	Plans      []string `json:"plans,omitempty"` // Antigravity: to choose from, once the code is accepted
	Problem    string   `json:"problem,omitempty"`
	cancel     context.CancelFunc
	input      io.WriteCloser
	agy        *agent.AgySignIn
	connection string // Claude Code: the connection signing in, "" for one not saved yet
}

func (server *headlessServer) connectionLocked(id string) (agent.Connection, bool) {
	for _, connection := range server.connections {
		if connection.ID == id {
			return connection, true
		}
	}
	return agent.Connection{}, false
}

// profileUsedLocked tells whether a ChatGPT connection still signs in
// with this account profile.
func (server *headlessServer) profileUsedLocked(profile string) bool {
	for _, connection := range server.connections {
		if connection.Provider == "openai" && connection.AuthProfile == profile {
			return true
		}
	}
	return false
}

func (server *headlessServer) localConnections(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	rows := []map[string]any{}
	for _, connection := range server.connections {
		row := map[string]any{"connection": connection, "hasKey": server.keys[connection.ID] != "", "problem": server.modelProblems[connection.ID]}
		if login := server.logins[connection.ID]; login != nil {
			row["login"] = login
		}
		if connection.Provider == "openai" {
			if auth, err := server.backend.GetOpenAI(connection.AuthProfile); err == nil {
				auth.Mu.Lock()
				row["signedIn"] = auth.Account.Tokens.Access != ""
				row["email"] = auth.Account.Email
				auth.Mu.Unlock()
			}
		}
		if connection.Provider == "claudecode" {
			row["signedIn"] = agent.ClaudeSignedIn(connection)
			row["email"] = agent.ClaudeAccountOf(connection).Email
			if server.claudeLogin != nil && server.claudeLogin.connection == connection.ID {
				row["login"] = server.claudeLogin
			}
		}
		if connection.Provider == "antigravity" {
			own := connection.AgyHome() != ""
			row["ownLogin"] = own // else agy's own sign-in there, which 1loop does not follow
			if own {
				signedIn := agent.AgySignedIn(connection)
				row["signedIn"], row["email"] = signedIn, agent.AgyAccountOf(connection)
				if !signedIn {
					row["problem"] = "" // no models before the sign-in, which signedIn says
				}
			}
		}
		rows = append(rows, row)
	}
	_, installed := exec.LookPath("claude")
	_, ready := os.Stat(filepath.Join(server.dir, "claude.ready"))
	// chatGPTSignIn: a paired device can sign a ChatGPT account in
	// (networkConnectionLogin); an older server refuses one. agySignIn: the
	// same for an Antigravity connection with its own login.
	core.WriteJSON(w, 200, map[string]any{"connections": rows, "claudeInstalled": installed == nil && ready == nil, "chatGPTSignIn": !server.local, "agySignIn": true})
}

func (server *headlessServer) saveLocalConnection(w http.ResponseWriter, r *http.Request) {
	server.saveConnection(w, r, true)
}

// saveNetworkConnection is a paired device's. A ChatGPT account signs in
// through networkConnectionLogin.
func (server *headlessServer) saveNetworkConnection(w http.ResponseWriter, r *http.Request) {
	server.saveConnection(w, r, false)
}

func (server *headlessServer) saveConnection(w http.ResponseWriter, r *http.Request, signIns bool) {
	var args struct {
		Connection agent.Connection `json:"connection"`
		APIKey     *string          `json:"apiKey"`
		Remove     bool             `json:"remove"`
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid connection")
		return
	}
	connection := args.Connection
	server.mu.Lock()
	defer server.mu.Unlock()
	existing, found := server.connectionLocked(connection.ID)
	if args.Remove {
		if !found {
			core.Fail(w, 404, "Connection not found")
			return
		}
		for _, chat := range server.chats {
			if chat.run != nil && chat.Config.ConnectionID == connection.ID {
				core.Fail(w, 409, "Stop chats using this connection before removing it")
				return
			}
		}
	} else {
		if connection.ID != "" && !found {
			core.Fail(w, 404, "Connection not found")
			return
		}
		if strings.TrimSpace(connection.Name) == "" || !agent.Contains([]string{"openai", "claudecode", "antigravity", "compatible", "openrouter", "vllm"}, connection.Provider) {
			core.Fail(w, 400, "Choose a connection name and supported provider")
			return
		}
		if !found {
			connection.ID = core.Identifier()
			connection.AuthProfile = connection.ID
			connection.SetNewLogin(server.connections)
		} else {
			connection.AuthProfile = existing.AuthProfile
			connection.ClaudeLogin, connection.AgyLogin = existing.ClaudeLogin, existing.AgyLogin
			if connection.Provider != existing.Provider {
				connection.SetNewLogin(server.connections)
			}
		}
	}
	// Save a candidate first, so a storage failure leaves the active settings intact.
	previous := server.connections
	previousKeys := server.keys
	next := make([]agent.Connection, 0, len(previous)+1)
	for _, item := range previous {
		if item.ID != connection.ID {
			next = append(next, item)
		} else if !args.Remove {
			next = append(next, connection)
		}
	}
	if !found && !args.Remove {
		next = append(next, connection)
	}
	keys := make(map[string]string, len(previousKeys)+1)
	for id, key := range previousKeys {
		keys[id] = key
	}
	if args.Remove {
		delete(keys, connection.ID)
	} else if found && connection.Provider != existing.Provider {
		delete(keys, connection.ID)
	}
	if !args.Remove && args.APIKey != nil {
		keys[connection.ID] = *args.APIKey
	}
	server.connections, server.keys = next, keys
	if err := server.saveSettingsLocked(); err != nil {
		server.connections, server.keys = previous, previousKeys
		core.Fail(w, 500, "Unable to save the connection")
		return
	}
	if args.Remove && existing.Provider == "claudecode" && existing.ClaudeHome() != "" {
		go func() { // its own login only: the system one is the user's
			ctx, cancel := context.WithTimeout(server.ctx, 25*time.Second)
			defer cancel()
			_ = agent.SignOutClaude(ctx, existing)
		}()
	}
	if existing.AgyHome() != "" && connection.AgyHome() == "" || args.Remove && existing.AgyHome() != "" {
		go func() { // as above; also when the connection becomes another service's
			ctx, cancel := context.WithTimeout(server.ctx, 25*time.Second)
			defer cancel()
			_ = agent.SignOutAgy(ctx, existing)
		}()
	}
	if args.Remove && existing.Provider == "openai" && existing.AuthProfile != "" && !server.profileUsedLocked(existing.AuthProfile) {
		go func() { // its tokens would stay on the disk: sign out, as Settings does
			ctx, cancel := context.WithTimeout(server.ctx, 25*time.Second)
			defer cancel()
			_, _ = server.backend.DisconnectOpenAI(ctx, existing.AuthProfile)
		}()
	}
	if login := server.logins[connection.ID]; login != nil && login.cancel != nil {
		login.cancel()
	}
	delete(server.logins, connection.ID)
	delete(server.limitsCache, connection.ID)
	server.modelRevision++
	server.loading = true
	server.broadcastLocked("settings", server.settingsLocked())
	go server.loadModels()
	core.WriteJSON(w, 200, map[string]any{"connection": connection})
}

func (server *headlessServer) localConnectionModels(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	connection, found := server.connectionLocked(r.PathValue("id"))
	key := server.keys[connection.ID]
	server.mu.Unlock()
	if !found {
		core.Fail(w, 404, "Connection not found")
		return
	}
	server.writeConnectionModels(w, r, connection, key)
}

func (server *headlessServer) draftLocalConnectionModels(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Connection agent.Connection `json:"connection"`
		APIKey     *string          `json:"apiKey"`
	}
	if core.ReadJSON(r, &args) != nil || !agent.Contains([]string{"openai", "claudecode", "antigravity", "compatible", "openrouter", "vllm"}, args.Connection.Provider) {
		core.Fail(w, 400, "Choose a supported provider")
		return
	}
	server.mu.Lock()
	existing, found := server.connectionLocked(args.Connection.ID)
	key := ""
	if found {
		args.Connection.AuthProfile = existing.AuthProfile
		args.Connection.SetNewLogin(server.connections)
		if args.Connection.Provider == existing.Provider {
			args.Connection.ClaudeLogin, args.Connection.AgyLogin = existing.ClaudeLogin, existing.AgyLogin
			key = server.keys[existing.ID]
		}
	} else if args.Connection.Provider == "openai" {
		server.mu.Unlock()
		core.Fail(w, 409, "Save the ChatGPT connection and sign in first")
		return
	} else {
		args.Connection.AuthProfile = ""
		args.Connection.SetNewLogin(server.connections)
	}
	server.mu.Unlock()
	if args.Connection.AgyLogin == agent.AgyOwnLogin && !agent.AgySignedIn(args.Connection) {
		core.Fail(w, 409, "Save this connection and sign in to its Google account first")
		return
	}
	if args.APIKey != nil {
		key = *args.APIKey
	}
	server.writeConnectionModels(w, r, args.Connection, key)
}

func (server *headlessServer) writeConnectionModels(w http.ResponseWriter, r *http.Request, connection agent.Connection, key string) {
	choices, err := server.backend.ConnectionModels(r.Context(), connection, key)
	if err != nil {
		core.Fail(w, 502, err.Error())
		return
	}
	models := []map[string]string{}
	for _, choice := range choices {
		if choice.IsDefaultPreset() {
			continue
		}
		models = append(models, map[string]string{"id": choice.ID, "name": choice.Name})
	}
	core.WriteJSON(w, 200, map[string]any{"models": models})
}

func (server *headlessServer) localConnectionLogin(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	connection, found := server.connectionLocked(r.PathValue("id"))
	if found && connection.Provider == "antigravity" {
		server.agyLoginLocked(w, r, connection)
		return
	}
	if !found || connection.Provider != "openai" {
		core.Fail(w, 400, "Choose a ChatGPT connection")
		return
	}
	if current := server.logins[connection.ID]; current != nil && current.State == "pending" {
		core.WriteJSON(w, 200, current)
		return
	}
	ctx, cancel := context.WithTimeout(server.ctx, 5*time.Minute)
	link, done, err := server.backend.BeginOpenAI(ctx, connection.AuthProfile)
	if err != nil {
		cancel()
		core.Fail(w, 400, err.Error())
		return
	}
	login := &mobileLogin{State: "pending", URL: link, cancel: cancel}
	if server.logins == nil {
		server.logins = map[string]*mobileLogin{}
	}
	server.logins[connection.ID] = login
	go func() {
		defer cancel()
		err := <-done
		server.mu.Lock()
		if server.logins[connection.ID] != login {
			server.mu.Unlock()
			return
		}
		login.State, login.URL = "connected", ""
		if err != nil {
			login.State, login.Problem = "failed", err.Error()
		}
		server.mu.Unlock()
		if err == nil {
			server.loadModels()
		}
	}()
	core.WriteJSON(w, 200, login)
}

// networkConnectionLogin starts a sign-in for a paired device. Antigravity:
// see agyLoginLocked. ChatGPT:
// its browser runs there, and OpenAI sends it back to that device's
// localhost:1455, which hands the code to networkConnectionLoginComplete.
// The verifier and the tokens never leave the server.
func (server *headlessServer) networkConnectionLogin(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	connection, found := server.connectionLocked(r.PathValue("id"))
	if found && connection.Provider == "antigravity" {
		defer server.mu.Unlock()
		server.agyLoginLocked(w, r, connection)
		return
	}
	server.mu.Unlock()
	if !found || connection.Provider != "openai" {
		core.Fail(w, 400, "Choose a ChatGPT connection")
		return
	}
	link, state, err := server.backend.BeginOpenAIRelay(connection.AuthProfile)
	if err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	core.WriteJSON(w, 200, map[string]string{"url": link, "state": state})
}

func (server *headlessServer) networkConnectionLoginComplete(w http.ResponseWriter, r *http.Request) {
	var args struct{ State, Code string }
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid sign-in")
		return
	}
	server.mu.Lock()
	connection, found := server.connectionLocked(r.PathValue("id"))
	server.mu.Unlock()
	if !found || connection.Provider != "openai" {
		core.Fail(w, 400, "Choose a ChatGPT connection")
		return
	}
	if err := server.backend.CompleteOpenAI(r.Context(), connection.AuthProfile, args.State, args.Code); err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	email := ""
	if auth, err := server.backend.GetOpenAI(connection.AuthProfile); err == nil {
		auth.Mu.Lock()
		email = auth.Account.Email
		auth.Mu.Unlock()
	}
	server.mu.Lock()
	delete(server.limitsCache, connection.ID)
	server.modelRevision++ // a reading begun before the sign-in is stale
	server.loading = true
	server.broadcastLocked("settings", server.settingsLocked())
	server.mu.Unlock()
	go server.loadModels()
	core.WriteJSON(w, 200, map[string]any{"signedIn": true, "email": email})
}

func (server *headlessServer) localConnectionDisconnect(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	connection, found := server.connectionLocked(r.PathValue("id"))
	if login := server.logins[connection.ID]; login != nil && login.cancel != nil {
		login.cancel()
	}
	delete(server.logins, connection.ID)
	delete(server.limitsCache, connection.ID)
	server.mu.Unlock()
	if found && connection.AgyHome() != "" {
		if err := agent.SignOutAgy(r.Context(), connection); err != nil {
			core.Fail(w, 500, err.Error())
			return
		}
		go server.loadModels()
		core.WriteJSON(w, 200, map[string]string{"warning": ""})
		return
	}
	if !found || connection.Provider != "openai" {
		core.Fail(w, 400, "Choose a ChatGPT connection")
		return
	}
	warning, err := server.backend.DisconnectOpenAI(r.Context(), connection.AuthProfile)
	if err != nil {
		core.Fail(w, 500, err.Error())
		return
	}
	go server.loadModels()
	core.WriteJSON(w, 200, map[string]string{"warning": warning})
}

func (server *headlessServer) refreshLocalModels(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	server.loading = true
	server.broadcastLocked("settings", server.settingsLocked())
	server.mu.Unlock()
	go server.loadModels()
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) limits(w http.ResponseWriter, r *http.Request) {
	poll := r.URL.Query().Get("poll") == "1"
	server.mu.Lock()
	connections := append([]agent.Connection(nil), server.connections...)
	keys := make(map[string]string, len(server.keys))
	cached := make(map[string]agent.AccountLimits, len(server.limitsCache))
	for id, key := range server.keys {
		keys[id] = key
	}
	for id, value := range server.limitsCache {
		cached[id] = value
	}
	server.mu.Unlock()
	results := make([]agent.AccountLimits, len(connections))
	var wait sync.WaitGroup
	for index, connection := range connections {
		if !connection.Enabled {
			continue
		}
		if value, ok := cached[connection.ID]; ok && (time.Since(value.Checked) < time.Minute || (poll && connection.Provider == "antigravity")) {
			results[index] = value
			continue
		}
		if poll && connection.Provider == "antigravity" {
			results[index] = agent.AccountLimits{Note: agent.NoLimitsNote}
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			value, err := server.backend.ConnectionLimits(r.Context(), connection, keys[connection.ID])
			if err != nil {
				value = agent.LimitsAfterError(cached[connection.ID], err) // last good numbers, and why they are old
			} else {
				if value.Checked.IsZero() {
					value.Checked = time.Now()
				}
				if agent.SubscriptionLimits(connection.Provider) {
					server.usage.NoteLimits(connection.ID, value.UsageWindows(), value.Checked)
				}
			}
			if value.Checked.IsZero() {
				value.Checked = time.Now()
			}
			results[index] = value
		}()
	}
	wait.Wait()
	out := []remoteapi.Limits{}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.limitsCache == nil {
		server.limitsCache = map[string]agent.AccountLimits{}
	}
	for index, connection := range connections {
		if !connection.Enabled {
			continue
		}
		server.limitsCache[connection.ID] = results[index]
		value := remoteapi.Limits{Account: connection.ID, Note: results[index].Note, Windows: []remoteapi.LimitWindow{}, Checked: results[index].Checked.UnixMilli()}
		for _, window := range results[index].Windows {
			reset := int64(0)
			if !window.ResetAt.IsZero() {
				reset = window.ResetAt.UnixMilli()
			}
			value.Windows = append(value.Windows, remoteapi.LimitWindow{Label: window.Label, Left: window.Remaining(), Reset: reset})
		}
		out = append(out, value)
	}
	core.WriteJSON(w, 200, map[string]any{"accounts": out})
}
