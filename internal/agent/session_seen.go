// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"slices"

	"1loop/internal/core"
)

// sessionSeen follows what a harness's own session has read of the chat
// during a turn. The host moves the session's mark on each "session_synced"
// (HarnessMark): a turn stopped or cut off midway must move it too, or the
// next one tells the session its own work again, as if another model had
// done it: up to 1.8 million characters, compacted twice in a row.
type sessionSeen struct {
	emit emitter
	wait int // what a message sent needs before it is known to be read
}

const (
	seenAll      = iota // everything shown is in the session
	seenByAnswer        // the model's next words answer the message
	seenByStep          // a step or a turn ends first: the model is busy
)

// sent notes a message of the user given to the session, while the model
// works or not.
func (s *sessionSeen) sent(busy bool) {
	s.wait = max(s.wait, seenByAnswer)
	if busy {
		s.wait = seenByStep
	}
}

// step is the moment the model reads what was sent meanwhile: a tool's result
// in Claude Code, or the end of the turn before the last message's own.
func (s *sessionSeen) step() {
	s.wait = min(s.wait, seenByAnswer)
}

// answer is anything new from the model.
func (s *sessionSeen) answer() {
	if s.wait == seenByAnswer {
		s.wait = seenAll
	}
	s.sync()
}

func (s *sessionSeen) sync() {
	if s.wait == seenAll {
		s.emit("session_synced", nil)
	}
}

// beforeUnread is how many of the chat's items come before the last n
// messages of the user, which the session has not read.
func beforeUnread(items []ChatItem, n int) int {
	end := len(items)
	for i := len(items) - 1; i >= 0 && n > 0; i-- {
		if items[i].Kind == "user" {
			end = i
			n--
		}
	}
	return end
}

// meanwhile is what a resumed session has not seen of the chat, "" when it
// misses nothing said or done. After a handoff the user chose to send it
// whole, its size shown (PlanHandoff). Otherwise nobody asked for it: it
// takes no more than a recap.
func meanwhile(ctx context.Context, cfg Config, mark int) string {
	if mark <= 0 || cfg.Recall == nil {
		return ""
	}
	items, err := cfg.Recall(ctx)
	if err != nil {
		return ""
	}
	end := len(items)
	if end > 0 && items[end-1].Kind == "user" {
		end-- // the prompt itself
	}
	if mark >= end {
		return ""
	}
	missed := items[mark:end]
	if !slices.ContainsFunc(missed, func(item ChatItem) bool {
		return item.Kind == "user" || item.Kind == "assistant" || item.Kind == "tool"
	}) {
		return "" // only 1loop's own notes and errors
	}
	text := itemsText(missed)
	if !cfg.HandoffApplied {
		text = core.TruncateText(text, RecapBudget(cfg))
	}
	return "[Since your last turn in this chat, the user continued with another model. What happened meanwhile]\n" + text + "\n[End of what happened meanwhile]\n\n"
}
