// SPDX-License-Identifier: MPL-2.0

package ipc

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

func TestServerAuthAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/ipc/status", func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, Status{Version: "test", PID: 42, ApprovalMode: "approval"})
	})

	srv, err := Start(dir, mux)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	epPath := srv.EndpointPath()
	ep := srv.Endpoint()
	if ep.Token == "" || ep.Address == "" || ep.Network == "" {
		t.Fatalf("incomplete endpoint: %+v", ep)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(epPath)
		if err != nil {
			t.Fatalf("stat ipc.json: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("ipc.json mode = %o, want 0600", perm)
		}
		if ep.Network == "unix" {
			sinfo, err := os.Stat(ep.Address)
			if err != nil {
				t.Fatalf("stat socket: %v", err)
			}
			if perm := sinfo.Mode().Perm(); perm != 0600 {
				t.Fatalf("socket mode = %o, want 0600", perm)
			}
		}
	}

	// Valid client succeeds.
	client, err := Connect(epPath)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	st, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.PID != 42 || st.ApprovalMode != "approval" {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Wrong token is rejected with 401.
	badEP := ep
	badEP.Token = "wrong-token"
	badClient := NewClient(badEP, epPath)
	_, err = badClient.Status(context.Background())
	var apiErr *APIError
	if err == nil || !isAPIStatus(err, http.StatusUnauthorized, &apiErr) {
		t.Fatalf("expected 401 for wrong token, got %v", err)
	}

	// Close removes ipc.json and unix socket.
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(epPath); !os.IsNotExist(err) {
		t.Fatalf("ipc.json still exists after Close: %v", err)
	}
	if ep.Network == "unix" {
		if _, err := os.Stat(ep.Address); !os.IsNotExist(err) {
			t.Fatalf("socket still exists after Close: %v", err)
		}
	}
}

func isAPIStatus(err error, status int, out **APIError) bool {
	if ae, ok := err.(*APIError); ok {
		*out = ae
		return ae.Status == status
	}
	return false
}

func TestRemoveEndpointRespectsNewerToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), EndpointFileName)
	ep := Endpoint{Version: 1, PID: 1, Network: "tcp", Address: "127.0.0.1:1234", Token: "new-token"}
	if err := WriteEndpoint(path, ep); err != nil {
		t.Fatal(err)
	}
	RemoveEndpoint(path, "old-token")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("RemoveEndpoint deleted newer instance's file: %v", err)
	}
	RemoveEndpoint(path, "new-token")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("RemoveEndpoint did not delete matching file: %v", err)
	}
}

func TestCLIEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := remoteapi.NewEvents(ctx)

	var (
		mu       sync.Mutex
		running  = false
		mode     = "approval"
		title    = "Initial chat"
		opened   OpenRequest
		approved map[string]any
		sentText string
	)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/ipc/status", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		st := Status{
			Version:         "0.4.0-test",
			PID:             999,
			ApprovalMode:    mode,
			ActiveWorkspace: "/tmp/proj",
			ActiveChat:      &ChatRef{ID: "c1", Title: title, Workspace: "/tmp/proj", Model: "test-model", Running: running},
			ProjectsCount:   1,
			ChatsCount:      1,
			RunningChats:    []ChatRef{},
		}
		if running {
			st.RunningChats = append(st.RunningChats, *st.ActiveChat)
		}
		core.WriteJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /api/ipc/open", func(w http.ResponseWriter, r *http.Request) {
		var req OpenRequest
		_ = core.ReadJSON(r, &req)
		mu.Lock()
		opened = req
		mu.Unlock()
		core.WriteJSON(w, http.StatusOK, OpenReply{OK: true, Workspace: req.Workspace, Chat: req.Chat, InLoopy: req.Loopy})
	})
	mux.HandleFunc("POST /api/ipc/window/show", func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]any{
			"projects": []string{"/tmp/proj"},
			"chats": []map[string]any{
				{"id": "c1", "title": title, "workspace": "/tmp/proj", "model": "test-model", "running": running},
			},
		})
	})
	mux.HandleFunc("GET /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]any{
			"chat": map[string]any{"id": r.PathValue("id"), "title": title, "workspace": "/tmp/proj", "model": "test-model", "running": running},
			"items": []map[string]any{
				{"kind": "user", "text": "hello"},
				{"kind": "assistant", "text": "final answer"},
			},
		})
	})
	mux.HandleFunc("POST /api/send", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = core.ReadJSON(r, &body)
		mu.Lock()
		sentText, _ = body["text"].(string)
		running = true
		mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]string{"chat": "c1"})
		go func() {
			time.Sleep(40 * time.Millisecond)
			mu.Lock()
			running = false
			mu.Unlock()
			events.Broadcast("turn_end", TurnEndEvent{
				Chat:        "c1",
				Title:       title,
				Workspace:   "/tmp/proj",
				Ended:       "done",
				LastMessage: "all done!",
			})
		}()
	})
	mux.HandleFunc("POST /api/stop", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		running = false
		mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/chats/{id}/rename", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title string `json:"title"`
		}
		_ = core.ReadJSON(r, &body)
		mu.Lock()
		title = body.Title
		mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "title": title})
	})
	mux.HandleFunc("POST /api/approval-mode", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode string `json:"mode"`
		}
		_ = core.ReadJSON(r, &body)
		mu.Lock()
		mode = body.Mode
		mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/approve", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = core.ReadJSON(r, &body)
		mu.Lock()
		approved = body
		mu.Unlock()
		core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/ipc/events", func(w http.ResponseWriter, r *http.Request) {
		events.Serve(w, r)
	})

	srv, err := Start(t.TempDir(), mux)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	run := func(stdin string, args ...string) (int, string, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		full := append([]string{"--ipc", srv.EndpointPath()}, args...)
		code := RunCLI(full, strings.NewReader(stdin), &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// endpoint hides token by default
	if code, out, errOut := run("", "endpoint"); code != 0 || strings.Contains(out, srv.Endpoint().Token) {
		t.Fatalf("endpoint: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := run("", "endpoint", "--token"); code != 0 || !strings.Contains(out, srv.Endpoint().Token) {
		t.Fatalf("endpoint --token: code=%d out=%q", code, out)
	}

	// status --json
	if code, out, errOut := run("", "status", "--json"); code != 0 || !strings.Contains(out, `"approval_mode": "approval"`) {
		t.Fatalf("status --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// open --loopy
	if code, _, errOut := run("", "open", "--loopy"); code != 0 || !opened.Loopy {
		t.Fatalf("open --loopy: code=%d opened=%+v err=%q", code, opened, errOut)
	}

	// chat --text
	if code, out, errOut := run("", "chat", "c1", "--text"); code != 0 || strings.TrimSpace(out) != "final answer" {
		t.Fatalf("chat --text: code=%d out=%q err=%q", code, out, errOut)
	}

	// send via stdin + --wait
	if code, out, errOut := run("from stdin", "send", "--wait"); code != 0 || strings.TrimSpace(out) != "all done!" || sentText != "from stdin" {
		t.Fatalf("send --wait: code=%d out=%q sent=%q err=%q", code, out, sentText, errOut)
	}

	// rename
	if code, _, errOut := run("", "rename", "c1", "Renamed Title"); code != 0 || title != "Renamed Title" {
		t.Fatalf("rename: code=%d title=%q err=%q", code, title, errOut)
	}

	// mode
	if code, _, errOut := run("", "mode", "auto"); code != 0 || mode != "auto" {
		t.Fatalf("mode: code=%d mode=%q err=%q", code, mode, errOut)
	}

	// approve --deny --note
	if code, _, errOut := run("", "approve", "--deny", "--note", "not now", "ap-1"); code != 0 || approved["id"] != "ap-1" || approved["allow"] != false {
		t.Fatalf("approve: code=%d approved=%+v err=%q", code, approved, errOut)
	}

	// wait on already-idle chat returns immediately
	if code, out, errOut := run("", "wait", "c1", "--text"); code != 0 || strings.TrimSpace(out) != "final answer" {
		t.Fatalf("wait idle: code=%d out=%q err=%q", code, out, errOut)
	}

	// raw api call
	if code, out, errOut := run("", "api", "GET", "/api/ipc/status"); code != 0 || !strings.Contains(out, `"version":"0.4.0-test"`) {
		t.Fatalf("api GET: code=%d out=%q err=%q", code, out, errOut)
	}
}
