// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"1loop/internal/agent"
)

// A card's reply goes to the card's own chat: a card kept for a chat
// replaced by another of the same ID answered nothing when clicked, and on
// a server the reply went to whichever chat the window showed.
func TestNextStepCardAnswersItsOwnChat(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	card := `{"recap":"Pushed the branch.","ask":"Open the pull request?","actions":[{"label":"Yes","reply":"Yes, open it."},{"label":"No","reply":"Not yet."}]}`
	items := []agent.ChatItem{{Kind: "user", Text: "push it"}, {Kind: "tool", ID: "w1", Tool: "wrap_up", Args: card, Text: "ok"}}
	first := &conversation{ID: "chat-a", Title: "A", Items: items}
	ui.current = first
	ui.syncNextStep()
	if ui.nextStepKey == "" {
		t.Fatal("no card for a turn that ended on one")
	}
	before := ui.nextStepKey
	// The same chat, read again: another object of the same ID.
	ui.current = &conversation{ID: "chat-a", Title: "A", Items: append([]agent.ChatItem(nil), items...)}
	ui.syncNextStep()
	if ui.nextStepKey == before {
		t.Error("the card still answers the chat it was drawn for, no longer on screen: its buttons do nothing")
	}

	remote := &remoteDesktop{current: "chat-b"} // the window now shows another server chat
	if got := remote.replyChat(&conversation{serverID: "chat-a"}); got != "chat-a" {
		t.Errorf("a card of chat-a replies to %q", got)
	}
	if got := remote.replyChat(&conversation{}); got != "chat-b" {
		t.Errorf("a card without a server ID replies to %q, want the chat on screen", got)
	}
}
