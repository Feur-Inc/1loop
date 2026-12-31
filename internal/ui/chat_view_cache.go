// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"slices"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

const (
	chatViewCacheEntries = 3     // in a pane
	chatViewCacheItems   = 10000 // in all of them
	// A chat left for longer is made again when it is opened: 1loop stays
	// open all day, and most chats are left for good.
	chatViewCacheFor = 10 * time.Minute
)

// conversationViewCache retains a small LRU of idle local transcripts (both
// short and long, including edited chats with Versions), bounded by entry
// count, total cached items and time to cap memory.
type conversationViewCache struct {
	entries []*conversationViewEntry
	expiry  *time.Timer // when the oldest goes
}

// paintRevision counts the changes of colours, fonts and corners: they are
// made to what is on screen, so a view kept from before is out of date.
var paintRevision int

type conversationViewEntry struct {
	chat     *conversation
	items    []agent.ChatItem
	version  string
	versions int
	objects  []fyne.CanvasObject
	views    map[int]any
	copies   map[int]*fyne.Container
	layout   transcriptState
	width    float32
	scale    float32
	paint    int // paintRevision
	ahead    *aheadPictures
	since    time.Time
}

func (ui *desktopUI) rememberChatView(load *conversationLoad) {
	ui.cacheChatView(load.chat, load.items, load.width)
}

func (ui *desktopUI) cacheCurrentChatView() {
	chat := ui.current
	if !viewKept(chat) || ui.loading() || len(ui.transcript.Objects) == 0 {
		return
	}
	width := ui.items.width
	if width <= 0 {
		width = ui.transcriptWidth()
	}
	if width <= 0 {
		return
	}
	items := make([]agent.ChatItem, len(chat.Items))
	for i, item := range chat.Items {
		items[i] = snapshotChatItem(item)
	}
	ui.cacheChatView(chat, items, width)
}

// viewKept tells whether chat's view may be kept: not one at work, whose
// rows change, nor a very long one, which opens on its end (openAtEnd).
func viewKept(chat *conversation) bool {
	return chat != nil && chat.server == nil && chat.run == nil && len(chat.Items) > 0 && len(chat.Items) <= chatViewCacheItems
}

func (ui *desktopUI) cacheChatView(chat *conversation, items []agent.ChatItem, width float32) {
	if !viewKept(chat) || width <= 0 {
		return
	}
	if ui.cachedChat == nil {
		ui.cachedChat = &conversationViewCache{}
	}
	entry := &conversationViewEntry{
		chat: chat, items: items, version: chat.Version, versions: len(chat.Versions),
		objects: ui.transcript.Objects, views: ui.views, copies: ui.copyRows,
		layout: ui.items.save(), width: width, scale: ui.window.Canvas().Scale(),
		paint: paintRevision, since: time.Now(), ahead: ui.ahead,
	}
	entries := slices.DeleteFunc(ui.cachedChat.entries, func(e *conversationViewEntry) bool { return e.chat == chat })
	entries = append([]*conversationViewEntry{entry}, entries...)
	if len(entries) > chatViewCacheEntries {
		clear(entries[chatViewCacheEntries:]) // else the array holds them still
		entries = entries[:chatViewCacheEntries]
	}
	ui.cachedChat.entries = entries
	ui.trimChatViews(entry)
	ui.expireChatViews()
}

// trimChatViews lets go of the views left first, in any pane, until all of
// them hold no more than chatViewCacheItems. latest was just kept.
func (ui *desktopUI) trimChatViews(latest *conversationViewEntry) {
	panes := ui.allPanes()
	for {
		total := 0
		var oldest *conversationViewEntry
		var holder *desktopUI
		for _, pane := range panes {
			if pane.cachedChat == nil {
				continue
			}
			for _, e := range pane.cachedChat.entries {
				total += len(e.items)
				if e != latest && (oldest == nil || e.since.Before(oldest.since)) {
					oldest, holder = e, pane
				}
			}
		}
		if total <= chatViewCacheItems || oldest == nil {
			return
		}
		holder.dropChatView(oldest.chat)
	}
}

// expireChatViews lets go of the views kept for chatViewCacheFor, and comes
// back for the next one.
func (ui *desktopUI) expireChatViews() {
	cache := ui.cachedChat
	if cache == nil {
		return
	}
	if cache.expiry != nil {
		cache.expiry.Stop()
	}
	now := time.Now()
	cache.entries = slices.DeleteFunc(cache.entries, func(e *conversationViewEntry) bool { return now.Sub(e.since) >= chatViewCacheFor })
	if len(cache.entries) == 0 {
		ui.cachedChat = nil
		return
	}
	next := cache.entries[0].since
	for _, e := range cache.entries {
		if e.since.Before(next) {
			next = e.since
		}
	}
	// The timer knows only the pane: it must not hold the chats itself.
	cache.expiry = time.AfterFunc(next.Add(chatViewCacheFor).Sub(now), func() { fyne.Do(ui.expireChatViews) })
}

// forgetChatViews lets go of all the views the pane keeps.
func (ui *desktopUI) forgetChatViews() {
	if ui.cachedChat != nil && ui.cachedChat.expiry != nil {
		ui.cachedChat.expiry.Stop()
	}
	ui.cachedChat = nil
}

func (ui *desktopUI) dropChatView(chat *conversation) {
	if ui.cachedChat == nil || chat == nil {
		return
	}
	ui.cachedChat.entries = slices.DeleteFunc(ui.cachedChat.entries, func(e *conversationViewEntry) bool { return e.chat == chat })
	if len(ui.cachedChat.entries) == 0 {
		ui.forgetChatViews()
	}
}

func (ui *desktopUI) pruneChatViews(chats []*conversation) {
	if ui.cachedChat == nil {
		return
	}
	ui.cachedChat.entries = slices.DeleteFunc(ui.cachedChat.entries, func(e *conversationViewEntry) bool {
		return !slices.Contains(chats, e.chat)
	})
	if len(ui.cachedChat.entries) == 0 {
		ui.forgetChatViews()
	}
}

func (ui *desktopUI) restoreChatView(chat *conversation) bool {
	if ui.cachedChat == nil || chat == nil {
		return false
	}
	idx := slices.IndexFunc(ui.cachedChat.entries, func(e *conversationViewEntry) bool { return e.chat == chat })
	if idx < 0 {
		return false
	}
	cache := ui.cachedChat.entries[idx]
	if chat.server != nil || chat.run != nil || chat.Version != cache.version || len(chat.Versions) != cache.versions {
		ui.dropChatView(chat)
		return false
	}
	width := ui.transcriptWidth()
	if cache.paint != paintRevision || width != cache.width || ui.window.Canvas().Scale() != cache.scale || !slices.EqualFunc(chat.Items, cache.items, sameItem) {
		ui.dropChatView(chat)
		return false
	}
	// Promote restored entry to most-recently-used.
	if idx > 0 {
		copy(ui.cachedChat.entries[1:idx+1], ui.cachedChat.entries[:idx])
		ui.cachedChat.entries[0] = cache
	}
	ui.transcript.Hide()
	ui.scroll.Show() // refresh only the empty transcript, before restoring it
	ui.transcript.Objects, ui.views, ui.copyRows = cache.objects, cache.views, cache.copies
	ui.items.restore(cache.layout)
	ui.ahead = cache.ahead.resume()
	for _, object := range cache.objects {
		if row, ok := object.(*toolRow); ok && row.hover != 0 {
			if row.anim != nil {
				row.anim.Stop()
			}
			row.hover = 0
			row.Refresh()
		}
	}
	ui.panel.syncRows()
	return true
}
