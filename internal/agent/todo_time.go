// SPDX-License-Identifier: MPL-2.0

package agent

// The task list's total time: how long the agent worked on the whole list.
//
// It counts while a turn runs with a step in progress, once however many
// steps are. It stops between two turns, while the turn waits for the user
// (an approval, questions) or for a usage limit to pass, and while 1loop is
// closed. It belongs to the list, not to its steps: a step reopened or
// removed takes nothing back, one added goes on with the same total, and
// only an emptied list starts again from zero.

import (
	"context"
	"time"
)

// TodoTime is a task list's total time at a given moment.
type TodoTime struct {
	// Seconds is the time counted, the running stretch apart: that one
	// started at Since, nil while nothing is counted.
	Seconds float64
	Since   *time.Time
}

// Spent is the total at now, the running stretch included.
func (total TodoTime) Spent(now time.Time) time.Duration {
	spent := time.Duration(total.Seconds * float64(time.Second))
	if total.Since != nil && now.After(*total.Since) {
		spent += now.Sub(*total.Since)
	}
	return spent
}

// todoClock is what TodoState keeps to count its total, under its lock.
type todoClock struct {
	worked  time.Duration // the stretches that ended
	since   time.Time     // when the running one started, zero for none
	turns   int           // turns running
	waits   int           // what those turns wait for: the user, a usage limit
	unknown bool          // the list started before its total was counted: there is none to show
}

// tallyLocked closes the stretch being counted and starts the next one if
// the agent works on a step. It follows every change of the list, the turn
// or a wait, and says whether the clock started or stopped.
func (todo *TodoState) tallyLocked(now time.Time) bool {
	clock := &todo.clock
	ran := !clock.since.IsZero()
	if ran {
		clock.worked += max(0, now.Sub(clock.since))
		clock.since = time.Time{}
	}
	if clock.turns > 0 && clock.waits == 0 {
		for _, item := range todo.items {
			if item.Status == "in_progress" {
				clock.since = now
				break
			}
		}
	}
	return ran != !clock.since.IsZero()
}

// restartLocked forgets the total: what follows is a new list.
func (todo *TodoState) restartLocked() {
	todo.clock.worked, todo.clock.since, todo.clock.unknown = 0, time.Time{}, false
}

// Time is the list's total time, nil when there is none to show: no list,
// no step started yet, or a list older than this count.
func (todo *TodoState) Time() *TodoTime {
	if todo == nil {
		return nil
	}
	todo.mu.Lock()
	defer todo.mu.Unlock()
	clock := todo.clock
	if len(todo.items) == 0 || clock.unknown || clock.worked == 0 && clock.since.IsZero() {
		return nil
	}
	total := &TodoTime{Seconds: clock.worked.Seconds()}
	if !clock.since.IsZero() {
		total.Since = &clock.since
	}
	return total
}

// Seconds is the total to save beside the list, whose JSON stays the plain
// array older versions read. 0 is none.
func (todo *TodoState) Seconds() float64 {
	total := todo.Time()
	if total == nil {
		return 0
	}
	return total.Spent(time.Now()).Seconds()
}

// SetSeconds gives a list read again its saved total. Without one, a list
// with steps already started has no total: a part of it would mislead.
func (todo *TodoState) SetSeconds(seconds float64) {
	if todo == nil || seconds <= 0 {
		return
	}
	todo.mu.Lock()
	defer todo.mu.Unlock()
	todo.clock.worked, todo.clock.unknown = time.Duration(seconds*float64(time.Second)), false
}

// count applies a change to the clock and tells the views when it started
// or stopped.
func (todo *TodoState) count(emit emitter, change func(*todoClock)) {
	todo.mu.Lock()
	change(&todo.clock)
	changed := todo.tallyLocked(time.Now())
	todo.mu.Unlock()
	if changed {
		emit("todo", nil)
	}
}

// turn counts the time of a turn until the function returned is called.
func (todo *TodoState) turn(emit emitter) (end func()) {
	if todo == nil {
		return func() {}
	}
	todo.count(emit, func(clock *todoClock) { clock.turns++ })
	return func() { todo.count(emit, func(clock *todoClock) { clock.turns-- }) }
}

// todoWait stops the total of the turn's list while the turn waits, until
// the function returned is called.
func todoWait(ctx context.Context, emit emitter) (end func()) {
	todo, _ := ctx.Value(todoContextKey{}).(*TodoState)
	if todo == nil {
		return func() {}
	}
	todo.count(emit, func(clock *todoClock) { clock.waits++ })
	return func() { todo.count(emit, func(clock *todoClock) { clock.waits-- }) }
}
