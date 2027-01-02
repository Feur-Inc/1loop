// SPDX-License-Identifier: MPL-2.0

package ui

// A server's chat is read page by page: opening one reads its last messages,
// and the page before comes when the reader gets near the first ones, or
// looks for a word. A long chat then opens as fast as a short one.
//
// Its items keep the indexes they have on the server: those not read yet
// are there as empty ones (unreadItem), which show nothing.

import (
	"context"
	"fmt"
	"maps"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// unreadItem is the kind of an item not read yet.
const unreadItem = "unread"

// openedPage is how many items a server's chat opens with, earlierPage how
// many each page before it has. A server sends fewer of long ones.
const openedPage, earlierPage = 120, 240

// pagePath is the address of the page of a chat that ends before an item,
// or of its last page (-1).
func pagePath(chat string, before int) string {
	if before < 0 {
		return fmt.Sprintf("/api/chats/%s?limit=%d", chat, openedPage)
	}
	return fmt.Sprintf("/api/chats/%s?limit=%d&before=%d", chat, earlierPage, before)
}

// pageStart is how many items of a page that starts at index first wait for
// the page before: a run of tool calls is one row, and is not cut.
func pageStart(first int, items []remoteapi.Item) int {
	if first == 0 {
		return 0
	}
	for i, item := range items {
		if item.Kind == "user" || item.Kind == "assistant" {
			return i
		}
	}
	return 0
}

// before is what a read of the chat's end, its items from index first, is
// put over: room for all its items, with those read earlier when they still
// go on into these. unread is the first one read.
func (chat *conversation) before(first int, items []remoteapi.Item) (next []agent.ChatItem, states map[int]string, versions map[string]remoteapi.Versions, unread int) {
	next = make([]agent.ChatItem, first+len(items))
	states, versions = map[int]string{}, map[string]remoteapi.Versions{}
	start := 0
	if chat.unread < first && first < len(chat.Items) && len(chat.Items) <= len(next) && len(items) > 0 &&
		chat.Items[first].ID == items[0].ID && chat.Items[first].Kind == items[0].Kind {
		unread, start = chat.unread, first
		copy(next, chat.Items[:first])
		for i, state := range chat.states {
			if i < first {
				states[i] = state
			}
		}
		maps.Copy(versions, chat.versions)
	} else {
		unread = first + pageStart(first, items)
	}
	for i := start; i < unread; i++ {
		next[i].Kind = unreadItem
	}
	return next, states, versions, unread
}

// buildUnreadNote is the line above the first message read.
func (ui *desktopUI) buildUnreadNote() fyne.CanvasObject {
	ui.unreadNote = padded(4, 12, 0, 0, container.NewCenter(textLine("Loading earlier messages…", 13, colFaint)))
	ui.unreadNote.Hide()
	return ui.unreadNote
}

func (ui *desktopUI) syncUnreadNote() {
	if ui.unreadNote == nil {
		return
	}
	if ui.current != nil && ui.current.unread > 0 {
		ui.unreadNote.Show()
	} else if ui.unreadNote.Visible() {
		ui.unreadNote.Hide()
		if !ui.followTail { // what is on screen stays where it is
			ui.scroll.Offset.Y = fyne.Max(0, ui.scroll.Offset.Y-ui.unreadNote.MinSize().Height-theme.Padding())
		}
	}
}

// readEarlier reads the page before the first message of the server's chat
// on screen, when the reader is near it or looks for a word in the chat.
func (ui *desktopUI) readEarlier() {
	conv := ui.current
	if conv == nil || conv.unread == 0 || conv.server == nil || conv.server != ui.server || ui.loading() {
		return
	}
	remote, view := conv.server, ui.scroll.Size().Height
	cache := remote.chatCache(conv.serverID)
	if cache.earlier || cache.reading || !cache.loaded || view <= 0 {
		return
	}
	near := ui.scroll.Offset.Y < 2*view
	if ui.followTail { // the offset follows the height a moment later
		near = ui.scroll.Content.MinSize().Height < 2*view
	}
	if !near && !(ui.find.view.Visible() && ui.find.field.Text != "") {
		return
	}
	cache.earlier = true
	before := conv.unread
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 30*time.Second)
		defer cancel()
		var page struct {
			First int
			Items []remoteapi.Item
		}
		_, _, _, err := remote.client.snapshot(ctx, pagePath(conv.serverID, before), "", &page)
		if remote.ctx.Err() != nil {
			return
		}
		if err != nil {
			fyne.Do(func() { remote.status.SetText(err.Error()) })
			time.Sleep(2 * time.Second) // then the next scroll asks again
		}
		fyne.Do(func() {
			cache.earlier = false
			if err == nil && conv.unread == before && page.First+len(page.Items) == before {
				remote.showEarlierPage(conv, page.First, page.Items)
			}
			ui.readEarlier()
		})
	}()
}

// showEarlierPage puts the page that ends where conv begins above it: what
// is on screen stays where it is.
func (remote *remoteDesktop) showEarlierPage(conv *conversation, first int, items []remoteapi.Item) {
	ui, before := remote.parent, conv.unread
	conv.unread = first + pageStart(first, items)
	for i := conv.unread; i < before; i++ {
		item := items[i-first]
		conv.Items[i] = chatItem(item)
		if item.Kind == "tool" {
			conv.states[i] = item.State
		}
		if item.Versions != nil {
			conv.versions[item.Versions.Anchor] = *item.Versions
		}
	}
	remote.fetchImages(conv, conv.unread, items[conv.unread-first:])
	if ui.current != conv {
		return // drawn when it opens
	}
	width := ui.transcriptWidth()
	if width <= 0 || ui.loading() {
		ui.reloadChat(conv)
		return
	}
	ui.earlier = ui.rowsBefore(conv, before)
	ui.earlier.warm = warmChat(conv.Items[:before], width)
}
