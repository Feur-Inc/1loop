// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"slices"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

const (
	chatViewCacheEntries = 3
	chatViewCacheItems   = 10000
)

// conversationViewCache retains a small LRU of idle local transcripts (both
// short and long, including edited chats with Versions), bounded by both entry
// count and total cached items to cap peak memory.
type conversationViewCache struct {
	entries []*conversationViewEntry
}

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
}

func (ui *desktopUI) rememberChatView(load *conversationLoad) {
	ui.cacheChatView(load.chat, load.items, load.width)
}

func (ui *desktopUI) cacheCurrentChatView() {
	chat := ui.current
	if chat == nil || ui.loadingChat != nil || len(ui.transcript.Objects) == 0 {
		return
	}
	width := ui.items.width
	if width <= 0 {
		width = fyne.Min(760, fyne.Max(0, ui.chatViewport.Size().Width-48))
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

func (ui *desktopUI) cacheChatView(chat *conversation, items []agent.ChatItem, width float32) {
	if chat == nil || chat.server != nil || chat.run != nil || len(chat.Items) == 0 || len(chat.Items) > chatViewCacheItems || width <= 0 {
		return
	}
	if ui.cachedChat == nil {
		ui.cachedChat = &conversationViewCache{}
	}
	entry := &conversationViewEntry{
		chat: chat, items: items, version: chat.Version, versions: len(chat.Versions),
		objects: ui.transcript.Objects, views: ui.views, copies: ui.copyRows,
		layout: ui.items.save(), width: width, scale: ui.window.Canvas().Scale(),
	}
	entries := slices.DeleteFunc(ui.cachedChat.entries, func(e *conversationViewEntry) bool { return e.chat == chat })
	entries = append([]*conversationViewEntry{entry}, entries...)
	total := 0
	keep := 0
	for _, e := range entries {
		if keep > 0 && (keep >= chatViewCacheEntries || total+len(e.items) > chatViewCacheItems) {
			break
		}
		total += len(e.items)
		keep++
	}
	ui.cachedChat.entries = entries[:keep]
}

func (ui *desktopUI) dropChatView(chat *conversation) {
	if ui.cachedChat == nil || chat == nil {
		return
	}
	ui.cachedChat.entries = slices.DeleteFunc(ui.cachedChat.entries, func(e *conversationViewEntry) bool { return e.chat == chat })
	if len(ui.cachedChat.entries) == 0 {
		ui.cachedChat = nil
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
		ui.cachedChat = nil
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
	width := fyne.Min(760, fyne.Max(0, ui.chatViewport.Size().Width-48))
	if width != cache.width || ui.window.Canvas().Scale() != cache.scale || !slices.EqualFunc(chat.Items, cache.items, sameItem) {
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
	for _, object := range cache.objects {
		if group, ok := object.(*toolGroup); ok { // left while it moved
			group.settle()
			ui.items.changed(group)
		}
	}
	for _, view := range cache.views {
		if row, ok := view.(*toolRow); ok && row.hover != 0 {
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
