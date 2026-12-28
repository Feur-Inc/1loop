// SPDX-License-Identifier: MPL-2.0

package agent

// Outages under Claude Code and Antigravity, which talk to their models
// themselves. Neither can be trusted to come back: cut in the middle of an
// answer, Claude Code stays silent for good, even once the internet is
// back; cut before it, it gives up after a few minutes of retries.
//
// harnessWatch follows such a turn from the outside. When its server
// answers again it leaves the harness a moment to go on by itself, then
// nudges it (the stuck request is interrupted, the model told to go on in
// the same session, whose background commands live on), and if nothing
// comes, has it restarted on its session (runThroughOutages).

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
)

// Variables for the tests.
var (
	resumeGrace  = 5 * time.Second  // for the harness to go on by itself
	resumeLimit  = 90 * time.Second // for the model to answer once told to go on
	restartPause = 2 * time.Second  // before a harness's restart; it doubles each time
)

const (
	maxNudges   = 5 // in a row, without a whole message or tool result between
	maxRestarts = 5 // the same
)

// errNotResumed: the connection is back but the harness stayed silent.
var errNotResumed = errors.New("The connection is back but the agent did not resume. Send a message to try again.")

type outageStep int

const (
	outageNothing outageStep = iota
	outageNudge              // tell the model to go on
	outageRestart            // end the harness: it did not answer the nudge
)

type harnessState int

const (
	harnessUp     harnessState = iota
	harnessDown                // its server is out of reach, or its turn ended on that
	harnessBack                // the server answers again; the harness may go on by itself
	harnessNudged              // told to go on; no answer yet
)

type harnessWatch struct {
	ctx      context.Context
	target   netTarget
	report   *outageReport
	state    harnessState
	heard    time.Time // the last sign of the model
	next     time.Time // when to check the server again
	deadline time.Time // harnessBack, harnessNudged
	since    time.Time // harnessDown
	failures int       // failed checks in a row
	nudges   int
	ended    bool // the harness's turn is over: it only waits to be told to go on
	suspect  bool // the harness says its connection fails: no need for silence first
	checking bool
	proven   bool         // its server is known to exist (answeredHosts)
	checks   chan [2]bool // connected, answered
}

func newHarnessWatch(ctx context.Context, cfg Config) *harnessWatch {
	return &harnessWatch{ctx: ctx, target: outageTarget(cfg), report: outagesOf(ctx), heard: time.Now(), checks: make(chan [2]bool, 1)}
}

// sign is called on anything that can only come from the model.
func (watch *harnessWatch) sign() {
	if !watch.proven {
		watch.proven = true
		answeredHosts.Store(watch.target.host(), true)
	}
	watch.heard, watch.suspect, watch.failures = time.Now(), false, 0
	watch.state, watch.ended = harnessUp, false
	watch.report.resumed() // also after a restart, whose watch is a new one
}

// progress is called on a whole message or a tool's result: the task moves.
func (watch *harnessWatch) progress() { watch.nudges = 0 }

// out says an outage is being handled: the harness must be left alone.
func (watch *harnessWatch) out() bool { return watch.state != harnessUp }

// turnFailed takes a turn the harness ended on a network failure: it will
// be told to go on once its server answers. It reports false when that was
// already done too many times for nothing, or for a server that may not exist.
func (watch *harnessWatch) turnFailed() bool {
	if watch.report == nil || watch.nudges >= maxNudges || !watch.target.worthWaiting() {
		return false
	}
	if watch.state != harnessDown {
		watch.down()
	}
	watch.ended = true
	watch.next = time.Now()
	if watch.nudges > 0 {
		watch.next = watch.next.Add(retryWait(watch.nudges, nil))
	}
	return true
}

func (watch *harnessWatch) down() {
	watch.state, watch.since, watch.failures, watch.suspect = harnessDown, time.Now(), 0, false
	watch.report.lost(watch.target)
}

func (watch *harnessWatch) check(now time.Time) {
	if watch.checking || now.Before(watch.next) {
		return
	}
	watch.checking = true
	go func() {
		connected, answered := watch.target.check(watch.ctx)
		watch.checks <- [2]bool{connected, answered}
	}()
}

// tick is called several times a second. waiting says the harness waits
// for its model, not for a tool or the user.
func (watch *harnessWatch) tick(now time.Time, waiting bool) outageStep {
	if watch.report == nil {
		return outageNothing
	}
	checked, connected, answered := false, false, false
	select {
	case result := <-watch.checks:
		watch.checking, checked, connected, answered = false, true, result[0], result[1]
	default:
	}
	switch watch.state {
	case harnessUp:
		if !waiting {
			watch.heard, watch.failures = now, 0
			return outageNothing
		}
		if !watch.suspect && now.Sub(watch.heard) < outageQuiet || !watch.target.worthWaiting() {
			return outageNothing
		}
		switch {
		case !checked:
		case connected:
			watch.failures, watch.suspect, watch.next = 0, false, now.Add(2*outageQuiet)
		case watch.failures == 0 && !noRoute():
			watch.failures, watch.next = 1, now.Add(outageEvery/2)
		default:
			watch.report.silentSince(watch.heard)
			watch.down()
			watch.next = now.Add(outageEvery)
			return outageNothing
		}
		watch.check(now)
	case harnessDown:
		watch.report.lost(watch.target) // its note, once it lasts
		if checked && answered {
			watch.report.back()
			if watch.ended {
				return watch.nudge(now)
			}
			watch.state, watch.deadline = harnessBack, now.Add(resumeGrace)
			return outageNothing
		}
		if checked {
			watch.next = now.Add(outagePace(watch.since))
		}
		watch.check(now)
	case harnessBack:
		if now.After(watch.deadline) {
			return watch.nudge(now)
		}
	case harnessNudged:
		if now.After(watch.deadline) {
			platform.Devf("net", "no answer to the nudge: restarting the agent")
			return outageRestart
		}
	}
	return outageNothing
}

func (watch *harnessWatch) nudge(now time.Time) outageStep {
	watch.nudges++
	watch.state, watch.deadline = harnessNudged, now.Add(resumeLimit)
	platform.Devf("net", "telling the agent to go on (%d)", watch.nudges)
	return outageNudge
}

// networkText says whether a harness's words tell of a connection that
// failed, and not of an answer from its provider.
func networkText(text string) bool {
	lower := strings.ToLower(text)
	for _, sign := range []string{
		"unable to connect", "connection error", "connection closed", "connection refused", "connection reset", "connection lost", "connection timed out",
		"connectionrefused", "failedtoopensocket", "econnre", "enotfound", "eai_again", "enetunreach", "ehostunreach", "etimedout", "epipe",
		"fetch failed", "socket hang up", "socket connection was closed", "request timed out", "network error", "network is unreachable", "network connection",
		"no route to host", "no such host", "dial tcp", "i/o timeout", "tls handshake", "unexpected eof", "stream idle timeout", "server misbehaving",
	} {
		if strings.Contains(lower, sign) {
			return true
		}
	}
	return false
}

// runThroughOutages runs a task to its end whatever happens to the
// connection. 1loop's own agent loop waits an outage out where it stands;
// a CLI harness that did not come back from one is restarted here, on its
// session, until its model answers.
func (backend *App) runThroughOutages(ctx context.Context, cfg Config, history []Message, inbox Inbox, emit emitter) error {
	if !CLIHarness(cfg.Provider) {
		return backend.runOnce(ctx, cfg, history, inbox, emit)
	}
	ctx = withOutages(ctx, cfg, emit)
	report, target := outagesOf(ctx), outageTarget(cfg)
	var mu sync.Mutex
	latest, session, moved := history, cfg.Session, false
	forward := func(kind string, value any) {
		mu.Lock()
		switch kind {
		case "history":
			latest = append([]Message(nil), value.([]Message)...)
		case "session":
			if id, ok := value.(string); ok {
				session = id
			}
		case "tool_result", "message_end":
			moved = true
		}
		mu.Unlock()
		emit(kind, value)
	}
	input := history
	for restarts := 0; ; restarts++ {
		err := backend.runOnce(ctx, cfg, input, inbox, forward)
		if err == nil || ctx.Err() != nil || errors.Is(err, ErrPaused) {
			return err
		}
		var limit *RateLimitError
		if errors.As(err, &limit) {
			return err
		}
		mu.Lock()
		if moved {
			restarts, moved = 0, false
		}
		mu.Unlock()
		if restarts >= maxRestarts {
			return err
		}
		if !errors.Is(err, errNotResumed) && !networkText(err.Error()) {
			// Words 1loop does not know: the server itself tells.
			if connected, _ := target.check(ctx); connected {
				return err
			}
		}
		if !target.worthWaiting() {
			return err
		}
		platform.Devf("net", "the agent ended on %q: restarting it once %s answers", err, target.host())
		report.lost(target)
		if sleepErr := sleepContext(ctx, restartPause<<restarts); sleepErr != nil {
			return sleepErr
		}
		if waited, waitErr := waitOutage(ctx, target, errConnectionCut); waitErr != nil {
			return waitErr
		} else if !waited {
			return err
		}
		mu.Lock()
		cfg.SetClaudeSession(session)
		input = append([]Message(nil), latest...)
		mu.Unlock()
		if len(input) > len(history) { // else the user's message is sent again as it was
			cfg.HandoffSummary, cfg.SessionMark = "", 0 // its session was told already
			unfinished := ""
			if last := input[len(input)-1]; last.Role == "assistant" && len(last.ToolCalls) == 0 {
				unfinished = last.Content // its session may not have it
			}
			input = append(input, continueAfterOutage(unfinished))
			emit("history", append([]Message(nil), input...))
		}
	}
}
