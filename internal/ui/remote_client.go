// SPDX-License-Identifier: MPL-2.0

package ui

// The desktop's client for a headless 1loop server (see docs/SERVER.md): requests
// carry the paired token, and the server's certificate is checked against
// the fingerprint its console printed.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"1loop/internal/agent"
)

type serverAddress struct {
	URL         string `json:"url"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Token       string `json:"token,omitempty"`
	// LendBrowser lets the server use this computer's browser where it
	// has none (browser_lend.go). Off unless the user turns it on.
	LendBrowser bool `json:"lendBrowser,omitempty"`
}

type remoteClient struct {
	http    *http.Client
	address serverAddress
	traffic *remoteTraffic // for the developer log (remote_traffic.go)
}

func newRemoteClient(address serverAddress) (*remoteClient, error) {
	client, base, err := secureRemoteClient(address.URL, address.Fingerprint)
	if err != nil {
		return nil, err
	}
	address.URL = base
	return &remoteClient{http: client, address: address, traffic: &remoteTraffic{}}, nil
}

func (client *remoteClient) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return client.requestTagged(ctx, method, path, body, "")
}

// requestTagged is request asking for the body only if it is no longer the
// one tagged tag (If-None-Match); "" asks for it whatever it is.
func (client *remoteClient) requestTagged(ctx context.Context, method, path string, body any, tag string) (*http.Response, error) {
	var reader io.Reader
	kind := "application/json"
	if raw, ok := body.(io.Reader); ok { // a file sent as it is
		reader, kind = raw, "application/octet-stream"
	} else if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, client.address.URL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", kind)
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	if client.address.Token != "" {
		req.Header.Set("Authorization", "Bearer "+client.address.Token)
	}
	client.traffic.request(path)
	response, err := client.http.Do(req)
	if err != nil {
		return nil, err
	}
	response.Body = client.traffic.body(response.Body)
	if response.StatusCode == http.StatusNotModified { // asked with If-None-Match (snapshot)
		return response, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer response.Body.Close()
		var problem struct {
			Error   string
			Handoff *agent.HandoffPlan
		}
		json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&problem)
		if problem.Error == "" {
			problem.Error = response.Status
		}
		if problem.Handoff != nil {
			return nil, handoffRequired{problem.Error, *problem.Handoff}
		}
		return nil, remoteError{response.StatusCode, problem.Error}
	}
	return response, nil
}

// remoteError is a server's refusal: its message, and its HTTP status for
// the callers that tell them apart.
type remoteError struct {
	status  int
	message string
}

func (err remoteError) Error() string { return err.message }

func (client *remoteClient) json(ctx context.Context, method, path string, body, result any) error {
	response, err := client.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if result == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		return err
	}
	return readReply(response.Body, result)
}

// snapshot reads the state or a chat into result, unless the copy tagged
// tag is still the server's: changed is then false and result untouched.
// It returns the answer's ETag and the number of the server's last event
// before it (0 from a server older than #591, which has neither).
func (client *remoteClient) snapshot(ctx context.Context, path, tag string, result any) (changed bool, newTag string, seq uint64, err error) {
	response, err := client.requestTagged(ctx, "GET", path, nil, tag)
	if err != nil {
		return false, "", 0, err
	}
	defer response.Body.Close()
	seq, _ = strconv.ParseUint(response.Header.Get("X-1loop-Seq"), 10, 64)
	newTag = response.Header.Get("ETag")
	if response.StatusCode == http.StatusNotModified {
		return false, tag, seq, nil
	}
	if err := readReply(response.Body, result); err != nil {
		return false, "", 0, err
	}
	return true, newTag, seq, nil
}

// replyLimit is how much of a server's answer is read.
const replyLimit = 64 << 20

func readReply(body io.Reader, result any) error {
	limited := &io.LimitedReader{R: body, N: replyLimit}
	err := json.NewDecoder(limited).Decode(result)
	if err != nil && limited.N <= 0 {
		return fmt.Errorf("The server's answer is too long") // cut: "unexpected EOF" says nothing
	}
	return err
}

// secureRemoteClient trusts a self-hosted server by the fingerprint read
// from its console. No credentials go through an unverified TLS connection.
func secureRemoteClient(address, fingerprint string) (*http.Client, string, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(address), "/"))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, "", fmt.Errorf("Enter an HTTPS server address, such as https://192.168.1.20:47101")
	}
	settings := &tls.Config{MinVersion: tls.VersionTLS12}
	if fingerprint != "" {
		expected, err := hex.DecodeString(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(fingerprint), ":", "")))
		if err != nil || len(expected) != sha256.Size {
			return nil, "", fmt.Errorf("Enter the complete SHA-256 certificate fingerprint from the server console")
		}
		// Exact certificate pinning replaces CA/hostname validation for this
		// user-approved private server; it never falls back to accepting any cert.
		settings.InsecureSkipVerify = true
		settings.VerifyConnection = pinnedCertificate(expected)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = settings
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, parsed.String(), nil
}

// pinnedCertificate accepts exactly the certificate whose SHA-256 is
// expected. Its dates are not checked: the server's certificate is never
// renewed, since a new one would mean pairing every device again, and the
// pin already says which certificate this is (#517).
func pinnedCertificate(expected []byte) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return fmt.Errorf("Server sent no certificate")
		}
		actual := sha256.Sum256(state.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare(actual[:], expected) != 1 {
			return fmt.Errorf("Server certificate fingerprint changed; verify it on the server console")
		}
		return nil
	}
}

// handoffRequired is the server asking how the chat's new model receives
// the conversation, before it sends the message.
type handoffRequired struct {
	text string
	plan agent.HandoffPlan
}

func (required handoffRequired) Error() string { return required.text }
