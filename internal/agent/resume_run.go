// SPDX-License-Identifier: MPL-2.0

package agent

// A run under the user's plan for usage limits (AutoResume): at each limit
// it goes on with the first account or model that has usage, or waits for
// the first that will, as many times as it takes.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const resumeText = "Continue the interrupted user request from the existing conversation and TODO. Do not repeat work already completed."

type resumeRun struct {
	backend *App
	policy  AutoResume
	plan    ResumePlan
	emit    emitter
	limits  func(ctx context.Context, connectionID string) (AccountLimits, error)
	blocked map[string]bool // what failed for another reason than usage, for this run
	// whole says the Claude Code session in use holds everything the chat
	// did: it ran it, or was carried over from the account that did.
	whole bool
}

// runWithResume retains the last emitted history; tool batches publish their
// results before another model request, so a retry continues from that point.
func (backend *App) runWithResume(ctx context.Context, cfg Config, history []Message, inbox Inbox, emit emitter) error {
	latest := append([]Message(nil), history...)
	var mu sync.Mutex
	session := cfg.Session
	produced := false // the model answered since the last change of account
	forward := func(kind string, value any) {
		mu.Lock()
		switch kind {
		case "history":
			latest = append([]Message(nil), value.([]Message)...)
		case "session":
			if id, ok := value.(string); ok {
				session = id
			}
		case "delta", "tool":
			produced = true
		}
		mu.Unlock()
		emit(kind, value)
	}
	policy := cfg.AutoResume.Upgrade(nil)
	run := &resumeRun{backend: backend, policy: policy, plan: *policy.Plan, emit: forward, limits: cfg.ResumeLimits, blocked: map[string]bool{}}
	host := cfg.Pause
	origin := cfg.ConnectionID
	cfg, latest = run.start(ctx, cfg, latest)
	moved := cfg.ConnectionID != origin // and has not answered yet
	session = cfg.Session
	retry := false
	for {
		if retry {
			run.syncSession(ctx, &cfg)
		}
		mu.Lock()
		input := append([]Message(nil), latest...)
		produced = false
		mu.Unlock()
		signal := NewPauseSignal()
		signal.host = host
		cfg.Pause = signal
		stopWatch := run.watchHome(ctx, cfg, signal)
		err := backend.runOnce(ctx, cfg, input, inbox, forward)
		stopWatch()
		cfg.Pause = host
		mu.Lock()
		current := append([]Message(nil), latest...)
		cfg.SetClaudeSession(session)
		answered := produced
		mu.Unlock()
		whole := run.whole // before this request
		run.whole = cfg.ClaudeSession() != "" && cfg.Provider == "claudecode"
		if err == nil {
			if CLIHarness(cfg.Provider) && cfg.Cache != nil {
				cfg.Cache.record(cfg, time.Now()) // its requests are its own: this is when it last made some
			}
			return nil
		}
		if ctx.Err() != nil {
			return err
		}
		var limit *RateLimitError
		var target *resumeCandidate
		ask := Message{Role: "user", Internal: true, Content: resumeText}
		switch {
		case errors.Is(err, ErrPaused):
			if host.asked() {
				return err
			}
			run.syncSession(ctx, &cfg)
			target = run.wayHome(ctx, cfg)
		case errors.As(err, &limit):
			run.syncSession(ctx, &cfg)
			run.backend.holds.refuse(holdKey(cfg.ConnectionID, cfg.Model), limit.Reset, time.Now())
			if len(limit.Cut) > 0 {
				ask.Content += "\nThe usage limit cut these tool calls off before they gave a result. They may have done part of their work: check before running them again.\n- " + strings.Join(limit.Cut, "\n- ")
			}
		case moved && !answered:
			// The account it just went to cannot run it (signed out, model
			// refused…): the others still can.
			run.blocked[holdKey(cfg.ConnectionID, cfg.Model)] = true
			run.note("%s could not go on: %s", accountName(cfg), FirstLine(err.Error()))
			// It may not even have read the message, which is then in no
			// Claude Code session: the next account is sent that message.
			run.whole = whole
			if last := len(current) - 1; last >= 0 && current[last].Role == "user" {
				ask, current = current[last], current[:last]
			}
		default:
			return err
		}
		if target == nil {
			var stop error
			if target, stop = run.next(ctx, cfg, err); stop != nil {
				return stop
			}
		}
		moved = false
		for !target.current {
			next, kept, moveErr := run.move(ctx, cfg, target, current, limitNews(cfg, target))
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if moveErr == nil {
				cfg, current, moved = next, kept, true
				mu.Lock()
				session = cfg.Session
				mu.Unlock()
				break
			}
			if full := (*RateLimitError)(nil); errors.As(moveErr, &full) { // its summary met a limit, which ends
				run.backend.holds.refuse(target.key(), full.Reset, time.Now())
			} else {
				run.blocked[target.key()] = true
			}
			forward("context_note", "Could not transfer context: "+moveErr.Error())
			if errors.Is(err, ErrPaused) { // it was at work, and still can be
				target = run.wayHome(ctx, cfg)
				continue
			}
			var stop error
			if target, stop = run.next(ctx, cfg, err); stop != nil {
				return stop
			}
		}
		// One limit after another: the first request to go on stands for all.
		if last := len(current) - 1; last < 0 || !current[last].Internal || !strings.HasPrefix(current[last].Content, ask.Content) {
			current = append(current, ask)
		}
		forward("history", current)
		retry = true
	}
}

// wayHome is what a run paused by watchHome goes on with: the chat's own
// model, or the one it is on when that has no usage again meanwhile.
func (run *resumeRun) wayHome(ctx context.Context, cfg Config) *resumeCandidate {
	own := run.ownAccounts(ctx, cfg)
	run.measure(ctx, own, false)
	if target := run.pickAccount(own, 0); target != nil {
		return target
	}
	return &resumeCandidate{next: cfg, current: true}
}

// next is what the run goes on with after a limit: at once when something
// has usage, else once something does. cause is what to return when the plan
// has nothing more to offer.
func (run *resumeRun) next(ctx context.Context, cfg Config, cause error) (*resumeCandidate, error) {
	fresh, told := false, time.Time{}
	for {
		own := run.ownAccounts(ctx, cfg)
		waits := run.policy.Waits()
		run.measure(ctx, own, fresh)
		if waits && len(own) > 1 && own[0].current && !own[0].until.IsZero() && time.Until(own[0].until) <= briefLimit {
			own = own[:1] // over in a moment: not worth another account
		}
		target := run.pickAccount(own, 0)
		back := firstBack(own)
		all := own
		if target == nil && (back.IsZero() || time.Until(back) > max(time.Duration(run.plan.Patience)*time.Minute, briefLimit) || !waits) {
			others := run.otherModels(ctx, cfg, own)
			run.measure(ctx, others, fresh)
			for _, candidate := range others { // always in order: they are not equals
				if candidate.free() {
					target = candidate
					break
				}
			}
			all = append(append([]*resumeCandidate(nil), own...), others...)
			back = firstBack(all)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if target != nil {
			if told.After(time.Now()) {
				run.emit("wait_over", false) // sooner than its note says
			}
			return target, nil
		}
		if !waits || back.IsZero() {
			return nil, cause
		}
		wait := time.Until(back)
		if longest := time.Duration(run.plan.MaxWait) * time.Minute; longest > 0 && wait > longest {
			run.emit("context_note", fmt.Sprintf("Usage comes back in %s, longer than your longest wait (%s): stopping here.", waitText(wait), waitText(longest)))
			return nil, cause
		}
		// A duration, not a clock time: the phone's engine runs in UTC. Each
		// client counts it down (LiveNoteText), and the line under the chat
		// says what it waits for (#758).
		if change := back.Sub(told); change < -time.Minute || change > time.Minute {
			if told.After(time.Now()) {
				run.emit("wait_over", true) // one note counts down at a time
			}
			told = back
			run.emit("wait_note", ChatItem{Kind: "note", Text: limitNote(waitedFor(cfg, own, all), wait), Until: back.UnixMilli()})
			run.emit("activity", Activity{State: "limit", Detail: cfg.Model, Until: back})
		}
		until := back
		if check := time.Now().Add(resumeRecheck).Round(0); check.Before(until) {
			until = check
		}
		if err := waitUntil(ctx, until); err != nil {
			run.emit("wait_over", true) // its note counts down no more
			return nil, err
		}
		fresh = !until.Equal(back)
	}
}

// waitedFor names what a wait note waits for: the model, with how many
// accounts are at their limit when there are several.
func waitedFor(cfg Config, own, all []*resumeCandidate) string {
	name := cfg.Model
	if len(own) > 0 {
		name = own[0].next.Model
	}
	switch others := len(all) - len(own); {
	case len(own) > 1 && others > 0:
		return fmt.Sprintf("%s (%d accounts) and %s", name, len(own), counted(others, "other model"))
	case len(own) > 1:
		return fmt.Sprintf("%s (%d accounts)", name, len(own))
	case others > 0:
		return name + " and " + counted(others, "other model")
	}
	return name
}

func counted(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func accountName(cfg Config) string {
	if cfg.ConnectionName != "" {
		return cfg.ConnectionName
	}
	return ProviderName(cfg.Provider)
}

// note is a note that names the user's accounts: for the user only, never
// for a model that reads the conversation.
func (run *resumeRun) note(format string, args ...any) {
	run.emit("wait_note", ChatItem{Kind: "note", Text: fmt.Sprintf(format, args...), Private: true})
}

// limitNews says why a run changes account or model at a limit.
func limitNews(cfg Config, target *resumeCandidate) string {
	switch {
	case target.home && target.same && target.next.Model == cfg.Model:
		return fmt.Sprintf("Back on %s: it has usage again.", accountName(target.next))
	case target.home && target.same:
		return fmt.Sprintf("Back on %s (%s): it has usage again.", target.next.Model, accountName(target.next))
	case target.same && target.next.Model == cfg.Model:
		return fmt.Sprintf("Usage limit reached on %s. Going on with %s: same model, same reasoning.", accountName(cfg), accountName(target.next))
	case target.same:
		return fmt.Sprintf("Back on %s, with %s.", target.next.Model, accountName(target.next))
	}
	return fmt.Sprintf("Usage limit reached on %s. Going on with %s (%s).", cfg.Model, target.next.Model, accountName(target.next))
}

// syncSession records that the Claude Code session in use has seen every
// item so far: resumed, it must not read its own work again as another's.
func (run *resumeRun) syncSession(ctx context.Context, cfg *Config) {
	if !run.whole || cfg.Recall == nil {
		return
	}
	if items, err := cfg.Recall(ctx); err == nil {
		cfg.SyncClaudeSession(len(items))
		run.emit("session_synced", nil)
	}
}

// move takes the conversation to another account or model.
func (run *resumeRun) move(ctx context.Context, cfg Config, target *resumeCandidate, history []Message, news string) (Config, []Message, error) {
	next := target.next
	next.AutoResume, next.ResumeModel, next.ResumeSwitched, next.ResumeLimits = cfg.AutoResume, cfg.ResumeModel, cfg.ResumeSwitched, cfg.ResumeLimits
	next.Pause, next.Move, next.Usage, next.Goal = cfg.Pause, cfg.Move, cfg.Usage, cfg.Goal
	next.InheritSession(cfg)
	next.Home = run.homeAfter(cfg, target)
	carried := carryClaudeSession(&next)
	var items []ChatItem
	if next.Recall != nil {
		var err error
		if items, err = next.Recall(ctx); err != nil {
			return cfg, nil, err
		}
	}
	plan := PlanHandoff(&cfg, next, history, items, cfg.Model, next.Model)
	choice := HandoffChoice{Mode: target.step.Handoff, Summarizer: "next", Level: target.step.Level}
	if choice.Mode == "" {
		choice.Mode = "as_is"
	}
	if choice.Mode == "summary" && choice.Level == "" {
		choice.Level = LevelEverything
	}
	if plan.Problem(choice) != "" { // too long as chosen: the most it can read
		for _, level := range plan.Levels {
			if LevelFits(plan.Window, level.Tokens) {
				choice.Mode, choice.Level = "summary", level.ID
				break
			}
		}
	}
	result, err := run.backend.ApplyHandoff(ctx, &cfg, next, history, choice, plan, run.emit)
	if err != nil {
		return cfg, nil, err
	}
	next.HandoffSummary, next.HandoffApplied = result.Summary, true
	run.whole = run.whole && carried
	if next.ResumeSwitched != nil {
		if err := next.ResumeSwitched(ctx, next); err != nil {
			return cfg, nil, err
		}
	}
	if news != "" {
		run.note("%s", news)
	}
	if !target.same || choice.Mode == "summary" {
		run.emit("context_note", result.Note)
	}
	return next, result.History, nil
}

// homeAfter is what the chat goes back to once it runs with target: where
// the first limit found it. Accounts that share the work have none, for the
// same model: each is as good as another.
func (run *resumeRun) homeAfter(cfg Config, target *resumeCandidate) *ResumeHome {
	home := homeOf(cfg)
	if target.home && target.same {
		return nil
	}
	var next ResumeHome
	if home != nil {
		next = *home
	} else {
		selected := selectionOf(cfg)
		next = ResumeHome{ConnectionID: cfg.ConnectionID, Model: cfg.Model, Effort: cfg.Effort}
		if selected.Model == "default" && selected.DefaultPreset {
			next.Preset, next.PresetEffort = true, selected.Effort
		}
	}
	if target.same && run.plan.Share {
		return nil
	}
	selected := selectionOf(target.next)
	next.At, next.AtModel = selected.ConnectionID, selected.Model
	return &next
}

// start chooses the account of a message before it is sent: back to the
// chat's own once it has usage again, away from one that is almost empty,
// and to the one with the most left for a chat that has nothing in cache.
func (run *resumeRun) start(ctx context.Context, cfg Config, history []Message) (Config, []Message) {
	if len(history) == 0 || cfg.HandoffApplied || cfg.selectionError != nil {
		return cfg, history // the user just chose, for this very message
	}
	if _, _, command := SlashCommand(history[len(history)-1].Content); command && CLIHarness(cfg.Provider) {
		return cfg, history // about the session it is typed in
	}
	home := homeOf(cfg)
	if home != nil && home.Model != cfg.Model && run.plan.Stay {
		home, cfg.Home = nil, nil
	}
	before := history[:len(history)-1]
	fresh := true // a new chat
	for _, message := range before {
		fresh = fresh && message.Internal
	}
	resting := cfg.Cache != nil && !cfg.Cache.snapshot().LastCall.IsZero() && !cacheWarm(cfg, time.Now())
	forked := cfg.ForkSession != "" && cfg.ClaudeSession() == "" // its first turn reads its parent's session
	share := run.plan.Share && (fresh || resting) && !forked
	if home == nil && !share && run.plan.Early == 0 {
		return cfg, history
	}
	own := run.ownAccounts(ctx, cfg)
	if len(own) < 2 && home == nil {
		return cfg, history
	}
	run.measure(ctx, own, false)
	var current *resumeCandidate
	for _, candidate := range own {
		if candidate.current {
			current = candidate
		}
	}
	early := max(float64(run.plan.Early), 1)
	target := run.pickAccount(own, early)
	news := ""
	switch {
	case target == nil || target.current || ctx.Err() != nil:
		return cfg, history
	case home != nil && (target.home || current == nil):
		news = limitNews(cfg, target)
	case current != nil && current.left != unknownLeft && current.left < early:
		news = fmt.Sprintf("%s has %.0f %% left: going on with %s, same model, same reasoning.", accountName(cfg), current.left, accountName(target.next))
	case share && current != nil && target.left != unknownLeft && current.left != unknownLeft && target.left-current.left >= shareMargin:
		if !fresh {
			news = fmt.Sprintf("Going on with %s, which has the most left (%.0f %%).", accountName(target.next), target.left)
		}
	default:
		return cfg, history
	}
	next, kept, err := run.move(ctx, cfg, target, before, news)
	if err != nil {
		return cfg, history // as if it had not been tried
	}
	out := append(append([]Message(nil), kept...), history[len(history)-1])
	run.emit("history", out)
	return next, out
}

// watchHome asks a run that goes on with another model to pause between two
// steps once the chat's own has usage again. The returned function ends it.
func (run *resumeRun) watchHome(ctx context.Context, cfg Config, signal *PauseSignal) func() {
	home := homeOf(cfg)
	if home == nil || home.Model == cfg.Model || run.plan.Stay || CanPause(cfg.Provider) != nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	watch := &resumeRun{backend: run.backend, policy: run.policy, plan: run.plan, emit: func(string, any) {}, limits: run.limits, blocked: map[string]bool{}}
	for key, value := range run.blocked {
		watch.blocked[key] = value
	}
	go func() {
		defer close(done)
		looked := time.Now().Round(0) // at the usage of those at their limit too
		for {
			own := watch.ownAccounts(ctx, cfg)
			now := time.Now().Round(0)
			back := looked.Add(resumeRecheck) // it may come back before its time
			for _, candidate := range own {
				// Zero, a limit that is over or was never met: worth a look
				// as soon as one is allowed.
				if until := run.backend.holds.until(candidate.key(), now); until.Before(back) {
					back = until
				}
			}
			if least := now.Add(homeCheckEvery); back.Before(least) {
				back = least
			}
			if waitUntil(ctx, back) != nil {
				return
			}
			early := time.Since(looked) >= resumeRecheck
			if early {
				looked = time.Now().Round(0)
			}
			watch.measure(ctx, own, early)
			if ctx.Err() == nil && watch.pickAccount(own, 1) != nil {
				signal.Ask()
				return
			}
		}
	}()
	return func() { cancel(); <-done }
}
