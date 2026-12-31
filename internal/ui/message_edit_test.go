// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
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
	if canvas.Focused() != fyne.Focusable(window.messageEdit.entry) {
		t.Fatal("the keyboard does not go to the field on show")
	}
	canvas.Focused().TypedRune('!')
	if text := window.messageEdit.text; len(text) != len("first\nline two\nthree\nfour\nfive\nsix!") {
		t.Errorf("typed after it was drawn again: %q", text)
	}
	window.editMessage(chat, 0) // again, already being edited
	if !editing(0) {
		t.Errorf("edited twice: %d objects in the message", len(view(0).message.Objects))
	}
	window.openLocalChat(other)
	if canvas.Focused() != fyne.Focusable(window.prompt) {
		t.Errorf("in another chat, the keyboard goes to %T", canvas.Focused())
	}
	window.sendMessageEdit()
	if window.messageEdit == nil || len(chat.Versions) != 0 {
		t.Error("a message of a chat out of sight was sent")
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

// A picture that comes while its message is edited joins the editor; an
// edit closed from another chat leaves no trace of its height.
func TestEditMessagePictureAndCachedView(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat, other := window.chatByID("root"), window.chatByID("other")
	chat.Items = []agent.ChatItem{{ID: "u1", Kind: "user", Text: "first"}, {Kind: "assistant", Text: "An answer."}}
	window.openLocalChat(chat)
	window.editMessage(chat, 0)
	var data bytes.Buffer
	_ = png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	chat.Items[0].Images = []core.ImagePart{{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(data.Bytes())}}
	window.refreshItemImages(chat, 0)
	if strip := window.messageEdit.pictures.pictures; !strip.Visible() || len(strip.Objects) != 1 {
		t.Errorf("the editor shows %d pictures (%v)", len(strip.Objects), strip.Visible())
	}
	window.openLocalChat(other)
	window.closeMessageEdit()
	if window.cachedChat != nil {
		for _, entry := range window.cachedChat.entries {
			if entry.chat == chat {
				t.Error("the conversation is kept with the editor's height")
			}
		}
	}
}

// On a server, the edit goes only from the chat on screen.
func TestEditServerMessage(t *testing.T) {
	sent := make(chan string, 4)
	ui, remote, _ := serverWindow(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/message") {
			sent <- r.URL.Path
		}
		_, _ = w.Write([]byte("{}"))
	})
	openRead(remote, "c1", 1, remoteapi.Item{ID: "u1", Kind: "user", Text: "first"})
	chat := remote.convs["c1"]
	ui.editMessage(chat, 0)
	ui.messageEdit.entry.SetText("changed")
	openRead(remote, "c2", 2, remoteapi.Item{ID: "u2", Kind: "user", Text: "second"})
	ui.sendMessageEdit()
	select {
	case path := <-sent:
		t.Fatalf("sent to %s from another chat", path)
	case <-time.After(200 * time.Millisecond):
	}
	if ui.messageEdit == nil || ui.messageEdit.text != "changed" {
		t.Fatal("the text is lost")
	}
	remote.openChat("c1")
	ui.sendMessageEdit()
	select {
	case path := <-sent:
		if path != "/api/chats/c1/message" {
			t.Errorf("sent to %s", path)
		}
	case <-time.After(5 * time.Second):
		t.Error("not sent from its own chat")
	}
}

// Under the field, the hint and the buttons never overlap nor leave the
// chat, however narrow it is: the hint goes above them.
func TestEditMessageFootFits(t *testing.T) {
	window, _ := deleteTreeWindow(t)
	chat := window.chatByID("root")
	chat.Items = []agent.ChatItem{{ID: "u1", Kind: "user", Text: "first"}, {Kind: "assistant", Text: "An answer."}}
	window.openLocalChat(chat)
	window.editMessage(chat, 0)
	row := window.messageEdit.row
	foot := row.(*fyne.Container).Objects[1].(*fyne.Container)
	hint, buttons := foot.Objects[0], foot.Objects[1]
	if need := row.MinSize().Width; need > chatLeast-48 {
		t.Errorf("the editor asks for %v, wider than the narrowest chat", need)
	}
	above := 0
	for width := float32(chatLeast - 48); width <= 760; width += 4 {
		row.Resize(fyne.NewSize(width, 10))
		row.Resize(fyne.NewSize(width, row.MinSize().Height)) // its height at this width
		from, to := buttons.Position(), buttons.Position().AddXY(buttons.Size().Width, buttons.Size().Height)
		end := hint.Position().AddXY(hint.Size().Width, hint.Size().Height)
		if from.X < -0.5 || to.X > width+0.5 || end.X > width+0.5 || to.Y > foot.Size().Height+0.5 || end.Y > foot.Size().Height+0.5 {
			t.Fatalf("at %v, the hint ends at %v and the buttons at %v, in %v", width, end, to, foot.Size())
		}
		if end.X > from.X+0.5 && end.Y > from.Y+0.5 {
			t.Fatalf("at %v, the hint (to %v) is under the buttons (from %v)", width, end, from)
		}
		if from.Y > 0 {
			above++
		}
	}
	if above == 0 || buttons.Position().Y != 0 {
		t.Errorf("above the buttons at %d widths, and beside them with all the room: %v", above, buttons.Position().Y == 0)
	}
}
