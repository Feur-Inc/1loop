// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"slices"
	"testing"
	"time"

	"1loop/internal/agent"
)

// keptChats opens each chat in turn, then an empty one.
func keptChats(ui *desktopUI, chats ...*conversation) {
	chats = append(chats, &conversation{ID: "last", Items: perfItems(2)})
	for _, chat := range chats {
		if !slices.Contains(ui.chats, chat) {
			ui.chats = append(ui.chats, chat)
		}
	}
	for _, chat := range chats {
		ui.openLocalChat(chat)
		for ui.loadingChat != nil {
			ui.advanceChatLoad()
		}
	}
}

func isKept(ui *desktopUI, chat *conversation) bool {
	if ui.cachedChat == nil {
		return false
	}
	for _, entry := range ui.cachedChat.entries {
		if entry.chat == chat {
			return true
		}
	}
	return false
}

// A chat left for long is let go of, and one left since stays.
func TestKeptChatExpires(t *testing.T) {
	ui, long := perfWindow(t, 300)
	other := &conversation{ID: "other", Items: perfItems(300)}
	keptChats(ui, long, other)
	if !isKept(ui, long) || !isKept(ui, other) {
		t.Fatal("the chats were not kept")
	}
	for _, entry := range ui.cachedChat.entries {
		if entry.chat == long {
			entry.since = time.Now().Add(-chatViewCacheFor)
		}
	}
	ui.expireChatViews()
	if isKept(ui, long) || !isKept(ui, other) {
		t.Fatalf("kept: the old one %v, the recent one %v", isKept(ui, long), isKept(ui, other))
	}
	if ui.cachedChat.expiry == nil || !ui.cachedChat.expiry.Stop() {
		t.Fatal("nothing will let go of the chat still kept")
	}
}

// The limit is for all the panes together, and the array holds nothing of
// the chats let go of.
func TestKeptChatsAreBounded(t *testing.T) {
	ui, first := perfWindow(t, 300)
	keptChats(ui, first, &conversation{ID: "b", Items: perfItems(4)}, &conversation{ID: "c", Items: perfItems(4)}, &conversation{ID: "d", Items: perfItems(4)})
	entries := ui.cachedChat.entries
	if len(entries) != chatViewCacheEntries || isKept(ui, first) {
		t.Fatalf("%d chats kept, the first one %v", len(entries), isKept(ui, first))
	}
	for _, entry := range entries[len(entries):cap(entries)] {
		if entry != nil {
			t.Fatalf("%q is still held", entry.chat.ID)
		}
	}

	beside := &conversation{ID: "beside", Items: perfItems(2)}
	ui.chats = append(ui.chats, beside)
	pane := &desktopUI{desktopApp: ui.desktopApp, owner: ui}
	pane.cachedChat = &conversationViewCache{entries: []*conversationViewEntry{
		{chat: beside, items: make([]agent.ChatItem, chatViewCacheItems-6), since: time.Now().Add(-time.Minute)},
	}}
	ui.tree = &splitNode{first: &splitNode{pane: ui}, second: &splitNode{pane: pane}}
	ui.trimChatViews(nil)
	if pane.cachedChat != nil {
		t.Fatal("two panes keep more than the limit")
	}
	pane.cachedChat = &conversationViewCache{entries: []*conversationViewEntry{
		{chat: beside, items: make([]agent.ChatItem, chatViewCacheItems-1000), since: time.Now()},
	}}
	ui.trimChatViews(nil)
	if pane.cachedChat == nil || ui.cachedChat == nil {
		t.Fatal("chats within the limit are not kept")
	}
}

// A chat kept from before a change of theme is made again: only what is on
// screen takes the new colours.
func TestKeptChatFollowsTheme(t *testing.T) {
	ui, long := perfWindow(t, 300)
	keptChats(ui, long)
	if !isKept(ui, long) {
		t.Fatal("the chat was not kept")
	}
	repaint(recolour{}, false)
	if ui.restoreChatView(long) {
		t.Fatal("the chat came back in its old colours")
	}
	if isKept(ui, long) {
		t.Fatal("the chat in its old colours is still held")
	}
}
