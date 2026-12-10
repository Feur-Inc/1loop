// SPDX-License-Identifier: MPL-2.0

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"1loop/internal/agent"
)

// lockCheckRecorder verifies server.mu is not held when the handler writes
// its HTTP response (slow network writes must not stall the server).
type lockCheckRecorder struct {
	*httptest.ResponseRecorder
	server       *headlessServer
	lockedOnHead bool
	lockedOnBody bool
}

func (r *lockCheckRecorder) WriteHeader(code int) {
	if !r.server.mu.TryLock() {
		r.lockedOnHead = true
	} else {
		r.server.mu.Unlock()
	}
	r.ResponseRecorder.WriteHeader(code)
}

func (r *lockCheckRecorder) Write(p []byte) (int, error) {
	if !r.server.mu.TryLock() {
		r.lockedOnBody = true
	} else {
		r.server.mu.Unlock()
	}
	return r.ResponseRecorder.Write(p)
}

func TestHandlersReleaseMutexBeforeWriting(t *testing.T) {
	s, _, _ := testServer(t)
	chat := &serverChat{
		ID:     "c1",
		Title:  "Chat 1",
		Config: agent.Config{Provider: "compatible", Model: "m1", Workspace: t.TempDir()},
		History: []agent.Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi"},
		},
		Items:      []agent.ChatItem{{ID: "i1", Kind: "user", Text: "hello"}},
		Todo:       &agent.TodoState{},
		Compaction: &agent.CompactionState{},
	}
	s.chats = append(s.chats, chat)

	cases := []struct {
		name    string
		handler http.HandlerFunc
		path    string
		id      string
	}{
		{"state", s.state, "/api/state", ""},
		{"chat", s.chat, "/api/chats/c1", "c1"},
		{"chatContext", s.chatContext, "/api/chats/c1/context", "c1"},
		{"compactions", s.compactions, "/api/chats/c1/compactions", "c1"},
		{"mentions", s.mentions, "/api/mentions?chat=c1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.id != "" {
				req.SetPathValue("id", tc.id)
			}
			rec := &lockCheckRecorder{ResponseRecorder: httptest.NewRecorder(), server: s}
			tc.handler(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, body = %s", tc.name, rec.Code, rec.Body.String())
			}
			if rec.lockedOnHead || rec.lockedOnBody {
				t.Fatalf("%s held server.mu during HTTP write (head=%v body=%v)", tc.name, rec.lockedOnHead, rec.lockedOnBody)
			}
		})
	}
}
