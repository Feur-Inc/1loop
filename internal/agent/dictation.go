// SPDX-License-Identifier: MPL-2.0

package agent

// Dictation: speech to text with a connected ChatGPT account, whatever
// model the chat uses. It is the request behind the microphone button of
// ChatGPT's own desktop app: one audio file, one text back.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"1loop/internal/platform"
)

// transcribeURL is ChatGPT's transcription (a variable for the tests).
var transcribeURL = "https://chatgpt.com/backend-api/transcribe"

// transcribeRetry is the wait before the second try, doubled before the
// third and last.
var transcribeRetry = 500 * time.Millisecond

// ErrNothingHeard is a recording without any words.
var ErrNothingHeard = errors.New("Nothing was heard. Check the microphone, then try again.")

// DictationConnection is the ChatGPT account the user chose to dictate
// with. Its models may be off: it dictates all the same.
func DictationConnection(connections []Connection) (Connection, bool) {
	for _, conn := range connections {
		if conn.Provider == "openai" && conn.Dictation {
			return conn, true
		}
	}
	return Connection{}, false
}

// Transcribe writes down a WAV recording with conn's ChatGPT account. A
// connection cut or a busy server is tried again, twice.
func (backend *App) Transcribe(ctx context.Context, conn Connection, wav []byte) (string, error) {
	cfg, err := backend.openAIConfig(ctx, conn.Config(""))
	if err != nil {
		return "", err
	}
	// The time ChatGPT's app gives a recording of this size.
	ctx, cancel := context.WithTimeout(ctx, time.Minute+time.Duration(len(wav)/100)*time.Millisecond)
	defer cancel()
	for try, wait := 0, transcribeRetry; ; try, wait = try+1, wait*2 {
		text, again, err := transcribe(ctx, cfg, wav)
		if err == nil {
			return text, nil
		}
		if again && try < 2 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
				continue
			}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = errors.New("ChatGPT took too long to answer. Check the connection, then try again.")
		}
		return "", err
	}
}

// transcribe sends the recording once; again says a failure may pass.
func transcribe(ctx context.Context, cfg Config, wav []byte) (text string, again bool, err error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="dictation.wav"`},
		"Content-Type":        {"audio/wav"},
	})
	if err != nil {
		return "", false, err
	}
	part.Write(wav)
	if err = form.Close(); err != nil {
		return "", false, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", transcribeURL, &body)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("User-Agent", "1loop/"+openAIClientVersion)
	req.Header.Set("Originator", "1loop")
	if cfg.AccountID != "" {
		req.Header.Set("ChatGPT-Account-Id", cfg.AccountID)
	}
	if cfg.Residency != "" {
		req.Header.Set("x-openai-internal-codex-residency", cfg.Residency)
	}
	// The token goes to ChatGPT only: no redirect is followed.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", false, ctx.Err()
		}
		platform.Devf("dictation", "%v", err)
		return "", true, errors.New("ChatGPT could not be reached. Check your internet connection.")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", true, fmt.Errorf("ChatGPT's answer was cut off: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", transientDictation(resp.StatusCode), dictationProblem(resp.StatusCode, data)
	}
	var answer struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(data, &answer) != nil || answer.Text == nil {
		return "", false, errors.New("ChatGPT gave no text back.")
	}
	if text = strings.TrimSpace(*answer.Text); text == "" {
		return "", false, ErrNothingHeard
	}
	return text, false, nil
}

func transientDictation(status int) bool {
	switch status {
	case 408, 500, 502, 503, 504:
		return true
	}
	return false
}

// dictationProblem says what a refusal means for the user.
func dictationProblem(status int, body []byte) error {
	var refusal struct {
		Detail json.RawMessage `json:"detail"`
	}
	_ = json.Unmarshal(body, &refusal)
	var detail struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(refusal.Detail, &detail) != nil {
		_ = json.Unmarshal(refusal.Detail, &detail.Message)
	}
	switch {
	case detail.Code == "audio_too_short" || status == 400 && detail.Message == "Audio too short":
		return ErrNothingHeard
	case status == 401:
		return errors.New("ChatGPT refused this account. Sign in again in Settings → Models & accounts.")
	case status == 429:
		return errors.New("This ChatGPT account has reached its dictation limit for now. Try again later.")
	case transientDictation(status):
		return fmt.Errorf("ChatGPT does not answer right now (HTTP %d).", status)
	case detail.Message != "":
		return fmt.Errorf("ChatGPT refused the recording (HTTP %d): %s", status, detail.Message)
	}
	return fmt.Errorf("ChatGPT refused the recording (HTTP %d).", status)
}
