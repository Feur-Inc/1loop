// SPDX-License-Identifier: MPL-2.0

package agent

// Converting a subchat to a normal chat: the user takes it out of its
// parent's hands, at work or not. The chat keeps everything it has (its
// turn, what waits in it, its folder and branch, its own subchats) and only
// loses its link: its parent no longer lists, stops or hears of it. The
// parent's agent is told, so it does not wait for a report that never comes.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DetachAction is the action's name in the menus and on its button.
const DetachAction = "Convert to normal chat"

// detachedNote starts the note a converted chat shows.
const detachedNote = "Converted to a normal chat"

// DetachedNote is the note a converted chat shows: parent is the title of
// the chat that managed it, "" when that one was deleted.
func DetachedNote(parent string) string {
	if parent == "" {
		return detachedNote
	}
	return detachedNote + ": “" + SubchatTitle(parent) + "” no longer manages it"
}

// IsDetachedNote says whether a note is DetachedNote's.
func IsDetachedNote(text string) bool { return strings.HasPrefix(text, detachedNote) }

// ReportDue says whether a report of a subchat is still to reach its
// parent: its turn reports there, or it works and its last word was a
// failure (Owed), or background work under it (a task, a subchat of its
// own) will wake it, and that turn reports.
func (link *SubchatLink) ReportDue(reportTo []string, running, background bool) bool {
	return link != nil && (slices.Contains(reportTo, link.Parent) || running && link.Owed() || background)
}

// WithoutReportTo is reportTo without the chat id.
func WithoutReportTo(reportTo []string, id string) []string {
	return slices.DeleteFunc(slices.Clone(reportTo), func(other string) bool { return other == id })
}

// DetachedNotice tells a parent's agent that the user converted its subchat
// sender to a normal chat. working: the chat goes on with its task.
func DetachedNotice(sender ChatSender, info SubchatInfo, working bool) Message {
	sender.Report = true
	var text strings.Builder
	fmt.Fprintf(&text, "[Subchat %s “%s” was converted to a normal chat by the user]\n", sender.ID, sender.Title)
	text.WriteString("It is no longer your subchat: the user looks after it from now on. ")
	if working {
		text.WriteString("It goes on with its task, but no report of it will reach you: do not wait for one, and do not do its work again. ")
	} else {
		text.WriteString("No report of it will reach you any more. ")
	}
	text.WriteString("The subchat tool no longer lists or stops it; the chats tool reaches it as any other chat. Go on with what does not depend on it, and tell the user what does.\n")
	text.WriteString(subchatPlace(info))
	return Message{Role: "user", Internal: true, From: &sender, Content: strings.TrimSpace(text.String())}
}

// NoSubchat is the subchat tool's error for an id that is none of the
// chat's subchats.
func NoSubchat(id string) error {
	return fmt.Errorf("No subchat %s here: the user may have converted it to a normal chat (the chats tool then lists it) or deleted it. Do not wait for its report", id)
}

// ErrNoParent answers a chat that asks for its parent and has none: a
// subchat converted while its agent works believes it still has one.
var ErrNoParent = errors.New("This chat has no parent conversation: it is a normal chat, which the user looks after. Ask the user here instead")

// DetachWarning is what converting the subchat title changes, asked before
// it is done: parent is its parent's title, "" when that one was deleted;
// queued, it waits for its turn to start; subchats, how many are under it.
func DetachWarning(title, parent string, running, queued bool, subchats int) string {
	if parent == "" {
		return fmt.Sprintf("“%s” becomes a chat of its own. The chat that started it was deleted, so nothing else changes.", title)
	}
	text := fmt.Sprintf("“%s” becomes a chat of its own. The agent of “%s” can no longer follow it or stop it, and will not get its report.", title, parent)
	switch {
	case queued:
		text += "\n\nIt waits in the queue: it will start right away."
	case running:
		text += "\n\nIts work goes on without a break."
	}
	switch {
	case subchats == 1:
		text += " Its own subchat stays under it."
	case subchats > 1:
		text += fmt.Sprintf(" Its own %d subchats stay under it.", subchats)
	}
	return text + "\n\nIt cannot be made a subchat again."
}
