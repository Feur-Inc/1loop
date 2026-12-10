// SPDX-License-Identifier: MPL-2.0

package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to a running 1loop desktop instance over its local IPC socket.
type Client struct {
	Endpoint Endpoint
	Path     string
	http     *http.Client
	stream   *http.Client
}

// Connect loads endpointPath (or DefaultEndpointPath when empty) and returns a
// Client ready to issue authenticated requests.
func Connect(endpointPath string) (*Client, error) {
	if endpointPath == "" {
		var err error
		endpointPath, err = DefaultEndpointPath()
		if err != nil {
			return nil, err
		}
	}
	ep, err := ReadEndpoint(endpointPath)
	if err != nil {
		return nil, err
	}
	return NewClient(ep, endpointPath), nil
}

// NewClient constructs a Client for an explicit Endpoint.
func NewClient(ep Endpoint, endpointPath string) *Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, ep.Network, ep.Address)
		},
	}
	return &Client{
		Endpoint: ep,
		Path:     endpointPath,
		http:     &http.Client{Transport: transport, Timeout: 15 * time.Second},
		stream:   &http.Client{Transport: transport},
	}
}

// SetTimeout sets the per-request timeout for non-streaming calls.
func (c *Client) SetTimeout(d time.Duration) {
	if d > 0 {
		c.http.Timeout = d
	}
}

// APIError is an HTTP error returned by 1loop's IPC server.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

func (c *Client) baseURL(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return "http://1loop.local" + path
}

// DoRaw sends an authenticated HTTP request and returns the raw response body.
func (c *Client) DoRaw(ctx context.Context, method, path string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			reader = bytes.NewReader(v)
		case string:
			reader = strings.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			reader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL(path), reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Endpoint.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach 1loop (%s %s): %w", c.Endpoint.Network, c.Endpoint.Address, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		var problem struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &problem)
		msg := strings.TrimSpace(problem.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return nil, &APIError{Status: resp.StatusCode, Message: msg}
	}
	return data, nil
}

// Do sends an authenticated JSON request and decodes the JSON response into out.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	data, err := c.DoRaw(ctx, method, path, body)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// Status returns GET /api/ipc/status.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var st Status
	err := c.Do(ctx, http.MethodGet, "/api/ipc/status", nil, &st)
	return st, err
}

// Events subscribes to GET /api/ipc/events (with optional query filters) and
// invokes fn for every SSE frame until ctx is cancelled, the stream ends, or
// fn returns a non-nil error (return errStopStream to stop cleanly).
func (c *Client) Events(ctx context.Context, query url.Values, fn func(Event) error) error {
	path := "/api/ipc/events"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL(path), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Endpoint.Token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.stream.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach 1loop (%s %s): %w", c.Endpoint.Network, c.Endpoint.Address, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var problem struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &problem)
		return &APIError{Status: resp.StatusCode, Message: problem.Error}
	}
	return readSSE(resp.Body, fn)
}

var errStopStream = errors.New("stop stream")

func readSSE(r io.Reader, fn func(Event) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	var ev Event
	var dataLines []string
	flush := func() error {
		if len(dataLines) == 0 && ev.Event == "" {
			return nil
		}
		raw := strings.Join(dataLines, "\n")
		if ev.Event == "" {
			ev.Event = "message"
		}
		if json.Valid([]byte(raw)) {
			ev.Data = json.RawMessage(raw)
		} else {
			quoted, _ := json.Marshal(raw)
			ev.Data = quoted
		}
		err := fn(ev)
		ev = Event{}
		dataLines = dataLines[:0]
		return err
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				if errors.Is(err, errStopStream) {
					return nil
				}
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			ev.Event = value
		case "id":
			ev.ID = value
		case "data":
			dataLines = append(dataLines, value)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil && !errors.Is(err, errStopStream) {
		return err
	}
	return nil
}
