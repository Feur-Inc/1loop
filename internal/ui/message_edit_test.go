// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

// A message is edited in its bubble: no window over the conversation. What
// was typed stays while the conversation is drawn again; Escape puts the
// message back.
func TestEditMessageInPlace(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat, other := window.chatByID("root"), window.chatByID("other")
	chat.Items = []agent.ChatItem{{ID: "u1", Kind: "user", Text: "first\nline two"}, {Kind: "assistant", Text: "An answer."},
		{ID: "u2", Kind: "user", Text: "second"}, {Kind: "assistant", Text: "Another."}}
	window.openLocalChat(chat)
	canvas := window.window.Canvas()
	view := func(index int) *userImageView {
		t.Helper()
		view, ok := window.liveView(chat, index).(*userImageView)
		if !ok {
			t.Fatalf("message %d is not on show", index)
		}
		return view
	}
	editing := func(index int) bool {
		return len(view(index).message.Objects) == 3 && !view(index).message.Objects[0].Visible()
	}

	window.editMessage(chat, 0)
	entry := window.messageEdit.entry
	if !editing(0) || canvas.Overlays().Top() != nil || canvas.Focused() != fyne.Focusable(entry) || entry.Text != "first\nline two" {
		t.Fatalf("editing %v, over the window %v, focus on %T, text %q", editing(0), canvas.Overlays().Top(), canvas.Focused(), entry.Text)
	}
	if entry.CursorRow != 1 || entry.CursorColumn != 8 {
		t.Errorf("the cursor is at %d:%d, not at the end", entry.CursorRow, entry.CursorColumn)
	}
	height := view(0).box.MinSize().Height
	entry.SetText("first\nline two\nthree\nfour\nfive\nsix")
	if view(0).box.MinSize().Height <= height {
		t.Error("the field does not grow with its text")
	}

	window.reloadChat(chat) // drawn again: a picture arrived, the theme changed
	if !editing(0) || window.messageEdit.entry.Text != entry.Text {
		t.Fatal("what was typed is lost when the conversation is drawn again")
	}
	window.openLocalChat(other)
	if canvas.Focused() == fyne.Focusable(window.messageEdit.entry) {
		t.Error("the keyboard still goes to a message of another chat")
	}
	window.openLocalChat(chat)
	if !editing(0) || window.messageEdit.text != entry.Text {
		t.Error("what was typed is lost by a look at another chat")
	}

	window.editMessage(chat, 2) // one at a time
	if editing(0) || !editing(2) {
		t.Errorf("first %v, second %v", editing(0), editing(2))
	}
	window.messageEdit.entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if window.messageEdit != nil || len(view(2).message.Objects) != 2 || !view(2).message.Objects[0].Visible() || chat.Items[2].Text != "second" {
		t.Error("Escape does not put the message back")
	}
}

// Enter starts a new version at the message, with its files.
func TestEditMessageSends(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat := window.chatByID("root")
	chat.Items = []agent.ChatItem{{ID: "u1", Kind: "user", Text: "first"}, {Kind: "assistant", Text: "An answer."}}
	chat.History = []agent.Message{{Role: "user", Content: "first"}, {Role: "assistant", Content: "An answer."}}
	window.openLocalChat(chat)
	window.editMessage(chat, 0)
	window.messageEdit.entry.SetText("  ")
	window.sendMessageEdit()
	if window.messageEdit == nil || len(chat.Versions) != 0 {
		t.Fatal("an empty message was sent")
	}
	chat.run = &chatRun{turn: &turn{chat: chat}}
	window.messageEdit.entry.SetText("changed")
	window.sendMessageEdit()
	if window.messageEdit == nil || window.messageEdit.text != "changed" {
		t.Fatal("the text is lost when a response is in progress")
	}
}
