// SPDX-License-Identifier: MPL-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// GET /api/limits: every enabled account, with its windows and when they
// were read, or why it has none.
func TestLimitsRoute(t *testing.T) {
	server, _, call := testServer(t)
	read := time.Now().Add(-20 * time.Second).Truncate(time.Millisecond)
	reset := time.Now().Add(3 * time.Hour).Truncate(time.Millisecond)
	server.mu.Lock()
	server.connections = []agent.Connection{
		{ID: "plan", Name: "ChatGPT", Provider: "openai", Enabled: true},
		{ID: "local", Name: "Local", Provider: "compatible", BaseURL: "http://127.0.0.1:1/v1", Enabled: true},
		{ID: "off", Name: "Off", Provider: "openai"},
	}
	server.limitsCache = map[string]agent.AccountLimits{"plan": {
		Windows: []agent.AccountLimitWindow{agent.NewAccountLimitWindow("5h", 64, reset)},
		Note:    "Rate limited, try again in 5 min", Checked: read,
	}}
	server.mu.Unlock()

	code, data := call("GET", "/api/limits", nil)
	var answer struct{ Accounts []remoteapi.Limits }
	if code != 200 || json.Unmarshal(data, &answer) != nil {
		t.Fatalf("limits: %d %s", code, data)
	}
	if len(answer.Accounts) != 2 {
		t.Fatalf("the enabled accounts only: %s", data)
	}
	plan, local := answer.Accounts[0], answer.Accounts[1]
	if plan.Account != "plan" || len(plan.Windows) != 1 || plan.Windows[0].Left != 64 || plan.Windows[0].Reset != reset.UnixMilli() ||
		plan.Note != "Rate limited, try again in 5 min" || plan.Checked != read.UnixMilli() {
		t.Fatalf("the cached account: %+v", plan)
	}
	if local.Account != "local" || len(local.Windows) != 0 || local.Note != agent.NoLimitsNote || local.Checked == 0 {
		t.Fatalf("an account without limits says so: %+v", local)
	}
}

// Background poll ticks (?poll=1) must return cached Antigravity limits without
// re-probing agy even when the cached entry is older than a minute.
func TestLimitsRoutePollSkipsAntigravity(t *testing.T) {
	server, _, call := testServer(t)
	read := time.Now().Add(-3 * time.Minute).Truncate(time.Millisecond)
	reset := time.Now().Add(2 * time.Hour).Truncate(time.Millisecond)
	server.mu.Lock()
	server.connections = []agent.Connection{
		{ID: "agy", Name: "Antigravity", Provider: "antigravity", Enabled: true},
	}
	server.limitsCache = map[string]agent.AccountLimits{"agy": {
		Windows: []agent.AccountLimitWindow{agent.NewAccountLimitWindow("Gemini · 5h", 80, reset)},
		Checked: read,
	}}
	server.mu.Unlock()

	code, data := call("GET", "/api/limits?poll=1", nil)
	var answer struct{ Accounts []remoteapi.Limits }
	if code != 200 || json.Unmarshal(data, &answer) != nil {
		t.Fatalf("limits poll: %d %s", code, data)
	}
	if len(answer.Accounts) != 1 {
		t.Fatalf("expected 1 account, got %s", data)
	}
	got := answer.Accounts[0]
	if got.Account != "agy" || len(got.Windows) != 1 || got.Windows[0].Left != 80 || got.Checked != read.UnixMilli() {
		t.Fatalf("expected cached Antigravity limits untouched on poll, got %+v", got)
	}
}

// A client that leaves while the limits are read (the menu closed early)
// does not stop the read: the next one has its numbers.
func TestLimitsReadOutlivesTheClient(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nsleep 0.4\n" + `echo '{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.42,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	server, _, _ := testServer(t)
	server.mu.Lock()
	server.connections = []agent.Connection{{ID: "agy", Name: "Google", Provider: "antigravity", Enabled: true}}
	server.limitsCache = nil
	server.mu.Unlock()
	ctx, leave := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, leave)
	server.limits(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/limits", nil).WithContext(ctx))
	server.mu.Lock()
	defer server.mu.Unlock()
	if got := server.limitsCache["agy"]; len(got.Windows) != 1 || got.Windows[0].Remaining() > 43 {
		t.Fatalf("the read stopped with its client: %+v", got)
	}
}

// Closing the server ends a read under way: it does not hold the shutdown.
func TestLimitsReadEndsWithTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\nexec sleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")
	server, _, _ := testServer(t)
	ctx, stop := context.WithCancel(server.ctx)
	server.mu.Lock()
	server.ctx = ctx
	server.connections = []agent.Connection{{ID: "agy", Name: "Google", Provider: "antigravity", Enabled: true}}
	server.limitsCache = nil
	server.mu.Unlock()
	time.AfterFunc(200*time.Millisecond, stop)
	started := time.Now()
	server.limits(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/limits", nil))
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("the read went on for %v", took)
	}
}
