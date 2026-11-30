// SPDX-License-Identifier: MPL-2.0

package agent

import "testing"

// A model truly blocked answers the end check with its wrap_up (or a list
// update): that is no new work, and gets no new check. Real work does,
// up to a few checks a run, so the check can never come back forever.
func TestTodoCheckDoesNotLoopOnListCalls(t *testing.T) {
	cfg := Config{Todo: &TodoState{items: []TodoItem{{ID: "a", Text: "ship it", Status: "in_progress"}}}}
	var watch todoWatch
	watch.observe("Bash")
	if watch.endReminder(cfg) == "" {
		t.Fatal("no check after work, with a step open")
	}
	checks := 1
	for range 5 {
		watch.observe("mcp__1loop_todo__wrap_up")
		watch.observe("update_todo")
		watch.observe("mcp__1loop_todo__update_goal")
		if watch.endReminder(cfg) != "" {
			checks++
		}
	}
	if checks != 1 {
		t.Fatalf("%d checks for turns that only wrapped up", checks)
	}
	// New work brings the check back, but not without end.
	for range 10 {
		watch.observe("Bash")
		if watch.endReminder(cfg) != "" {
			checks++
		}
	}
	if checks != todoEndChecks {
		t.Fatalf("%d checks in the run, want %d: work brings it back up to the cap, no further", checks, todoEndChecks)
	}
}

// A turn that only writes its list and wraps up, with steps left open,
// still gets its first check: that is the "I make the list and stop" case.
// Its wrap_up after the check brings no new one.
func TestTodoCheckAfterListOnlyTurn(t *testing.T) {
	cfg := Config{Todo: &TodoState{items: []TodoItem{{ID: "a", Text: "ship it", Status: "in_progress"}}}}
	var watch todoWatch
	watch.observe("update_todo")
	watch.observe("mcp__1loop_todo__wrap_up")
	if watch.endReminder(cfg) == "" {
		t.Fatal("no check for a turn that only made its list and stopped")
	}
	watch.observe("mcp__1loop_todo__wrap_up")
	if watch.endReminder(cfg) != "" {
		t.Fatal("a new check after a wrap_up only")
	}
}
