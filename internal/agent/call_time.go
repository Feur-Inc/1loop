// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"slices"
	"time"
)

// StoppedCall is the error of a call that ended without a result: the user
// stopped the turn, or 1loop closed while it ran.
const StoppedCall = "Stopped"

// ApprovalEnd follows an "approval" event once the user answered, whatever
// the answer: the call it was about goes on from there.
type ApprovalEnd struct{ At time.Time }

// BeginCall notes when a call began to run ("tool_exec").
func (item *ChatItem) BeginCall(at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	item.Started, item.ranBefore, item.asking = at.UnixMilli(), 0, false
}

// AskCall stops a call's clock while the user is asked to approve it, or
// something it does (a subagent's command): that wait is not counted.
func (item *ChatItem) AskCall(now time.Time) {
	item.ranBefore = item.RunningFor(now)
	item.Started, item.asking = now.UnixMilli(), true
}

// ResumeCall starts the clock again after AskCall, where it was.
func (item *ChatItem) ResumeCall(at time.Time) {
	if item.asking {
		item.Started, item.ranBefore, item.asking = at.UnixMilli()-item.ranBefore, 0, false
	}
}

// RunningFor is how long a call has been running, in milliseconds: at least
// 1 once it began, 0 before, while it waits for an approval, and once over.
func (item ChatItem) RunningFor(now time.Time) int64 {
	if item.Started == 0 || item.asking {
		return 0
	}
	return max(1, now.UnixMilli()-item.Started)
}

// EndCall keeps a call's result and how long it ran.
func (item *ChatItem) EndCall(outcome ToolOutcome, now time.Time) {
	item.Text, item.Diff, item.Images, item.Millis = outcome.Output, outcome.Diff, outcome.Images, 0
	if outcome.Err != nil {
		item.Failed = outcome.Err.Error()
	}
	if outcome.Elapsed > 0 {
		item.Millis = max(1, outcome.Elapsed.Milliseconds())
		// An approval asked while the call ran is in what the engine
		// measured, not in the clock.
		if ran := item.RunningFor(now); ran > 0 {
			item.Millis = min(item.Millis, ran)
		}
	}
	item.Started, item.ranBefore, item.asking = 0, 0, false
}

// StopCall closes a call that will have no result.
func (item *ChatItem) StopCall(now time.Time) {
	item.Failed, item.Millis = StoppedCall, item.RunningFor(now)
	item.Started, item.ranBefore, item.asking = 0, 0, false
}

// StopOpenCalls closes, in a chat read from the disk, the calls that were
// running when 1loop closed. How long they ran is not known.
func StopOpenCalls(items []ChatItem) {
	for i := range items {
		if items[i].Started != 0 {
			items[i].Failed, items[i].Started = StoppedCall, 0
		}
	}
}

// AskingCall is the row of the call an approval is about, -1 for none: the
// one the engine names, else the last one running, else the last one that
// has no result yet. calls gives the rows by call ID, states their state.
func AskingCall(items []ChatItem, calls map[string]int, states map[int]string, approval map[string]any) int {
	id, _ := approval["call"].(string)
	if index, ok := calls[id]; ok && states[index] != "" {
		return index
	}
	open := []int{}
	for index := range states {
		open = append(open, index)
	}
	slices.Sort(open)
	slices.Reverse(open)
	for _, index := range open {
		if items[index].Started != 0 {
			return index
		}
	}
	if len(open) > 0 {
		return open[0]
	}
	return -1
}

// askingFor names, in the approvals asked through emit, the call they are
// about: several can be running.
func askingFor(emit emitter, call string) emitter {
	return func(kind string, value any) {
		if approval, ok := value.(map[string]any); ok && kind == "approval" {
			approval["call"] = call
		}
		emit(kind, value)
	}
}
