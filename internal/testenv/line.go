// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// The states of a ticket.
const (
	Waiting   = "waiting"
	Preparing = "preparing"
	Active    = "active"
	Cleaning  = "cleaning"
)

// ticket is a chat's place in the line of an environment, then its turn.
type ticket struct {
	ID      string    `json:"id"` // names its folder there, marks what it starts
	Env     string    `json:"env"`
	Chat    string    `json:"chat"`
	Title   string    `json:"title,omitempty"`
	Task    string    `json:"task,omitempty"`
	Minutes int       `json:"minutes"`
	State   string    `json:"state"`
	Asked   time.Time `json:"asked"`
	Since   time.Time `json:"since,omitzero"`
	Until   time.Time `json:"until,omitzero"`
	Queued  bool      `json:"queued,omitempty"` // it had to wait
	Used    bool      `json:"used,omitempty"`
	Warned  bool      `json:"warned,omitempty"`
	Resume  bool      `json:"resume,omitempty"` // a turn from before 1loop was closed
	Before  []string  `json:"before"`           // what was there (link.prepare); nil: not known, empty: nothing

	env     Environment // as they were when the turn began
	secrets Secrets
	idle    time.Time // since when the chat is at rest
	link    link
	ctx     context.Context // the turn's: its commands end with it
	cancel  context.CancelFunc
	running int           // commands and copies under way
	quiet   chan struct{} // closed once none is, while cleaning
	done    chan struct{} // closed once the ticket is gone
	cleaned error         // what the cleaning could not do
	asking  chan string   // Ask waits for what tell would say
	begun   bool          // something was done there: there is something to clean
}

// lockOwner is the ticket's name on the environment's lock.
func (manager *Manager) lockOwner(turn *ticket) string {
	return manager.instance + " " + turn.ID + " " + manager.label
}

// Start makes the line move, and takes up the turns the last run left. What
// was asked since Open is in line already.
func (manager *Manager) Start(host Host) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.started || manager.closed {
		return
	}
	manager.host, manager.started = host, true
	for _, turn := range manager.tickets { // the others wait
		switch turn.State {
		case Preparing:
			manager.work.Add(1)
			go manager.prepare(turn)
		case Cleaning:
			manager.work.Add(1)
			go manager.clean(turn)
		}
	}
	go manager.loop()
}

// Close stops the line. The turns keep their place and their time for the
// next start: closing 1loop must not wait for a machine.
func (manager *Manager) Close() {
	manager.mu.Lock()
	if manager.closed {
		manager.mu.Unlock()
		return
	}
	manager.closed = true // the line is saved at each change: nothing more to write
	var links []link
	for _, turn := range manager.tickets {
		if turn.link != nil {
			links = append(links, turn.link)
		}
	}
	manager.mu.Unlock()
	manager.cancel() // the commands under way end with their turn's context
	ended := make(chan struct{})
	go func() { manager.work.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
	}
	for _, link := range links {
		go link.close()
	}
}

func (manager *Manager) wake() {
	select {
	case manager.wakeUp <- struct{}{}:
	default:
	}
}

func (manager *Manager) loop() {
	for {
		manager.step()
		manager.mu.Lock()
		wait := time.Hour
		if len(manager.tickets) > 0 {
			wait = manager.time.poll
		}
		manager.mu.Unlock()
		select {
		case <-manager.ctx.Done():
			return
		case <-manager.wakeUp:
		case <-time.After(wait):
		}
	}
}

// step ends the turns that must, then gives the free environments to the
// next in line.
func (manager *Manager) step() {
	manager.mu.Lock()
	var ids []string
	for _, turn := range manager.tickets {
		if !slices.Contains(ids, turn.Chat) {
			ids = append(ids, turn.Chat)
		}
	}
	moves := manager.moves
	manager.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	asked := time.Now()
	chats := manager.host.Chats(ids) // may wait for the interface: not under the lock
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || chats == nil || manager.moves != moves {
		return
	}
	now := time.Now()
	for _, turn := range slices.Clone(manager.tickets) {
		if turn.State == Cleaning || turn.Asked.After(asked) {
			continue
		}
		chat, exists := chats[turn.Chat]
		waiting := slices.ContainsFunc(manager.tickets, func(other *ticket) bool { return other.Env == turn.Env && other.State == Waiting })
		switch {
		case !exists:
			manager.endLocked(turn, "its chat was deleted", tellNever)
			continue
		case !slices.Contains(manager.access[chat.Project], turn.Env):
			manager.endLocked(turn, "the user no longer lets this project use it", tellAlways)
			continue
		}
		if title := strings.TrimSpace(chat.Title); turn.Title != title {
			turn.Title = title
			manager.changedLocked(turn.Env)
		}
		if turn.State != Active {
			continue
		}
		if chat.Busy || turn.running > 0 {
			turn.idle = time.Time{}
		} else if turn.idle.IsZero() {
			turn.idle = now
		}
		switch {
		case now.After(turn.Until):
			manager.endLocked(turn, "its time was up", tellAlways)
		case !turn.idle.IsZero() && now.Sub(turn.idle) > manager.time.idle:
			manager.endLocked(turn, "the agent had stopped working", tellShown)
		case turn.Queued && !turn.Used && waiting && now.Sub(turn.Since) > manager.time.unused:
			manager.endLocked(turn, "it was not used and others wait", tellAlways)
		case !turn.Warned && turn.Until.Sub(now) < manager.time.warn && turn.Until.Sub(turn.Since) > 2*manager.time.warn:
			turn.Warned = true
			manager.saveLineLocked()
			manager.tell(turn, fmt.Sprintf("%d minutes left", int(manager.time.warn.Minutes())), "Renew it if you need longer, or finish and release it. At the end 1loop stops your commands there and deletes your folder.", false)
		}
	}
	for _, env := range manager.envs {
		if other := manager.busy[env.ID]; other != nil && now.Before(other.next) {
			continue
		}
		used := 0
		for _, turn := range manager.tickets {
			if turn.Env == env.ID && turn.State != Waiting {
				used++
			}
		}
		for _, turn := range manager.tickets {
			if used >= env.slots() {
				break
			}
			if turn.Env == env.ID && turn.State == Waiting {
				used++
				turn.State, turn.env, turn.secrets = Preparing, env, manager.secrets[env.ID]
				manager.saveLineLocked()
				manager.changedLocked(env.ID)
				manager.work.Add(1)
				go manager.prepare(turn)
			}
		}
	}
}

// What the agent hears of a turn's end.
type telling int

const (
	tellNever  telling = iota
	tellShown          // shown in the chat; an agent at rest is left at rest
	tellAlways         // an agent that was waiting is woken: it will not get it
)

// endLocked ends a ticket: a waiting one leaves the line, a turn is
// cleaned. Its commands stop at once.
func (manager *Manager) endLocked(turn *ticket, reason string, how telling) {
	if turn.State == Cleaning || !slices.Contains(manager.tickets, turn) {
		return
	}
	platform.Devf("testenv", "%s on %q ends: %s", turn.ID, turn.env.Name, reason)
	waiting := turn.State == Waiting
	manager.ended[turn.Chat+" "+turn.Env] = ending{reason: reason, at: time.Now()}
	if how != tellNever {
		what := "Your turn ended"
		if waiting {
			what = "You are no longer in line"
		}
		manager.tell(turn, what+": "+reason, "Do not use it any more. Request it again if you still need it.", how == tellAlways && turn.State != Active)
	} else if turn.asking != nil {
		turn.asking <- "Your request ended: " + reason
		turn.asking = nil
	}
	turn.cancel()
	if waiting {
		manager.removeLocked(turn)
		return
	}
	preparing := turn.State == Preparing
	turn.State = Cleaning
	if turn.running > 0 {
		turn.quiet = make(chan struct{})
	}
	manager.saveLineLocked()
	manager.changedLocked(turn.Env)
	if !preparing && manager.started { // else prepare sees the state, or Start
		manager.work.Add(1)
		go manager.clean(turn)
	}
}

func (manager *Manager) removeLocked(turn *ticket) {
	manager.tickets = slices.DeleteFunc(manager.tickets, func(other *ticket) bool { return other == turn })
	turn.cancel()
	close(turn.done)
	manager.saveLineLocked()
	manager.changedLocked(turn.Env, turn.Chat)
	manager.wake()
}

// changedLocked tells the host which chats show this environment.
func (manager *Manager) changedLocked(env string, more ...string) {
	if manager.host.Changed == nil {
		return
	}
	chats := more
	for _, turn := range manager.tickets {
		if turn.Env == env && !slices.Contains(chats, turn.Chat) {
			chats = append(chats, turn.Chat)
		}
	}
	go manager.host.Changed(chats)
}

// tell gives the ticket's agent a message; its first line is the chat's
// note.
func (manager *Manager) tell(turn *ticket, what, detail string, wake bool) {
	if turn.asking != nil {
		turn.asking <- strings.TrimSpace(fmt.Sprintf("“%s”: %s\n%s", turn.env.Name, what, detail))
		turn.asking = nil
		return
	}
	if manager.host.Tell == nil {
		return
	}
	go manager.host.Tell(turn.Chat, Message{Text: strings.TrimSpace(fmt.Sprintf("[Test environment “%s”: %s]\n%s", turn.env.Name, what, detail)), Wake: wake})
}

// errOther: the environment's lock is another 1loop's.
var errOther = errors.New("another 1loop uses it")

// prepare gives the environment to the ticket, or says why it cannot.
func (manager *Manager) prepare(turn *ticket) {
	defer manager.work.Done()
	reach, err := manager.open(turn.env, turn.secrets)
	var system string
	var before []string
	if err == nil {
		manager.mu.Lock()
		turn.link = reach
		manager.mu.Unlock()
		system, before, err = manager.reach(turn, reach)
	}
	manager.mu.Lock()
	if manager.closed { // it stays as it is for the next start
		manager.mu.Unlock()
		return
	}
	if turn.State == Cleaning { // ended meanwhile
		if !turn.Resume { // else what was there before the first run stays
			turn.Before = before
		}
		if !turn.begun && !turn.Resume {
			manager.removeLocked(turn)
			manager.mu.Unlock()
			if reach != nil {
				reach.close()
			}
			return
		}
		manager.mu.Unlock()
		manager.work.Add(1)
		manager.clean(turn)
		return
	}
	defer manager.mu.Unlock()
	if errors.Is(err, errOther) {
		turn.State, turn.Queued, turn.link = Waiting, true, nil
		if turn.asking != nil {
			turn.asking <- manager.standsLocked(turn)
			turn.asking = nil
		}
		if turn.Resume {
			turn.Resume = false
			manager.endLocked(turn, "another 1loop took it while this one was closed", tellAlways)
		}
		manager.saveLineLocked()
		manager.changedLocked(turn.Env)
		go reach.close()
		return
	}
	if err != nil {
		reason := turn.env.redact(turn.secrets, err.Error())
		platform.Devf("testenv", "%s: %q could not be prepared: %v", turn.ID, turn.env.Name, reason)
		manager.ended[turn.Chat+" "+turn.Env] = ending{reason: "it could not be prepared: " + reason, at: time.Now()}
		manager.tell(turn, "It could not be prepared", reason+"\nYou do not have it. Go on without it and say so to the user, or request it again later.", true)
		if !turn.begun && !turn.Resume {
			manager.removeLocked(turn)
			if reach != nil {
				go reach.close()
			}
			return
		}
		turn.cancel()
		turn.State = Cleaning
		manager.saveLineLocked()
		manager.changedLocked(turn.Env)
		manager.work.Add(1)
		go manager.clean(turn) // what was begun there, when it answers
		return
	}
	for i := range manager.envs {
		if manager.envs[i].ID == turn.Env {
			manager.envs[i].System = system
		}
	}
	turn.env.System = system
	trouble := manager.troubles[turn.Env]
	resumed := turn.Resume
	turn.State, turn.Resume = Active, false
	if !resumed {
		turn.Before = before
		turn.Since = time.Now()
		turn.Until = turn.Since.Add(time.Duration(turn.Minutes) * time.Minute)
	}
	manager.saveLineLocked()
	manager.changedLocked(turn.Env)
	manager.work.Add(1)
	go manager.keepLock(turn, reach)
	if !resumed {
		detail := manager.guideLocked(turn)
		if trouble != "" {
			detail += "\nThe turn before yours could not be cleaned: " + trouble + ". Tell the user."
		}
		manager.tell(turn, fmt.Sprintf("it is yours for %d minutes", turn.Minutes), detail, true)
	}
}

// guideLocked says how to use the environment, now that it is the agent's.
func (manager *Manager) guideLocked(turn *ticket) string {
	folder := turn.link.folder(turn.ID)
	text := fmt.Sprintf("%s. Yours until %s. Your folder, where commands start: %s", turn.env.System, turn.Until.Format("15:04"), folder)
	switch turn.env.System {
	case "Windows":
		text += "\nCommands run in PowerShell, which does not see the desktop: to open a window or take a screenshot, make a scheduled task whose name starts with " + turn.ID + ". Point APPDATA and LOCALAPPDATA to your folder for a program that keeps data."
	case "Android":
		text += "\nCommands run in the device's shell. A file an app must read goes in " + shared(turn.ID) + ". Use the adb action for install, uninstall, reverse and forward. Apps you install are uninstalled at the end; put back yourself any setting you change."
	default:
		text += "\nCommands run in a POSIX shell."
	}
	if turn.env.Kind == Docker && turn.env.Container == "" {
		text += " The container was made for you from " + turn.env.Image + " and is deleted at the end."
	} else {
		text += "\nKeep every file in your folder: at the end 1loop deletes it and stops what you started, nothing else."
	}
	if turn.env.Notes != "" {
		text += "\nThe user's notes on it: " + turn.env.Notes
	}
	return text + "\nRelease it as soon as you are done."
}

// reach connects, takes the lock and makes the turn's folder.
func (manager *Manager) reach(turn *ticket, reach link) (system string, before []string, err error) {
	ctx, me := turn.ctx, manager.lockOwner(turn)
	hook := turn.env.Before
	if turn.Resume {
		hook = "" // the turn goes on: the environment stays as it is
	}
	system, err = manager.take(ctx, turn, reach, me)
	if err != nil && hook == "" {
		for try := 0; try < 2 && err != nil && !permanent(err) && ctx.Err() == nil; try++ {
			pause(ctx, manager.time.connectWait)
			system, err = manager.take(ctx, turn, reach, me)
		}
	}
	if errors.Is(err, errOther) || permanent(err) {
		return system, nil, err
	}
	if hook != "" {
		// It may start the VM, or take it back to a snapshot: whatever was
		// connected and locked is to be done again.
		manager.mu.Lock()
		turn.begun = true
		manager.mu.Unlock()
		if err = manager.runHook(ctx, turn.env, hook); err != nil {
			return system, nil, fmt.Errorf("its “before” command failed: %w", err)
		}
		deadline := time.Now().Add(manager.time.boot)
		for {
			system, err = manager.take(ctx, turn, reach, me)
			if err == nil || permanent(err) || errors.Is(err, errOther) || ctx.Err() != nil || time.Now().After(deadline) {
				break
			}
			pause(ctx, manager.time.connectWait)
		}
	}
	if err != nil {
		return system, nil, err
	}
	manager.mu.Lock()
	left := slices.Clone(manager.leftover[turn.Env])
	manager.mu.Unlock()
	for _, old := range left {
		cleaning, cancel := context.WithTimeout(ctx, manager.time.clean)
		if err := reach.clean(cleaning, old, nil); err == nil {
			manager.mu.Lock()
			manager.leftover[turn.Env] = slices.DeleteFunc(manager.leftover[turn.Env], func(id string) bool { return id == old })
			if len(manager.leftover[turn.Env]) == 0 {
				delete(manager.leftover, turn.Env)
				delete(manager.troubles, turn.Env)
			}
			manager.mu.Unlock()
		}
		cancel()
	}
	preparing, cancel := context.WithTimeout(ctx, manager.time.prepare)
	defer cancel()
	before, err = reach.prepare(preparing, turn.ID)
	return system, before, err
}

// permanent: trying again would not help.
func permanent(err error) bool {
	var unknown *UnknownHostKey
	return errors.As(err, &unknown) || err != nil && (strings.Contains(err.Error(), "refused the sign-in") || strings.Contains(err.Error(), "is not installed on this computer"))
}

func pause(ctx context.Context, wait time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// take connects and takes the lock. One that another 1loop holds is taken
// over only once it stopped moving; one of this 1loop's own, from a turn it
// no longer has, at once.
func (manager *Manager) take(ctx context.Context, turn *ticket, reach link, me string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, manager.time.connect)
	defer cancel()
	system, err := reach.connect(ctx)
	if err != nil {
		return "", err
	}
	holder, err := reach.lock(ctx, me, "")
	if err != nil {
		return system, err
	}
	manager.mu.Lock()
	seen := manager.busy[turn.Env]
	if holder == "" {
		turn.begun = true
		delete(manager.busy, turn.Env)
		manager.mu.Unlock()
		return system, nil
	}
	if seen == nil || seen.holder != holder {
		seen = &foreign{holder: holder, since: time.Now()}
		manager.busy[turn.Env] = seen
	}
	seen.next = time.Now().Add(manager.time.busyRetry)
	gone := time.Since(seen.since) > manager.time.stale
	if words := strings.Fields(holder); len(words) > 1 && words[0] == manager.instance {
		// Two environments can be the same machine; else its turn is over.
		gone = !slices.ContainsFunc(manager.tickets, func(other *ticket) bool { return other.ID == words[1] && other.State != Waiting })
	}
	manager.mu.Unlock()
	if !gone {
		return system, errOther
	}
	if again, err := reach.lock(ctx, me, holder); err != nil {
		return system, err
	} else if again != "" { // somebody was faster
		return system, errOther
	}
	manager.mu.Lock()
	turn.begun = true
	delete(manager.busy, turn.Env)
	if words := strings.Fields(holder); len(words) > 1 && strings.HasPrefix(words[1], turnPrefix) && words[1] != turn.ID {
		manager.leaveLocked(turn.Env, words[1]) // its turn is cleaned like one of ours
	}
	manager.mu.Unlock()
	return system, nil
}

// leaveLocked keeps a turn to clean later.
func (manager *Manager) leaveLocked(env, turn string) {
	if !slices.Contains(manager.leftover[env], turn) {
		manager.leftover[env] = append(manager.leftover[env], turn)
	}
}

// keepLock shows, while the turn lasts, that this 1loop uses the
// environment. Without an answer it goes on: the machine may be restarting.
func (manager *Manager) keepLock(turn *ticket, reach link) {
	defer manager.work.Done()
	for count := 1; ; count++ {
		pause(turn.ctx, manager.time.beat)
		if turn.ctx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(turn.ctx, manager.time.connect)
		kept, err := reach.beat(ctx, manager.lockOwner(turn), count)
		cancel()
		if err != nil || kept || turn.ctx.Err() != nil {
			continue
		}
		reason := "another 1loop took it, as this one did not answer for a while"
		if turn.env.Kind == Docker && turn.env.Container == "" {
			reason = "its container stopped"
		}
		manager.mu.Lock()
		manager.endLocked(turn, reason, tellAlways)
		manager.mu.Unlock()
		return
	}
}

// runHook runs a before or after command on this computer.
func (manager *Manager) runHook(ctx context.Context, env Environment, command string) error {
	ctx, cancel := context.WithTimeout(ctx, manager.time.hook)
	defer cancel()
	var out lockedBuffer
	shell := platform.ShellCommand(ctx, command)
	shell.Env = append(shell.Environ(), "ONELOOP_ENVIRONMENT="+env.Name)
	shell.Stdout, shell.Stderr = &out, &out
	platform.PrepareProcess(shell)
	shell.Cancel = func() error { return platform.KillProcessTree(shell) }
	shell.WaitDelay = time.Second
	if err := shell.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return failure("on this computer", out.String(), err)
	}
	return nil
}

// clean ends a turn: nothing of it is left, then the next one can come. An
// environment another 1loop took meanwhile (this computer slept) is its own:
// nothing is touched there, it cleans what the turn left (take).
func (manager *Manager) clean(turn *ticket) {
	defer manager.work.Done()
	manager.mu.Lock()
	quiet, reach, before := turn.quiet, turn.link, turn.Before
	manager.mu.Unlock()
	if quiet != nil { // its commands are being stopped
		select {
		case <-quiet:
		case <-time.After(10 * time.Second):
		}
	}
	me := manager.lockOwner(turn)
	var err error
	if reach == nil {
		reach, err = manager.open(turn.env, turn.secrets)
	}
	reached, lost := false, false
	if err == nil {
		defer reach.close()
		for try := 0; try < 3 && manager.ctx.Err() == nil; try++ {
			if try > 0 {
				pause(manager.ctx, manager.time.cleanWait)
			}
			ctx, cancel := context.WithTimeout(manager.ctx, manager.time.clean)
			if _, err = reach.connect(ctx); err == nil {
				reached = true
				var holder string
				if holder, err = reach.lock(ctx, me, ""); err == nil && holder == "" {
					err = reach.clean(ctx, turn.ID, before)
				}
				lost = holder != ""
			}
			cancel()
			if err == nil || permanent(err) {
				break
			}
		}
	}
	if manager.ctx.Err() != nil {
		return // closing: done at the next start
	}
	if turn.env.After != "" && !lost {
		if hookErr := manager.runHook(manager.ctx, turn.env, turn.env.After); hookErr != nil {
			err = errors.Join(err, fmt.Errorf("its “after” command failed: %w", hookErr))
		}
	}
	if reached {
		ctx, cancel := context.WithTimeout(manager.ctx, manager.time.connect)
		if unlockErr := reach.unlock(ctx, me); unlockErr != nil { // taken back by its name next time
			platform.Devf("testenv", "%s: %v", turn.ID, unlockErr)
		}
		cancel()
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed {
		return
	}
	delete(manager.troubles, turn.Env)
	if lost {
		platform.Devf("testenv", "%s: %q is another 1loop's now: left as it is", turn.ID, turn.env.Name)
		manager.leaveLocked(turn.Env, turn.ID) // should the other one be gone too
	}
	if err != nil {
		turn.cleaned = errors.New(turn.env.redact(turn.secrets, err.Error()))
		platform.Devf("testenv", "%s: cleaning %q: %v", turn.ID, turn.env.Name, turn.cleaned)
		if _, exists := manager.envLocked(turn.Env); exists {
			manager.troubles[turn.Env] = turn.cleaned.Error()
			manager.leaveLocked(turn.Env, turn.ID)
		}
	}
	manager.removeLocked(turn)
}

const turnPrefix = "1loop-"

// ---------------------------------------------------------------------------
// What a chat does.

// findLocked is an environment the project may use, by its name or id.
func (manager *Manager) findLocked(project, name string) (Environment, error) {
	var names []string
	for _, env := range manager.envs {
		if !slices.Contains(manager.access[project], env.ID) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(name), env.Name) || name == env.ID {
			return env, nil
		}
		names = append(names, "“"+env.Name+"”")
	}
	if len(names) == 0 {
		return Environment{}, fmt.Errorf("This project has no test environment. The user chooses them in the project's menu → Test environments")
	}
	return Environment{}, fmt.Errorf("No test environment “%s” here. This project can use: %s", name, strings.Join(names, ", "))
}

func (manager *Manager) ticketLocked(chat, env string) *ticket {
	for _, turn := range manager.tickets {
		if turn.Chat == chat && turn.Env == env && turn.State != Cleaning {
			return turn
		}
	}
	return nil
}

// Request puts a chat in line for an environment. Asked again, it only
// says where the chat stands.
func (manager *Manager) Request(chat, project, name, task string, minutes int) (string, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	env, err := manager.findLocked(project, name)
	if err != nil {
		return "", err
	}
	if manager.closed { // before Start, the ticket waits for it
		return "", fmt.Errorf("1loop is closing")
	}
	if turn := manager.ticketLocked(chat, env.ID); turn != nil {
		return manager.standsLocked(turn), nil
	}
	if minutes < 0 || minutes > env.maxMinutes() {
		return "", fmt.Errorf("A turn on “%s” lasts from 1 to %d minutes", env.Name, env.maxMinutes())
	}
	if minutes == 0 {
		minutes = env.minutes()
	}
	turn := &ticket{ID: turnPrefix + core.Identifier()[:10], Env: env.ID, Chat: chat, Task: core.TruncateText(strings.Join(strings.Fields(task), " "), 200), Minutes: minutes, State: Waiting, Asked: time.Now(), env: env, done: make(chan struct{})}
	turn.ctx, turn.cancel = context.WithCancel(manager.ctx)
	taken := 0
	for _, other := range manager.tickets {
		if other.Env == env.ID {
			taken++
		}
	}
	turn.Queued = taken >= env.slots()
	manager.tickets = append(manager.tickets, turn)
	delete(manager.ended, chat+" "+env.ID)
	manager.saveLineLocked()
	manager.changedLocked(env.ID)
	manager.wake()
	return manager.standsLocked(turn), nil
}

// patience is how long Ask waits for a free environment to be ready.
const patience = 20 * time.Second

// Ask is Request, for an agent that waits a little: when the environment is
// free, the answer says it is ready, or why not, rather than a message later.
func (manager *Manager) Ask(ctx context.Context, chat, project, name, task string, minutes int) (string, error) {
	text, err := manager.Request(chat, project, name, task, minutes)
	if err != nil {
		return "", err
	}
	manager.mu.Lock()
	env, _ := manager.findLocked(project, name)
	turn := manager.ticketLocked(chat, env.ID)
	if turn == nil || turn.State == Active || turn.State == Waiting && turn.Queued || turn.asking != nil {
		manager.mu.Unlock()
		return text, nil
	}
	asking := make(chan string, 1)
	turn.asking = asking
	manager.mu.Unlock()
	select {
	case answer := <-asking:
		return answer, nil
	case <-ctx.Done():
	case <-time.After(patience):
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	select {
	case answer := <-asking: // meanwhile
		return answer, ctx.Err()
	default:
	}
	turn.asking = nil // a message will say it
	return manager.standsLocked(turn), ctx.Err()
}

// Holds says why a chat cannot use an environment now, nil when it can.
func (manager *Manager) Holds(chat, project, name string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	_, err := manager.turnLocked(chat, project, name)
	return err
}

// standsLocked says where a ticket stands, to its agent.
func (manager *Manager) standsLocked(turn *ticket) string {
	name := "“" + turn.env.Name + "”"
	switch turn.State {
	case Active:
		return name + " is yours. " + manager.guideLocked(turn)
	case Waiting:
		status := manager.statusLocked(turn)
		if status.Position > 1 || status.Ahead != "" {
			text := fmt.Sprintf("%s is taken: you are number %d in line", name, status.Position)
			if status.Ahead != "" {
				text += ", after " + status.Ahead
			}
			return text + ". 1loop tells you when it is yours: go on with other work, or end your turn if nothing is left to do meanwhile. Do not poll."
		}
	}
	return "1loop is preparing " + name + " and tells you when it is ready: go on with other work, or end your turn if nothing is left to do meanwhile. Do not poll."
}

// Renew makes a turn last minutes more from now. While others wait, a turn
// cannot last longer in all than the environment allows.
func (manager *Manager) Renew(chat, project, name string, minutes int) (string, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	turn, err := manager.turnLocked(chat, project, name)
	if err != nil {
		return "", err
	}
	env := turn.env
	if minutes == 0 {
		minutes = env.minutes()
	}
	if minutes < 0 || minutes > env.maxMinutes() {
		return "", fmt.Errorf("Renew it for 1 to %d minutes", env.maxMinutes())
	}
	until := time.Now().Add(time.Duration(minutes) * time.Minute)
	note := ""
	if slices.ContainsFunc(manager.tickets, func(other *ticket) bool { return other.Env == turn.Env && other.State == Waiting }) {
		if last := turn.Since.Add(time.Duration(env.maxMinutes()) * time.Minute); until.After(last) {
			until, note = last, " Others wait for it: it cannot last longer."
		}
	}
	if until.After(turn.Until) {
		turn.Until, turn.Warned = until, false
		manager.saveLineLocked()
		manager.changedLocked(turn.Env)
	}
	return fmt.Sprintf("“%s” is yours until %s.%s", env.Name, turn.Until.Format("15:04"), note), nil
}

// Release returns an environment, or leaves its line, and waits for the
// cleaning.
func (manager *Manager) Release(ctx context.Context, chat, project, name string) (string, error) {
	manager.mu.Lock()
	env, err := manager.findLocked(project, name)
	if err != nil {
		manager.mu.Unlock()
		return "", err
	}
	turn := manager.ticketLocked(chat, env.ID)
	if turn == nil {
		manager.mu.Unlock()
		return fmt.Sprintf("You do not have “%s” and are not in its line.", env.Name), nil
	}
	waiting := turn.State == Waiting
	manager.endLocked(turn, "you returned it", tellNever)
	manager.mu.Unlock()
	if waiting {
		return fmt.Sprintf("You left the line of “%s”.", env.Name), nil
	}
	select {
	case <-turn.done:
	case <-time.After(manager.time.clean):
		return fmt.Sprintf("“%s” is returned; 1loop is still cleaning it.", env.Name), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if turn.cleaned != nil {
		return fmt.Sprintf("“%s” is returned, but 1loop could not clean all of it: %v. It tries again before the next turn. Tell the user.", env.Name, turn.cleaned), nil
	}
	return fmt.Sprintf("“%s” is returned and clean.", env.Name), nil
}

// End is the user's Return or Leave on a ticket.
func (manager *Manager) End(id string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for _, turn := range manager.tickets {
		if turn.ID == id {
			reason := "the user took it back"
			if turn.State == Waiting {
				reason = "the user left it for this chat"
			}
			manager.endLocked(turn, reason, tellShown)
			return nil
		}
	}
	return fmt.Errorf("This turn is already over")
}

// Stopped: the user stopped the chat. It leaves the lines it waits in, or
// its turn would start it again later; what it has follows the idle rule.
func (manager *Manager) Stopped(chat string) {
	if manager == nil {
		return
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for _, turn := range slices.Clone(manager.tickets) {
		if turn.Chat == chat && (turn.State == Waiting || turn.State == Preparing) {
			manager.endLocked(turn, "the user stopped the chat", tellShown)
		}
	}
}

// turnLocked is the chat's turn on an environment, or why it has none.
func (manager *Manager) turnLocked(chat, project, name string) (*ticket, error) {
	env, err := manager.findLocked(project, name)
	if err != nil {
		return nil, err
	}
	turn := manager.ticketLocked(chat, env.ID)
	switch {
	case turn == nil:
		if last, ok := manager.ended[chat+" "+env.ID]; ok {
			return nil, fmt.Errorf("You no longer have “%s” since %s: %s. Request it again if you still need it", env.Name, last.at.Format("15:04"), last.reason)
		}
		return nil, fmt.Errorf("Request “%s” first", env.Name)
	case turn.State != Active:
		return nil, fmt.Errorf("Not yet: %s", manager.standsLocked(turn))
	case time.Now().After(turn.Until):
		return nil, fmt.Errorf("Your time on “%s” is up", env.Name)
	}
	return turn, nil
}

// use begins something on the chat's turn. ctx is cancelled when the turn
// ends; done must be called once it is over.
func (manager *Manager) use(parent context.Context, chat, project, name string) (turn *ticket, ctx context.Context, done func(), err error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if turn, err = manager.turnLocked(chat, project, name); err != nil {
		return nil, nil, nil, err
	}
	turn.Used, turn.idle = true, time.Time{}
	turn.running++
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(turn.ctx, cancel)
	return turn, ctx, func() {
		stop()
		cancel()
		manager.mu.Lock()
		defer manager.mu.Unlock()
		if turn.running--; turn.running == 0 && turn.quiet != nil {
			close(turn.quiet)
			turn.quiet = nil
		}
	}, nil
}

// explain is an error of the environment for the agent: why the turn ended,
// when that is what stopped the work, and no address.
func (manager *Manager) explain(turn *ticket, parent context.Context, err error) error {
	if err == nil {
		return nil
	}
	if turn.ctx.Err() != nil && parent.Err() == nil {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		if last, ok := manager.ended[turn.Chat+" "+turn.Env]; ok {
			return fmt.Errorf("Stopped: your turn on “%s” ended, %s", turn.env.Name, last.reason)
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var lost *ssh.ExitMissingError
	if errors.As(err, &lost) {
		return fmt.Errorf("The connection to “%s” was lost while this ran, so its result is unknown", turn.env.Name)
	}
	return errors.New(turn.env.redact(turn.secrets, err.Error()))
}

// Run starts a command in the turn's folder, which it returns.
func (manager *Manager) Run(parent context.Context, chat, project, name, command string, stdout, stderr io.Writer) (wait func() (int, error), folder string, err error) {
	turn, ctx, done, err := manager.use(parent, chat, project, name)
	if err != nil {
		return nil, "", err
	}
	begun, err := turn.link.start(ctx, turn.ID, command, stdout, turn.env.saying(stderr))
	if err != nil {
		done()
		return nil, "", manager.explain(turn, parent, err)
	}
	return func() (int, error) {
		code, err := begun()
		done()
		return code, manager.explain(turn, parent, err)
	}, turn.link.folder(turn.ID), nil
}

// remotePath is a path there: a relative one is in the turn's folder.
func (turn *ticket) remotePath(name string) string {
	folder := turn.link.folder(turn.ID)
	if turn.env.System == "Windows" {
		name = strings.ReplaceAll(name, "/", `\`)
		if len(name) > 1 && name[1] == ':' || strings.HasPrefix(name, `\`) {
			return name
		}
		return folder + `\` + name
	}
	if path.IsAbs(name) {
		return path.Clean(name)
	}
	return path.Join(folder, name)
}

// Inside tells whether a path given by the agent stays in the turn's
// folder, wherever that is: writing elsewhere is asked of the user.
func Inside(name string) bool {
	name = strings.ReplaceAll(name, `\`, "/")
	return name != "" && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "~") && !strings.Contains(name, ":") && path.Clean(name) != ".." && !strings.HasPrefix(path.Clean(name), "../")
}

// Send copies a file or a folder of this computer there; it returns where.
func (manager *Manager) Send(parent context.Context, chat, project, name, local, remote string) (string, error) {
	turn, ctx, done, err := manager.use(parent, chat, project, name)
	if err != nil {
		return "", err
	}
	defer done()
	target := turn.remotePath(remote)
	return target, manager.explain(turn, parent, turn.link.put(ctx, local, target))
}

// Fetch copies a file or a folder from there to this computer.
func (manager *Manager) Fetch(parent context.Context, chat, project, name, remote, local string) error {
	turn, ctx, done, err := manager.use(parent, chat, project, name)
	if err != nil {
		return err
	}
	defer done()
	return manager.explain(turn, parent, turn.link.get(ctx, turn.remotePath(remote), local))
}

// ADB runs one of adb's own commands for the turn's device.
func (manager *Manager) ADB(parent context.Context, chat, project, name string, args []string, stdout, stderr io.Writer) (int, error) {
	turn, ctx, done, err := manager.use(parent, chat, project, name)
	if err != nil {
		return -1, err
	}
	defer done()
	device, ok := turn.link.(adbLink)
	if !ok {
		return -1, fmt.Errorf("“%s” is not an Android device", turn.env.Name)
	}
	code, err := device.adb(ctx, args, stdout, turn.env.saying(stderr))
	return code, manager.explain(turn, parent, err)
}
