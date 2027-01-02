// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"1loop/internal/remoteapi"
)

// longServer answers with the pages of a chat of total items: a question,
// an answer and a call in turn.
func longServer(total int, asked *[]string) (http.HandlerFunc, func(int) remoteapi.Item) {
	item := func(i int) remoteapi.Item {
		kinds := []string{"user", "assistant", "tool"}
		made := remoteapi.Item{ID: fmt.Sprint("i", i), Kind: kinds[i%3], Text: fmt.Sprintf("message %d", i)}
		if made.Kind == "tool" {
			made.Tool, made.State = "shell", "done"
		}
		return made
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chats/c1" {
			w.Write([]byte("{}"))
			return
		}
		*asked = append(*asked, r.URL.RawQuery)
		items, first := remoteapi.PageItems(r, total, item)
		json.NewEncoder(w).Encode(map[string]any{"items": items, "first": first, "total": total, "meta": remoteapi.Meta{Chat: "c1"}})
	}, item
}

// open reads a chat as refreshLoop does.
func (remote *remoteDesktop) openPaged(t *testing.T, id string) *conversation {
	t.Helper()
	remote.openChat(id)
	remote.chatCache(id).reading = true
	remote.applyRead(id, remote.readChat(remote.ctx, id, ""))
	remote.live.wanted.Store(0)
	return remote.convs[id]
}

// waitServer waits for ok, making the rows above as they come.
func waitServer(t *testing.T, ui *desktopUI, what string, ok func() bool) {
	t.Helper()
	untilDrained(t, what, func() bool {
		ui.finishEarlier()
		return ok()
	})
}

// A long chat of a server opens on its last messages; those before come when
// the reader goes up, and what is on screen does not move.
func TestServerChatOpensOnItsLastPage(t *testing.T) {
	const total = 3000
	var asked []string
	handle, item := longServer(total, &asked)
	ui, remote, _ := serverWindow(t, handle)
	conv := remote.openPaged(t, "c1")
	ui.finishEarlier()
	if len(asked) != 1 || asked[0] != "limit=120" {
		t.Fatalf("opening asked for %v", asked)
	}
	if len(conv.Items) != total || conv.unread < total-120 || conv.unread > total-117 {
		t.Fatalf("%d items, read from %d", len(conv.Items), conv.unread)
	}
	if conv.Items[conv.unread].Kind == "tool" || conv.Items[total-1].Text != item(total-1).Text || conv.Items[0].Kind != unreadItem {
		t.Fatalf("read: %+v", conv.Items[conv.unread])
	}
	if !ui.unreadNote.Visible() {
		t.Fatal("nothing says that earlier messages exist")
	}

	// Near the top, the page before is read and put above.
	before := conv.unread
	first := ui.itemObject(before)
	ui.scroll.Offset.Y = 40
	ui.followTail = false
	origin, _ := offsetIn(ui.scroll.Content, first)
	at := origin.Y - ui.scroll.Offset.Y
	ui.readEarlier()
	waitServer(t, ui, "the page before", func() bool { return conv.unread < before && ui.earlier == nil })
	if asked[1] != fmt.Sprintf("limit=240&before=%d", before) {
		t.Fatalf("then asked for %v", asked)
	}
	if origin, _ = offsetIn(ui.scroll.Content, first); origin.Y-ui.scroll.Offset.Y < at-1 || origin.Y-ui.scroll.Offset.Y > at+1 {
		t.Errorf("the first message moved on screen: %v, was %v", origin.Y-ui.scroll.Offset.Y, at)
	}
	for i := conv.unread; i < total; i++ {
		if conv.Items[i].ID != item(i).ID {
			t.Fatalf("item %d is %+v", i, conv.Items[i])
		}
	}

	// The events and a new read go over what was read.
	read := conv.unread
	remote.apply(itemEvent(t, "c1", total, remoteapi.Item{ID: "new", Kind: "user", Text: "more"}, 5))
	remote.apply(itemEvent(t, "c1", 3, remoteapi.Item{ID: "i3", Kind: "user", Text: "far above"}, 6))
	if len(conv.Items) != total+1 || remote.live.wanted.Load() != 0 || conv.Items[3].Kind != unreadItem {
		t.Fatalf("after the events: %d items, wanted %b", len(conv.Items), remote.live.wanted.Load())
	}
	conv.Items = conv.Items[:total]
	remote.applyRead("c1", remote.readChat(remote.ctx, "c1", ""))
	if conv.unread != read || len(conv.Items) != total {
		t.Errorf("a new read forgot the pages: read from %d, was %d", conv.unread, read)
	}
	// Another version of the chat: only its end is known again.
	page := []remoteapi.Item{{ID: "other", Kind: "user", Text: "edited"}}
	remote.applyRead("c1", remoteChatRead{changed: true, first: 2990, items: page, meta: remoteapi.Meta{Chat: "c1"}})
	if conv.unread != 2990 || len(conv.Items) != 2991 || conv.Items[2989].Kind != unreadItem {
		t.Errorf("an edited chat: read from %d, %d items", conv.unread, len(conv.Items))
	}
}

// Going up again and again reaches the first message, each read once.
func TestServerChatReadToItsStart(t *testing.T) {
	var asked []string
	handle, item := longServer(700, &asked)
	ui, remote, _ := serverWindow(t, handle)
	conv := remote.openPaged(t, "c1")
	waitServer(t, ui, "the start of the chat", func() bool {
		ui.scroll.Offset.Y, ui.followTail = 0, false
		ui.readEarlier()
		return conv.unread == 0 && ui.earlier == nil
	})
	if len(asked) != 4 || ui.unreadNote.Visible() {
		t.Errorf("asked %v, note shown %v", asked, ui.unreadNote.Visible())
	}
	for i := range conv.Items {
		if conv.Items[i].ID != item(i).ID {
			t.Fatalf("item %d is %+v", i, conv.Items[i])
		}
	}
	if rows := len(ui.transcript.Objects); rows != 700 {
		t.Errorf("%d rows for 700 items", rows)
	}
}

// Looking for a word reads the whole chat.
func TestFindInServerChat(t *testing.T) {
	var asked []string
	handle, _ := longServer(900, &asked)
	ui, remote, _ := serverWindow(t, handle)
	conv := remote.openPaged(t, "c1")
	ui.findInChat()
	ui.find.field.SetText("message 3")
	waitServer(t, ui, "the whole chat", func() bool { return conv.unread == 0 && ui.earlier == nil })
	// 3, 30 to 39 and 300 to 399, but for the calls.
	want := 0
	for i := range 900 {
		if text := fmt.Sprint(i); text[0] == '3' && i%3 != 2 {
			want++
		}
	}
	if len(ui.find.matches) != want {
		t.Errorf("%d matches, want %d", len(ui.find.matches), want)
	}
}
