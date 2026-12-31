// SPDX-License-Identifier: MPL-2.0

package agent

// What the line under a working chat says, the same on the desktop, the
// headless server and the phone: each state in words, and the usage limit
// waits counted down to the second.

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ActivityLabel is an activity in words, without the trailing "…". A
// usage limit wait says how long is left at now.
func ActivityLabel(activity Activity, now time.Time) string {
	switch activity.State {
	case "wait":
		return "Waiting for the model"
	case "think":
		return "Thinking"
	case "write":
		return "Writing"
	case "compact":
		return "Compacting the conversation"
	case "call":
		return CallLabel(activity.Tool, activity.Detail)
	case "question":
		return "Waiting for your answer"
	case "approval":
		if activity.Detail != "" {
			return "Waiting for your approval: " + activity.Detail
		}
		return "Waiting for your approval"
	case "background":
		if strings.HasSuffix(activity.Detail, "background tasks") {
			return "Waiting for " + activity.Detail
		}
		if activity.Detail != "" {
			return "Waiting for the background task “" + FirstLine(activity.Detail) + "”"
		}
		return "Waiting for the background task"
	case "limit":
		label := "Waiting for usage to come back"
		if activity.Detail != "" {
			label = "Waiting for usage on " + activity.Detail + " to come back"
		}
		if !activity.Until.IsZero() {
			label += ": " + Countdown(activity.Until.Sub(now)) + " left"
		}
		return label
	}
	return "Working"
}

// Countdown is a wait left, to the second: 45 s, 12 min 05 s, 2 h 21 min 05 s.
func Countdown(left time.Duration) string {
	seconds := int((left + time.Second - 1) / time.Second) // a started second still counts
	if seconds < 0 {
		seconds = 0
	}
	switch {
	case seconds < 60:
		return fmt.Sprintf("%d s", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%d min %02d s", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%d h %02d min %02d s", seconds/3600, seconds%3600/60, seconds%60)
}

// limitNote is the note a usage limit wait leaves in the chat. Its time is
// counted down where it is shown (LiveNoteText), from the item's Until.
func limitNote(model string, wait time.Duration) string {
	return fmt.Sprintf("Rate limit reached on %s. Waiting %s before continuing.", model, waitText(wait))
}

var limitWait = regexp.MustCompile(`Waiting (.+) before continuing\.$`)

// LiveNoteText is what a note says at now: a usage limit wait counts down
// to its end, then says when usage came back. Other notes say their text.
func LiveNoteText(item ChatItem, now time.Time) string {
	if item.Until == 0 || !limitWait.MatchString(item.Text) {
		return item.Text
	}
	until := time.UnixMilli(item.Until)
	if left := until.Sub(now); left > 0 {
		return limitWait.ReplaceAllString(item.Text, "Waiting "+Countdown(left)+" before continuing.")
	}
	return limitWait.ReplaceAllString(item.Text, "Usage came back at "+until.Local().Format("15:04")+".")
}

// EndLimitWait ends the last wait note of items now, before the time it
// counts down to, and returns its index, -1 for none: usage came back, or
// not when gone (the user's Stop, another time to wait for).
func EndLimitWait(items []ChatItem, now time.Time, gone bool) int {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Until != 0 && limitWait.MatchString(items[i].Text) {
			if items[i].Until <= now.UnixMilli() {
				return -1
			}
			items[i].Until = now.UnixMilli()
			if gone {
				items[i].Until, items[i].Text = 0, limitWait.ReplaceAllString(items[i].Text, "This wait has ended.")
			}
			return i
		}
	}
	return -1
}
