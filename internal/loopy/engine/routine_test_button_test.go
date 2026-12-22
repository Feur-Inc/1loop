// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"strings"
	"sync"
	"testing"

	"1loop/internal/loopy"
)

// systemText is what the model is told before the conversation.
func systemText(messages []heard) string {
	var all []string
	for _, m := range messages {
		if m.Role == "system" || m.Role == "developer" {
			all = append(all, m.text())
		}
	}
	return strings.Join(all, "\n")
}

// A routine the user runs with its button came to Loopy as a scheduled run at
// the wrong time, which nobody waits for: it took it for a mistake (#791).
func TestRoutineButtonTellsLoopy(t *testing.T) {
	routines := []loopy.Routine{
		{ID: "daily", Title: "Prices", Task: "Read the prices", When: "daily 08:00", On: true},
		{ID: "watch", Title: "Site", Task: "Check the site", When: "daily 08:00", Watch: true},
		{ID: "mail", Title: "Invoices", Task: "File the invoice", Trigger: "mail", Filter: "invoice"},
	}
	for _, routine := range routines {
		for _, button := range []string{"the page's", "the card's"} {
			t.Run(routine.ID+", "+button, func(t *testing.T) {
				var mu sync.Mutex
				var user, system string
				e, _ := wake(t, t.TempDir(), func(m []heard) any {
					mu.Lock()
					defer mu.Unlock()
					user, system = lastUser(m), systemText(m)
					return "done"
				})
				e.store.Lock()
				e.store.Routines = []loopy.Routine{routine}
				e.store.Unlock()
				if button == "the page's" {
					if err := e.RunRoutine(routine.ID); err != nil {
						t.Fatal(err)
					}
				} else {
					card := e.add(loopy.Message{From: "loopy", Card: &loopy.Card{Kind: "routine", Routine: routine.ID, Actions: []string{"Turn on", "Test now", "Discard"}}})
					if err := e.Answer(loopy.Answer{Message: card.ID, Answer: "Test now"}); err != nil {
						t.Fatal(err)
					}
				}
				until(t, "it ran", func() bool { mu.Lock(); defer mu.Unlock(); return e.idle() && user != "" })
				mu.Lock()
				defer mu.Unlock()
				if !strings.Contains(user, "The user pressed the button") || !strings.Contains(user, routine.Task) {
					t.Errorf("the model is not told of the button: %q", user)
				}
				if strings.Contains(user, "speak only if") || strings.Contains(system, "nobody is waiting") || !strings.Contains(system, "the user waits for it") {
					t.Errorf("the model is told nobody waits: %q\n%q", user, system[max(0, len(system)-300):])
				}
			})
		}
	}
}

// The schedule's runs stay Loopy's own.
func TestScheduledRoutineStaysItsOwn(t *testing.T) {
	var mu sync.Mutex
	var user, system string
	e, _ := wake(t, t.TempDir(), func(m []heard) any {
		mu.Lock()
		defer mu.Unlock()
		user, system = lastUser(m), systemText(m)
		return "done"
	})
	routine := loopy.Routine{ID: "watch", Title: "Site", Task: "Check the site", When: "daily 08:00", Watch: true, On: true}
	e.store.Lock()
	e.store.Routines = []loopy.Routine{routine}
	e.store.Unlock()
	e.start(routine, "schedule", "")
	until(t, "it ran", func() bool { mu.Lock(); defer mu.Unlock(); return e.idle() && user != "" })
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(user, "pressed the button") || !strings.Contains(user, "speak only if") || !strings.Contains(system, "nobody is waiting") {
		t.Errorf("%q\n%q", user, system)
	}
}

// An AutoLink the user runs says so when it wakes Loopy; its schedule's runs
// do not.
func TestAutoLinkButtonTellsLoopy(t *testing.T) {
	for why, told := range map[string]bool{"you": true, "schedule": false} {
		t.Run(why, func(t *testing.T) {
			var mu sync.Mutex
			var user, system string
			e, _ := wake(t, t.TempDir(), func(m []heard) any {
				mu.Lock()
				defer mu.Unlock()
				user, system = lastUser(m), systemText(m)
				return "done"
			})
			(&linkScript{e: e, link: loopy.AutoLink{ID: "grades", Name: "Grades"}, why: why}).wake("a new grade")
			until(t, "it ran", func() bool { mu.Lock(); defer mu.Unlock(); return e.idle() && user != "" })
			mu.Lock()
			defer mu.Unlock()
			if strings.Contains(user, "The user pressed the button") != told || strings.Contains(system, "nobody is waiting") == told {
				t.Errorf("%q\n%q", user, system[max(0, len(system)-300):])
			}
		})
	}
}
