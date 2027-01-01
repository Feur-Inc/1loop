// SPDX-License-Identifier: MPL-2.0

package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
)

// A paired device adds a second Antigravity connection and signs it in to
// another Google account: agy runs on the server, the device opens the link
// and sends the code. The server's own agy sign-in is left alone.
func TestPairedAntigravitySignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script")
	}
	script, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "fake_agy.py"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	keyring := filepath.Join(bin, "keyring")
	if err := os.WriteFile(filepath.Join(bin, "agy"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyring, []byte("carol"), 0o600); err != nil {
		t.Fatal(err)
	}
	server, call := pairedServer(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAKE_AGY_KEYRING", keyring)
	t.Setenv("ONELOOP_FLATPAK", "")
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")

	type row struct {
		Connection         agent.Connection
		OwnLogin, SignedIn bool
		Email, Problem     string
		Login              struct {
			State, URL, Problem string
			Plans               []string
		}
	}
	rows := func() map[string]row {
		t.Helper()
		code, body := call("GET", "/api/connections", nil, true)
		var list struct {
			AgySignIn   bool
			Connections []row
		}
		if err := json.Unmarshal([]byte(body), &list); err != nil || code != 200 || !list.AgySignIn {
			t.Fatalf("list: %d %s", code, body)
		}
		byName := map[string]row{}
		for _, row := range list.Connections {
			byName[row.Connection.Name] = row
		}
		return byName
	}
	until := func(name, what string, ok func(row) bool) row {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(30 * time.Millisecond) {
			if got := rows()[name]; ok(got) {
				return got
			} else if time.Now().After(deadline) {
				t.Fatalf("%s: %s never came: %+v", name, what, got)
			}
		}
	}
	add := func(name string) string {
		t.Helper()
		// agyLogin is the server's to choose.
		code, body := call("POST", "/api/connections", map[string]any{"connection": map[string]any{
			"name": name, "provider": "antigravity", "enabled": true, "allModels": true, "agyLogin": "own"}}, true)
		var saved struct{ Connection agent.Connection }
		json.Unmarshal([]byte(body), &saved)
		if code != 200 || saved.Connection.ID == "" {
			t.Fatalf("add %s: %d %s", name, code, body)
		}
		return "/api/connections/" + saved.Connection.ID
	}
	signIn := func(path, name, code string, plan int) row {
		t.Helper()
		if status, body := call("POST", path+"/login", nil, true); status != 200 || !strings.Contains(body, `"pending"`) {
			t.Fatalf("begin %s: %d %s", name, status, body)
		}
		until(name, "the link", func(r row) bool { return strings.HasPrefix(r.Login.URL, "https://accounts.google.com/") })
		if status, body := call("POST", path+"/login", map[string]string{"code": code}, true); status != 200 {
			t.Fatalf("code of %s: %d %s", name, status, body)
		}
		if plan > 0 {
			until(name, "the plans", func(r row) bool { return len(r.Login.Plans) == 2 })
			if status, _ := call("POST", path+"/login", map[string]int{"plan": 3}, true); status != 400 {
				t.Fatalf("a plan that is not listed: %d", status)
			}
			if status, body := call("POST", path+"/login", map[string]int{"plan": plan}, true); status != 200 {
				t.Fatalf("plan of %s: %d %s", name, status, body)
			}
		}
		ended := until(name, "the end", func(r row) bool { return r.Login.State != "pending" })
		if ended.Problem != "" { // of the models, unread before the sign-in
			t.Errorf("%s: still %q after its sign-in", name, ended.Problem)
		}
		return ended
	}

	first, second, third := add("Gemini"), add("Gemini 2"), add("Gemini 3")
	list := rows()
	if list["Gemini"].OwnLogin || !list["Gemini 2"].OwnLogin || !list["Gemini 3"].OwnLogin {
		t.Fatalf("logins: %+v", list)
	}
	if code, _ := call("POST", second+"/login", nil, false); code != http.StatusUnauthorized {
		t.Fatalf("unpaired sign-in: %d", code)
	}
	if code, body := call("POST", first+"/login", nil, true); code != http.StatusConflict {
		t.Fatalf("the system login signed in from a device: %d %s", code, body)
	}
	if code, _ := call("POST", second+"/login", map[string]string{"code": "code-alice"}, true); code != http.StatusConflict {
		t.Fatalf("a code without a sign-in: %d", code)
	}
	draft := map[string]any{"connection": map[string]any{"name": "Draft", "provider": "antigravity"}}
	if code, body := call("POST", "/api/connections/models", draft, true); code != http.StatusConflict {
		t.Fatalf("models of an account not signed in: %d %s", code, body)
	}

	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(30 * time.Millisecond) { // the models were tried, in vain
		server.mu.Lock()
		tried := server.modelProblems[strings.TrimPrefix(second, "/api/connections/")] != ""
		server.mu.Unlock()
		if tried {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the models of an account not signed in were never tried")
		}
	}
	if failed := signIn(second, "Gemini 2", "wrong", 0); failed.Login.State != "failed" || failed.SignedIn || !strings.Contains(failed.Login.Problem, "not valid") {
		t.Fatalf("a wrong code: %+v", failed)
	}
	if alice := signIn(second, "Gemini 2", "code-alice", 0); !alice.SignedIn || alice.Email != "alice@example.com" {
		t.Fatalf("alice: %+v", alice)
	}
	if team := signIn(third, "Gemini 3", "code-team", 2); !team.SignedIn || team.Email != "team@example.com" {
		t.Fatalf("team: %+v", team)
	}
	for path, only := range map[string]string{first: "only-carol", second: "only-alice", third: "only-team"} {
		if code, body := call("GET", path+"/models", nil, true); code != 200 || !strings.Contains(body, only) {
			t.Fatalf("models, want %s: %d %s", only, code, body)
		}
	}

	// Canceled, then signed out and removed: the others stay signed in.
	if code, _ := call("POST", third+"/login", nil, true); code != 200 {
		t.Fatal("change account")
	}
	if code, body := call("POST", third+"/login", map[string]bool{"cancel": true}, true); code != 200 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	if got := rows()["Gemini 3"]; got.Login.State != "" || got.Email != "team@example.com" {
		t.Fatalf("a canceled change of account: %+v", got)
	}
	if code, body := call("POST", third+"/disconnect", nil, true); code != 200 {
		t.Fatalf("disconnect: %d %s", code, body)
	}
	gone := rows()["Gemini 2"].Connection
	if code, _ := call("POST", "/api/connections", map[string]any{"connection": gone, "remove": true}, true); code != 200 {
		t.Fatal("remove")
	}
	for deadline := time.Now().Add(20 * time.Second); agent.AgySignedIn(gone); time.Sleep(30 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a removed connection stays signed in")
		}
	}
	if rows()["Gemini 3"].SignedIn {
		t.Fatal("still signed in after Sign out")
	}
	if left, _ := os.ReadFile(keyring); string(left) != "carol" {
		t.Fatalf("the system login became %q", left)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.connections) < 2 {
		t.Fatal("the other connections left")
	}
}
