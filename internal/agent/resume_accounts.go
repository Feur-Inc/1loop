// SPDX-License-Identifier: MPL-2.0

package agent

// Which account a run goes on with at a usage limit: the accounts and models
// the user's plan allows (AutoResume), what is left on each, and the ones
// known to be at their limit, shared by every chat of this 1loop.

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// shareMargin is how much more, in points of percentage, another account
	// must have left before a shared chat goes to it.
	shareMargin = 5
	// unknownLeft stands for an account whose usage cannot be read.
	unknownLeft = -1
)

// ResumeLimitsFor is how old an account's usage may be to choose between
// accounts: a host answers Config.ResumeLimits from what it has till then.
const ResumeLimitsFor = 30 * time.Second

// Variables for the tests.
var (
	// resumeTick is how often a wait looks at the clock on the wall: one long
	// timer stops with the computer's sleep, and would end hours late.
	resumeTick = 10 * time.Second
	// resumeRecheck is how often a long wait reads the accounts' usage
	// again: a limit may be lifted before its time.
	resumeRecheck = 15 * time.Minute
	// limitBackoff is the first wait when an account refuses again right
	// after its reset, or does not say when it resets; each one doubles it.
	limitBackoff = 30 * time.Second
	// briefLimit is a limit waited out where it is: changing account costs
	// the conversation's cache, more than a minute or two.
	briefLimit = 2 * time.Minute
	// leastHold is the shortest wait at a limit whose reset is already past.
	leastHold = time.Second
	// homeCheckEvery is the shortest time between two looks at whether the
	// chat's own model has usage again, while another one works.
	homeCheckEvery = time.Minute
)

const (
	unknownReset    = 5 * time.Minute // the first wait without a reset time
	maxLimitBackoff = 30 * time.Minute
	probeTimeout    = 6 * time.Second
)

// limitHolds are the accounts at their limit, by connection and model: a
// chat that meets one tells the others, which then do not try it.
type limitHolds struct {
	mu    sync.Mutex
	byKey map[string]limitHold
}

type limitHold struct {
	until   time.Time
	strikes int // refusals in a row, each right after the last one's end
}

func holdKey(connectionID, model string) string { return connectionID + "\x00" + model }

// until is when the account has usage again, zero when nothing says it has
// none.
func (holds *limitHolds) until(key string, now time.Time) time.Time {
	holds.mu.Lock()
	defer holds.mu.Unlock()
	if hold := holds.byKey[key]; hold.until.After(now) {
		return hold.until
	}
	return time.Time{}
}

// refuse records that the account refused a request until reset (zero when
// the provider did not say) and returns when to try it again.
func (holds *limitHolds) refuse(key string, reset, now time.Time) time.Time {
	holds.mu.Lock()
	defer holds.mu.Unlock()
	if holds.byKey == nil {
		holds.byKey = map[string]limitHold{}
	}
	hold, known := holds.byKey[key]
	switch {
	case hold.until.After(now): // another chat met the same limit first
	case known && now.Sub(hold.until) < 2*time.Minute:
		hold.strikes++
	default:
		hold.strikes = 0
	}
	until := reset.Round(0) // the clock on the wall, which goes on while the computer sleeps
	least := now.Add(leastHold)
	switch {
	case reset.IsZero():
		least = now.Add(min(unknownReset<<min(hold.strikes, 8), maxLimitBackoff))
	case hold.strikes > 0:
		least = now.Add(min(limitBackoff<<min(hold.strikes-1, 8), maxLimitBackoff))
	}
	if until.Before(least) {
		until = least.Round(0)
	}
	if until.Before(hold.until) {
		until = hold.until
	}
	hold.until = until
	holds.byKey[key] = hold
	return until
}

// extend records what an account's usage says of a limit met or still to
// come: until is when it resets.
func (holds *limitHolds) extend(key string, until time.Time) {
	holds.mu.Lock()
	defer holds.mu.Unlock()
	if holds.byKey == nil {
		holds.byKey = map[string]limitHold{}
	}
	hold := holds.byKey[key]
	if until.After(hold.until) {
		hold.until = until.Round(0)
		holds.byKey[key] = hold
	}
}

// release forgets a limit that ended before its time.
func (holds *limitHolds) release(key string) {
	holds.mu.Lock()
	defer holds.mu.Unlock()
	delete(holds.byKey, key)
}

// ModelLeft is what is left of an account for a model, in percent (the
// tightest of the windows that limit it, -1 when none says), and when the
// last of its exhausted windows resets.
func (limits AccountLimits) ModelLeft(model string, now time.Time) (left float64, reset time.Time) {
	left = unknownLeft
	for _, window := range limits.Windows {
		if !window.appliesTo(model, limits.Windows) || !window.ResetAt.IsZero() && !window.ResetAt.After(now) {
			continue // another model's, or reset since it was read
		}
		remaining := window.Remaining()
		if left == unknownLeft || remaining < left {
			left = remaining
		}
		if remaining == 0 && window.ResetAt.After(reset) {
			reset = window.ResetAt
		}
	}
	return left, reset
}

// accountSignedOut says an account cannot run anything until the user signs
// in again, as opposed to usage that cannot be read just now.
func accountSignedOut(err error) bool {
	var refused *limitsHTTPError
	return errors.Is(err, errClaudeSignedOut) || errors.Is(err, errOpenAISignedOut) ||
		errors.Is(err, fs.ErrNotExist) && runtime.GOOS != "darwin" || // there, Claude Code's login is in the Keychain
		errors.As(err, &refused) && refused.Status == http.StatusUnauthorized
}

// resumeCandidate is an account and model a run may go on with.
type resumeCandidate struct {
	next    Config
	step    ResumeStep // for another model, how it receives the conversation
	same    bool       // the chat's own model, on this or another account
	current bool       // what the run uses now
	home    bool       // where a limit found the chat
	left    float64
	until   time.Time // when it has usage again, zero when it has some
	dead    bool      // it cannot run: signed out
}

func (candidate *resumeCandidate) key() string {
	return holdKey(candidate.next.ConnectionID, candidate.next.Model)
}

func (candidate *resumeCandidate) free() bool { return !candidate.dead && candidate.until.IsZero() }

// selectionOf is the chat's saved choice behind a run's configuration:
// Default stays Default there.
func selectionOf(cfg Config) Config {
	if cfg.presetSelection != nil {
		return *cfg.presetSelection
	}
	return cfg
}

// homeOf is where the chat goes back to, nil when it is there, or when the
// user chose something else since a limit moved it.
func homeOf(cfg Config) *ResumeHome {
	selected := selectionOf(cfg)
	if home := cfg.Home; home != nil && home.At == selected.ConnectionID && home.AtModel == selected.Model {
		return home
	}
	return nil
}

// ownAccounts are the accounts that can run the chat's own model with its
// own effort: the one it was on, then the others of the plan in their order.
func (run *resumeRun) ownAccounts(ctx context.Context, cfg Config) []*resumeCandidate {
	home := homeOf(cfg)
	connection, model, effort := cfg.ConnectionID, cfg.Model, cfg.Effort
	if home != nil {
		connection, model = home.ConnectionID, home.Model
		if home.Model != cfg.Model { // the same model keeps an effort changed since
			effort = home.Effort
		}
	}
	ids := []string{connection}
	if listed := run.plan.Accounts; slices.Contains(listed, connection) {
		for _, id := range listed {
			if id != connection {
				ids = append(ids, id)
			}
		}
	}
	var candidates []*resumeCandidate
	provider := "" // known once one of them is
	if model == cfg.Model {
		provider = cfg.Provider
	}
	for i, id := range ids {
		candidate := &resumeCandidate{same: true, home: i == 0, current: id == cfg.ConnectionID && model == cfg.Model}
		switch {
		case run.blocked[holdKey(id, model)]:
			continue
		case candidate.current:
			candidate.next = cfg
		case cfg.ResumeModel == nil:
			continue
		default:
			step := ResumeStep{Action: "switch", ConnectionID: id, Model: model, Effort: effort}
			if i == 0 && home != nil && home.Preset {
				step.Model, step.Effort = "default", home.PresetEffort
			}
			next, err := cfg.ResumeModel(ctx, step)
			if err != nil {
				continue // the account is gone or off, or does not offer the model
			}
			if i > 0 && (provider != "" && next.Provider != provider || next.Effort != effort && effort != "") {
				continue // not exactly the same model and effort
			}
			if effort == "" && i > 0 {
				next.Effort = ""
			}
			candidate.next = next
			if run.blocked[candidate.key()] { // Default, which is that model now
				continue
			}
		}
		if provider == "" {
			provider = candidate.next.Provider
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

// otherModels are the plan's other models, in order.
func (run *resumeRun) otherModels(ctx context.Context, cfg Config, own []*resumeCandidate) []*resumeCandidate {
	var candidates []*resumeCandidate
	known := func(key string) bool {
		return run.blocked[key] || slices.ContainsFunc(own, func(candidate *resumeCandidate) bool { return candidate.key() == key })
	}
	for _, step := range run.policy.Models() {
		key := holdKey(step.ConnectionID, step.Model)
		if known(key) {
			continue
		}
		if step.ConnectionID == cfg.ConnectionID && step.Model == cfg.Model {
			candidates = append(candidates, &resumeCandidate{next: cfg, step: step, current: true})
			continue
		}
		if cfg.ResumeModel == nil {
			continue
		}
		next, err := cfg.ResumeModel(ctx, step)
		if err != nil {
			if ctx.Err() == nil {
				run.emit("context_note", "Resume model unavailable: "+err.Error())
			}
			run.blocked[key] = true // said once
			continue
		}
		// Default is a model like another: what failed, or is there already,
		// goes by the model it stands for.
		candidate := &resumeCandidate{next: next, step: step}
		switch {
		case known(candidate.key()):
			continue
		case next.ConnectionID == cfg.ConnectionID && next.Model == cfg.Model:
			candidate.next, candidate.current = cfg, true
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

// measure reads what is left on each candidate: from the limits already met,
// else from the account's own usage. fresh reads the usage of those at their
// limit too, and frees the ones that have some again.
func (run *resumeRun) measure(ctx context.Context, candidates []*resumeCandidate, fresh bool) {
	var wait sync.WaitGroup
	for _, candidate := range candidates {
		now := time.Now()
		candidate.left = unknownLeft
		candidate.until = run.backend.holds.until(candidate.key(), now)
		if !candidate.until.IsZero() {
			candidate.left = 0
			if !fresh {
				continue
			}
		}
		if run.limits == nil || candidate.next.ConnectionID == "" {
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			probe, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			limits, err := run.limits(probe, candidate.next.ConnectionID)
			if err != nil {
				candidate.dead = accountSignedOut(err) && !candidate.current
				return // otherwise the account itself will say
			}
			left, reset := limits.ModelLeft(candidate.next.Model, time.Now())
			switch {
			case left == 0:
				if reset.IsZero() {
					reset = time.Now().Add(maxLimitBackoff)
				}
				run.backend.holds.extend(candidate.key(), reset)
				candidate.left, candidate.until = 0, run.backend.holds.until(candidate.key(), time.Now())
			case candidate.until.IsZero():
				candidate.left = left
			case left >= shareMargin: // lifted before its time
				run.backend.holds.release(candidate.key())
				candidate.left, candidate.until = left, time.Time{}
			}
		}()
	}
	wait.Wait()
}

// pickAccount is the account to use among those with usage: the first in the
// plan's order, or the one with the most left when they share the work.
func (run *resumeRun) pickAccount(candidates []*resumeCandidate, least float64) *resumeCandidate {
	var best *resumeCandidate
	for _, candidate := range candidates {
		if !candidate.free() || candidate.left != unknownLeft && candidate.left < least {
			continue
		}
		if best == nil || run.plan.Share && candidate.left > best.left {
			best = candidate
		}
	}
	return best
}

// firstBack is when the first of the candidates has usage again, zero when
// none will.
func firstBack(candidates []*resumeCandidate) (first time.Time) {
	for _, candidate := range candidates {
		if !candidate.dead && !candidate.until.IsZero() && (first.IsZero() || candidate.until.Before(first)) {
			first = candidate.until
		}
	}
	return first
}

// waitUntil waits for a time of the clock on the wall.
func waitUntil(ctx context.Context, until time.Time) error {
	until = until.Round(0)
	for {
		left := time.Until(until)
		if left <= 0 {
			return ctx.Err()
		}
		if err := sleepContext(ctx, min(left, resumeTick)); err != nil {
			return err
		}
	}
}

// carryClaudeSession gives the chat's last Claude Code session to the
// account of next, so that it goes on with the whole conversation as Claude
// Code itself kept it, not with a text of it. A session is a file of its
// account's folder, only ever added to: the copy keeps its name, and
// coming back brings the longer file back. false leaves the account its own
// session, which then reads what it missed.
func carryClaudeSession(next *Config) bool {
	id, _, _ := strings.Cut(next.Session, "@")
	login := sessionLogin(next.Session)
	if next.Provider != "claudecode" || !claudeHomeKey.MatchString(id) || login == "agy" {
		return false
	}
	if login == next.claudeLogin() {
		return true
	}
	home := ""
	if login != "" {
		if !claudeHomeKey.MatchString(login) {
			return false
		}
		home = filepath.Join(ClaudeAccountsDir(), login)
	}
	from, _ := filepath.Glob(filepath.Join(claudeDataDir(home), "projects", "*", id+".jsonl"))
	if len(from) != 1 {
		return false
	}
	to := filepath.Join(claudeDataDir(next.ClaudeHome), "projects", filepath.Base(filepath.Dir(from[0])), id+".jsonl")
	if !copyClaudeSession(from[0], to) {
		return false
	}
	mark := next.SessionMark
	next.SetClaudeSession(claudeSessionRef(next.ClaudeHome, id))
	next.SyncClaudeSession(mark)
	return true
}

func copyClaudeSession(from, to string) bool {
	source, err := os.Stat(from)
	if err != nil {
		return false
	}
	if target, err := os.Stat(to); err == nil && os.SameFile(source, target) {
		return true
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return false
	}
	data = data[:bytes.LastIndexByte(data, '\n')+1] // a line cut off by a stop is not an entry
	kept, err := os.ReadFile(to)
	switch {
	case err == nil && !bytes.HasPrefix(data, kept[:bytes.LastIndexByte(kept, '\n')+1]):
		return false // it went on by itself there: neither may be lost
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false
	}
	if len(data) == 0 || os.MkdirAll(filepath.Dir(to), 0o700) != nil {
		return false
	}
	tmp := to + ".1loop.tmp"
	defer os.Remove(tmp)
	return os.WriteFile(tmp, data, 0o600) == nil && os.Rename(tmp, to) == nil
}
