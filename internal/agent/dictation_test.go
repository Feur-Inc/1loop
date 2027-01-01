// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// dictating is an app signed in to ChatGPT, whose transcription is answer.
func dictating(t *testing.T, answer http.HandlerFunc) (*App, Connection) {
	server := httptest.NewServer(answer)
	t.Cleanup(server.Close)
	savedURL, savedWait := transcribeURL, transcribeRetry
	transcribeURL, transcribeRetry = server.URL, time.Millisecond
	t.Cleanup(func() { transcribeURL, transcribeRetry = savedURL, savedWait })
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"account-1"}}`))
	auth := &openAIAuth{Account: openAIAccount{ClientID: openAIClientID, Expires: time.Now().Add(time.Hour),
		Tokens: openAITokens{Access: "the-token", ID: "x." + claims + ".x"}}}
	return &App{openAIProfiles: map[string]*openAIAuth{"abc": auth}}, Connection{Provider: "openai", AuthProfile: "abc", Dictation: true}
}

func TestTranscribeSendsTheRecording(t *testing.T) {
	app, conn := dictating(t, func(w http.ResponseWriter, r *http.Request) {
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		data, _ := io.ReadAll(file)
		if r.Method != "POST" || string(data) != "RIFFsound" || header.Filename != "dictation.wav" || header.Header.Get("Content-Type") != "audio/wav" {
			t.Errorf("%s %q as %q, %q", r.Method, data, header.Filename, header.Header)
		}
		if r.Header.Get("Authorization") != "Bearer the-token" || r.Header.Get("ChatGPT-Account-Id") != "account-1" || r.Header.Get("Originator") != "1loop" {
			t.Errorf("headers %v", r.Header)
		}
		io.WriteString(w, `{"text":" Corrige le test, s'il te plaît. ","asset_pointer":"x"}`)
	})
	if text, err := app.Transcribe(context.Background(), conn, []byte("RIFFsound")); err != nil || text != "Corrige le test, s'il te plaît." {
		t.Fatalf("got %q, %v", text, err)
	}
}

func TestTranscribeTriesAgainWhatMayPass(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		tries  int
		want   string
	}{
		{503, "", 3, "HTTP 503"},
		{429, "", 1, "limit"},
		{401, `{"detail":"Unauthorized"}`, 1, "Sign in again"},
		{400, `{"detail":{"code":"audio_too_short","message":"Audio too short"}}`, 1, ErrNothingHeard.Error()},
		{400, `{"detail":"Audio too short"}`, 1, ErrNothingHeard.Error()},
		{413, `{"detail":"Too big"}`, 1, "Too big"},
		{302, "", 1, "HTTP 302"}, // the token follows no redirect
		{200, `<html>`, 1, "no text"},
		{200, `{"text":"  "}`, 1, ErrNothingHeard.Error()},
	} {
		tries := 0
		app, conn := dictating(t, func(w http.ResponseWriter, r *http.Request) {
			tries++
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(test.status)
			io.WriteString(w, test.body)
		})
		_, err := app.Transcribe(context.Background(), conn, []byte("sound"))
		if err == nil || !strings.Contains(err.Error(), test.want) || tries != test.tries {
			t.Errorf("%d %s: %v after %d tries, want %q after %d", test.status, test.body, err, tries, test.want, test.tries)
		}
	}
	tries := 0
	app, conn := dictating(t, func(w http.ResponseWriter, r *http.Request) {
		if tries++; tries < 3 {
			w.WriteHeader(502)
			return
		}
		io.WriteString(w, `{"text":"ok"}`)
	})
	if text, err := app.Transcribe(context.Background(), conn, []byte("sound")); err != nil || text != "ok" {
		t.Fatalf("got %q, %v", text, err)
	}
}

func TestTranscribeStopsWhenCancelled(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	app, conn := dictating(t, func(w http.ResponseWriter, r *http.Request) {
		close(arrived) // a second try would close it twice
		<-release
	})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-arrived; cancel() }()
	if _, err := app.Transcribe(ctx, conn, []byte("sound")); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestDictationConnection(t *testing.T) {
	list := []Connection{{ID: "a", Provider: "claudecode", Dictation: true}, {ID: "b", Provider: "openai"}, {ID: "c", Provider: "openai", Dictation: true}}
	if conn, ok := DictationConnection(list); !ok || conn.ID != "c" {
		t.Fatalf("got %q, %v", conn.ID, ok)
	}
	if _, ok := DictationConnection(list[:2]); ok {
		t.Fatal("no account dictates")
	}
}
