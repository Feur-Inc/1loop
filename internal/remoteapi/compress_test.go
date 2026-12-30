// SPDX-License-Identifier: MPL-2.0

package remoteapi

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"1loop/internal/core"
)

// A large JSON reply is compressed for a client elsewhere that takes it so,
// and only then; whatever is sent, the client reads the same.
func TestCompressedReplies(t *testing.T) {
	large := strings.Repeat("what a tool printed\n", 2000)
	routes := NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/large", "/app/large":
			core.WriteJSON(w, http.StatusOK, large)
		case "/api/small":
			core.WriteJSON(w, http.StatusOK, "token")
		case "/api/failed":
			core.WriteJSON(w, http.StatusConflict, large)
		case "/api/picture":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, large)
		case "/api/same":
			w.WriteHeader(http.StatusNotModified)
		}
	})).Handler
	const phone, here = "192.0.2.7:5000", "127.0.0.1:5000"
	for _, c := range []struct {
		path, from, accept, proxied string
		zipped                      bool
		status                      int
	}{
		{"/api/large", phone, "gzip", "", true, 200},
		{"/api/large", phone, "", "", false, 200},
		{"/api/large", here, "gzip", "", false, 200},
		{"/api/large", "[::1]:5000", "gzip", "", false, 200},
		{"/api/large", here, "gzip", "192.0.2.7", true, 200},
		{"/app/large", phone, "gzip", "", false, 200},
		{"/api/small", phone, "gzip", "", false, 200},
		{"/api/failed", phone, "gzip", "", false, 409},
		{"/api/picture", phone, "gzip", "", false, 200},
		{"/api/same", phone, "gzip", "", false, 304},
	} {
		request := httptest.NewRequest("GET", c.path, nil)
		request.RemoteAddr = c.from
		request.Header.Set("Accept-Encoding", c.accept)
		if c.proxied != "" {
			request.Header.Set("X-Forwarded-For", c.proxied)
		}
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, request)
		if recorder.Code != c.status {
			t.Errorf("%+v: status %d", c, recorder.Code)
		}
		body := recorder.Body.Bytes()
		if zipped := recorder.Header().Get("Content-Encoding") == "gzip"; zipped != c.zipped {
			t.Errorf("%+v: compressed %v", c, zipped)
		} else if zipped {
			if len(body) > len(large)/4 {
				t.Errorf("%+v: %d bytes for %d", c, len(body), len(large))
			}
			reader, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			body, _ = io.ReadAll(reader)
		}
		if strings.HasSuffix(c.path, "large") && len(body) < len(large) {
			t.Errorf("%+v: %d bytes read", c, len(body))
		}
	}
}

// An event reaches the phone when it is sent, not once the stream ends.
func TestEventsAreNotHeldBack(t *testing.T) {
	sent := make(chan struct{})
	server := httptest.NewUnstartedServer(nil)
	server.Config = NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.0.2.7:5000"
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n")
		w.(http.Flusher).Flush()
		<-sent
	}))
	inner := server.Config.Handler
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.0.2.7:5000"
		inner.ServeHTTP(w, r)
	})
	server.Start()
	defer server.Close()
	defer close(sent)
	response, err := http.Get(server.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if line, _ := bufio.NewReader(response.Body).ReadString('\n'); line != "data: first\n" {
		t.Fatalf("read %q", line)
	}
}
