// SPDX-License-Identifier: MPL-2.0

package agent

// Internet outages. A run whose model can no longer be reached is not
// failed: it waits, for as long as it takes, and goes on from where it was
// once the model's server answers again.
//
//   - Noticed: a request or a stream with no byte for outageQuiet has its
//     server checked. Two failed checks in a row are an outage (one when
//     this device has no network at all): 6 to 14 seconds. A shorter cut is
//     left to TCP, which sends again what was lost by itself.
//   - Waited out: the server is asked every few seconds. Only a real HTTP
//     answer counts, so neither a router without internet nor a hotel's
//     sign-in page passes for its return.
//   - Proven: the task has resumed when the model sends something, not when
//     the network looks fine. Until then it is asked again (and a CLI
//     harness is nudged, then restarted: outage_harness.go).
//
// 1loop asks the model's own server; for Antigravity, whose servers it never
// contacts itself, Google's public address (agyCheckURL).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"1loop/internal/platform"
)

// Variables for the tests.
var (
	outageQuiet      = 5 * time.Second  // silence before the server is checked
	outageCheckLimit = 4 * time.Second  // one check
	outageEvery      = 2 * time.Second  // between two checks during an outage
	outageEverySlow  = 5 * time.Second  // the same, after its first minute
	outageNoteAfter  = 10 * time.Second // a shorter outage leaves no note in the chat
)

// errConnectionCut ends a request whose server can no longer be reached,
// long before TCP would give up on it.
var errConnectionCut = errors.New("the connection to the model was lost")

// netTarget is the server a run depends on.
type netTarget struct{ base string }

// agyCheckURL stands for Antigravity's servers, which 1loop never contacts
// itself (AgyTerms): Google's public address made to tell if a device is
// online.
var agyCheckURL = "https://www.gstatic.com/generate_204"

func outageTarget(cfg Config) netTarget {
	switch cfg.Provider {
	case "claudecode":
		if base := os.Getenv("ANTHROPIC_BASE_URL"); base != "" {
			return netTarget{base}
		}
		return netTarget{"https://api.anthropic.com"}
	case "antigravity":
		return netTarget{agyCheckURL}
	}
	base, _, err := Endpoint(Config{Provider: cfg.Provider, BaseURL: cfg.BaseURL, APIKey: "-"})
	if err != nil {
		return netTarget{}
	}
	return netTarget{base}
}

func (target netTarget) host() string {
	parsed, err := url.Parse(target.base)
	if err != nil {
		return ""
	}
	return parsed.Host
}

// local: a model on this computer or this network, whose outage is not
// the internet's.
func (target netTarget) local() bool {
	name, _, err := net.SplitHostPort(target.host())
	if err != nil {
		name = target.host()
	}
	if ip := net.ParseIP(strings.Trim(name, "[]")); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return !strings.Contains(name, ".") || strings.HasSuffix(name, ".local") || strings.HasSuffix(name, ".lan") || strings.HasSuffix(name, ".home.arpa")
}

// answeredHosts are the servers that answered since 1loop started.
var answeredHosts sync.Map

// worthWaiting tells a server that is out of reach from one that may not
// exist: a mistyped address, or a local server never started, is an error
// to show at once, not something to wait for.
func (target netTarget) worthWaiting() bool {
	switch target.host() {
	case "":
		return false
	case "chatgpt.com", "openrouter.ai", "api.anthropic.com", "www.gstatic.com":
		return true
	}
	if _, answered := answeredHosts.Load(target.host()); answered {
		return true
	}
	return !target.local() && noRoute()
}

// noRoute: this device has no way out at all (Wi-Fi off, cable unplugged).
// Connecting a UDP socket sends nothing; it only asks the routing table.
func noRoute() bool {
	for _, address := range []string{"192.0.2.1:9", "[2001:db8::1]:9"} {
		if conn, err := net.Dial("udp", address); err == nil {
			conn.Close()
			return false
		}
	}
	return true
}

// check asks the server for its headers over a new connection. connected
// says it was reached, TLS included; answered that it also sent an answer,
// whatever its status. A busy local server may connect and answer late.
func (target netTarget) check(ctx context.Context) (connected, answered bool) {
	ctx, cancel := context.WithTimeout(ctx, outageCheckLimit)
	defer cancel()
	var reached atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { reached.Store(true) }})
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, target.base, nil)
	if err != nil {
		return false, false
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		platform.Devf("net", "check %s: %v", target.host(), err)
		return reached.Load(), false
	}
	response.Body.Close()
	return true, true
}

// modelTransport carries the requests to the models. It is replaced after
// an outage: a connection from before it may look open and be dead.
var modelTransport atomic.Pointer[http.Transport]

func modelConnections() *http.Transport {
	if transport := modelTransport.Load(); transport != nil {
		return transport
	}
	modelTransport.CompareAndSwap(nil, http.DefaultTransport.(*http.Transport).Clone())
	return modelTransport.Load()
}

func renewModelConnections() {
	if old := modelTransport.Swap(http.DefaultTransport.(*http.Transport).Clone()); old != nil {
		old.CloseIdleConnections() // those of other chats' requests stay until they end
	}
}

// outageReport is what a run knows of its connection and tells the chat:
// the line under it at once, and notes when the outage lasts.
type outageReport struct {
	emit  emitter
	pause *PauseSignal

	mu    sync.Mutex
	quiet time.Time // the last byte before it was lost, when known
	since time.Time // when it was lost; zero while all is well
	noted bool      // the chat has a note about it
	stale bool      // the line under the chat no longer says it is lost
}

type outageContextKey struct{}

// withOutages lets the requests made under ctx wait an outage out. Without
// it (a settings page, a model list) they fail at once.
func withOutages(ctx context.Context, cfg Config, emit emitter) context.Context {
	return context.WithValue(ctx, outageContextKey{}, &outageReport{emit: emit, pause: cfg.Pause})
}

func outagesOf(ctx context.Context) *outageReport {
	report, _ := ctx.Value(outageContextKey{}).(*outageReport)
	return report
}

// lost says the connection is lost; again during an outage, it adds the
// chat's note once the outage has lasted.
func (report *outageReport) lost(target netTarget) {
	report.mu.Lock()
	started := report.since.IsZero()
	if started {
		report.since = time.Now()
		if !report.quiet.IsZero() {
			report.since = report.quiet
		}
	}
	report.quiet = time.Time{}
	since := report.since
	note := !report.noted && time.Since(since) >= outageNoteAfter
	report.noted = report.noted || note
	say := started || note || report.stale
	report.stale = false
	report.mu.Unlock()
	if started {
		platform.Devf("net", "outage: %s cannot be reached", target.host())
	}
	if note {
		report.emit("note", outageNote(target))
	}
	if say {
		report.emit("activity", offlineActivity(target, since))
	}
}

// silentSince tells when the last byte came, before a loss is reported.
func (report *outageReport) silentSince(at time.Time) {
	report.mu.Lock()
	report.quiet = at
	report.mu.Unlock()
}

// back says the server answers again; the model has yet to.
func (report *outageReport) back() {
	report.mu.Lock()
	report.stale = true // lost again before the model answered, it says so again
	report.mu.Unlock()
	report.emit("activity", Activity{State: "reconnect"})
}

// resumed is called on any sign of the model: only then is the outage over.
func (report *outageReport) resumed() {
	if report == nil {
		return
	}
	report.mu.Lock()
	since, noted := report.since, report.noted
	report.since, report.noted = time.Time{}, false
	report.mu.Unlock()
	if since.IsZero() {
		return
	}
	platform.Devf("net", "outage over after %s: the model answers", time.Since(since).Round(time.Second))
	if noted {
		report.emit("note", fmt.Sprintf("Connection back after %s: the task has resumed.", waitText(time.Since(since))))
	}
}

func (report *outageReport) down() bool {
	if report == nil {
		return false
	}
	report.mu.Lock()
	defer report.mu.Unlock()
	return !report.since.IsZero()
}

func offlineActivity(target netTarget, since time.Time) Activity {
	activity := Activity{State: "offline", Since: since}
	if target.local() {
		activity.Detail = target.host()
	}
	return activity
}

func outageNote(target netTarget) string {
	if target.local() {
		return "Connection lost: " + target.host() + " no longer answers. The task resumes by itself when it does."
	}
	return "Connection lost: no internet, or " + target.host() + " is down. The task resumes by itself when it is back."
}

// outageEvery's pace: quick at first, then lighter.
func outagePace(since time.Time) time.Duration {
	if time.Since(since) > time.Minute {
		return outageEverySlow
	}
	return outageEvery
}

// waitOutage is called when a request or a stream broke. If its server is
// out of reach, it waits until it answers and reports true: ask again. It
// reports false for any other failure, and an error when the user stopped
// or paused the run meanwhile.
func waitOutage(ctx context.Context, target netTarget, failure error) (bool, error) {
	report := outagesOf(ctx)
	if report == nil || !target.worthWaiting() {
		return false, nil
	}
	if !errors.Is(failure, errConnectionCut) {
		if connected, _ := target.check(ctx); connected {
			return false, ctx.Err()
		}
	}
	started := time.Now()
	for {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		report.lost(target)
		if _, answered := target.check(ctx); answered {
			break
		}
		if report.pause.asked() {
			return false, ErrPaused
		}
		if err := sleepContext(ctx, outagePace(started)); err != nil {
			return false, err
		}
	}
	platform.Devf("net", "%s answers again after %s", target.host(), time.Since(started).Round(time.Second))
	renewModelConnections()
	report.back()
	return true, nil
}

// connectionWatch follows one request, from its sending to the end of its
// answer, and cuts it when its server can no longer be reached.
type connectionWatch struct {
	target netTarget
	ctx    context.Context
	cancel context.CancelCauseFunc
	heard  atomic.Int64 // when the last byte came, in Unix nanoseconds
	local  atomic.Pointer[net.IP]
}

// watchConnection starts following a request made under the returned
// context. It returns nil outside a run.
func watchConnection(ctx context.Context, target netTarget) (context.Context, *connectionWatch) {
	if outagesOf(ctx) == nil {
		return ctx, nil
	}
	watch := &connectionWatch{target: target}
	watch.ctx, watch.cancel = context.WithCancelCause(ctx)
	watch.touch()
	go watch.run(outageQuiet, outageEvery/2)
	return httptrace.WithClientTrace(watch.ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		if address, ok := info.Conn.LocalAddr().(*net.TCPAddr); ok {
			watch.local.Store(&address.IP)
		}
	}}), watch
}

func (watch *connectionWatch) touch() { watch.heard.Store(time.Now().UnixNano()) }

func (watch *connectionWatch) stop() {
	if watch != nil {
		watch.cancel(nil)
	}
}

// run checks the server after each quiet time, and again after pause when
// a check failed.
func (watch *connectionWatch) run(quiet, pause time.Duration) {
	tick := time.NewTicker(max(quiet/10, time.Millisecond))
	defer tick.Stop()
	report := outagesOf(watch.ctx)
	failures, next := 0, time.Time{}
	for {
		select {
		case <-watch.ctx.Done():
			return
		case <-tick.C:
		}
		heard := watch.heard.Load()
		if time.Since(time.Unix(0, heard)) < quiet {
			failures = 0
			continue
		}
		if time.Now().Before(next) || !watch.target.worthWaiting() { // it may answer for the first time only now
			continue
		}
		if address := watch.local.Load(); address != nil && addressGone(*address) {
			report.silentSince(time.Unix(0, heard))
			platform.Devf("net", "the network changed under the request to %s", watch.target.host())
			watch.cancel(errConnectionCut)
			return
		}
		connected, _ := watch.target.check(watch.ctx)
		switch {
		case watch.heard.Load() != heard, connected:
			failures, next = 0, time.Now().Add(2*quiet)
		case failures == 0 && !noRoute():
			failures, next = 1, time.Now().Add(pause)
		default:
			report.silentSince(time.Unix(0, heard))
			watch.cancel(errConnectionCut)
			return
		}
	}
}

// addressGone: the address a connection left from is no longer this
// device's (another Wi-Fi, a VPN turned on or off): it will never hear
// from its server again.
func addressGone(address net.IP) bool {
	addresses, err := net.InterfaceAddrs()
	if err != nil || len(addresses) == 0 { // Android does not say
		return false
	}
	for _, one := range addresses {
		if network, ok := one.(*net.IPNet); ok && network.IP.Equal(address) {
			return false
		}
	}
	return true
}

// failure is err, or the cut that caused it.
func (watch *connectionWatch) failure(err error) error {
	if watch != nil && err != nil && errors.Is(context.Cause(watch.ctx), errConnectionCut) {
		return errConnectionCut
	}
	return err
}

// watchedBody is an answer being read under a connectionWatch.
type watchedBody struct {
	io.ReadCloser
	watch *connectionWatch
}

func (body watchedBody) Read(p []byte) (int, error) {
	n, err := body.ReadCloser.Read(p)
	if n > 0 {
		body.watch.touch()
	}
	if err != nil && err != io.EOF {
		err = body.watch.failure(err)
	}
	return n, err
}

func (body watchedBody) Close() error {
	body.watch.stop()
	return body.ReadCloser.Close()
}

// continueAfterOutage asks the model to go on. unfinished is the text it
// was writing when that text is not in its conversation.
func continueAfterOutage(unfinished string) Message {
	text := "[1loop] The connection was lost while you were answering, and is back. Go on with the user's request exactly where it stopped: do not start over, do not repeat what is already written or done, do not mention the connection. If a command or an edit was under way, check what it did before doing it again."
	if unfinished = strings.TrimSpace(unfinished); unfinished != "" {
		if letters := []rune(unfinished); len(letters) > 2000 {
			unfinished = "…" + string(letters[len(letters)-2000:])
		}
		text += "\nThe user already reads this unfinished text of yours; write only what comes after it:\n" + unfinished
	}
	return Message{Role: "user", Internal: true, Content: text}
}
