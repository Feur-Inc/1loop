// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"encoding/json"
	"slices"
	"time"
)

// StoppedCall is the error of a call that ended without a result: the user
// stopped the turn, or 1loop closed while it ran.
const StoppedCall = "Stopped"

// ApprovalEnd follows an "approval" event once the user answered, whatever
// the answer: the call it was about goes on from there.
type ApprovalEnd struct {
	ID string // the approval's
	At time.Time
}

// AskedRows are the rows waiting for an approval, by the approval's id:
// several can wait at once, each answered on its own.
type AskedRows struct{ rows map[string]int }

// Ask notes the row an approval is about, -1 for none.
func (asked *AskedRows) Ask(approval map[string]any, index int) {
	if asked.rows == nil {
		asked.rows = map[string]int{}
	}
	id, _ := approval["id"].(string)
	asked.rows[id] = index
}

// End is the row that goes on once an approval is answered, -1 when there is
// none, or when it waits for another one too.
func (asked *AskedRows) End(end ApprovalEnd, states map[int]string) int {
	index, ok := asked.rows[end.ID]
	delete(asked.rows, end.ID)
	if !ok || states[index] != "pending" {
		return -1
	}
	for _, other := range asked.rows {
		if other == index {
			return -1
		}
	}
	return index
}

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
	item.Open = false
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
	item.Failed, item.Millis, item.Open = StoppedCall, item.RunningFor(now), false
	item.Started, item.ranBefore, item.asking = 0, 0, false
}

// StopOpenCalls closes, in a chat read from the disk, the calls that had no
// result when 1loop closed, those that waited behind another one too. How
// long they ran is not known.
func StopOpenCalls(items []ChatItem) {
	for i := range items {
		if items[i].Open || items[i].Started != 0 {
			items[i].Failed, items[i].Started, items[i].Open = StoppedCall, 0, false
		}
	}
}

// AskingCall is the row of the call an approval is about, -1 for none: the
// one the engine names, else the one of the same tool and arguments, else the
// last one running, else the last one that waits for an answer already, else
// the last one that has no result yet. calls gives the rows by call ID, states
// their state.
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
	if tool, _ := approval["tool"].(string); tool != "" {
		args, _ := approval["args"].(json.RawMessage)
		key := mcpOutcomeKey(tool, args)
		for _, asking := range []bool{false, true} {
			for _, index := range open {
				if items[index].Tool == tool && items[index].asking == asking && mcpOutcomeKey(tool, json.RawMessage(items[index].Args)) == key {
					return index
				}
			}
		}
	}
	for _, asking := range []bool{false, true} {
		for _, index := range open {
			if items[index].Started != 0 && items[index].asking == asking {
				return index
			}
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

// askingForTool is askingFor for a call of 1loop's own MCP server, which
// knows the call's ID only when the engine gives it (Claude Code does): its
// tool and arguments tell the row otherwise.
func askingForTool(emit emitter, call, tool string, args json.RawMessage) emitter {
	return askingFor(func(kind string, value any) {
		if approval, ok := value.(map[string]any); ok && kind == "approval" {
			approval["tool"], approval["args"] = tool, args
		}
		emit(kind, value)
	}, call)
}
