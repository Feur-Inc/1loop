// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"slices"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"

	"1loop/internal/agent"
	"1loop/internal/platform"
)

const chatLoadThreshold = 200

// How long the loading works at each turn of the window's loop. With the
// texts read ahead (chat_warm.go), the slice and the frame painted after it
// fit in the 16.7 ms between two frames of a 60 Hz screen: the waiting ring
// turns evenly. Without a core to read them, the interface does it all.
const (
	chatLoadSlice      = 7 * time.Millisecond
	chatLoadSliceAlone = 16 * time.Millisecond
)

// Widget creation stays on Fyne's UI thread, but yields between batches so
// the window remains responsive during large imports.
//
// A chat opens on its end: its last rows are made at once (openAtEnd), and
// are the chat's from then on, used as any other. The rows before them are
// made out of sight meanwhile (ui.earlier), then put above in one go, where
// the reader sees nothing move. Without a width to make rows for, the whole
// chat is made behind the waiting ring instead (ui.loadingChat).
type conversationLoad struct {
	chat      *conversation
	started   time.Time
	first     bool
	width     float32
	items     []agent.ChatItem
	states    []string
	positions []int
	checked   int
	measured  int
	copies    bool
	warm      *chatWarm // the texts read and measured beside the interface

	// Of the rows above those on screen only.
	until   int // the first item on screen: the load stops before it
	objects []fyne.CanvasObject
	layout  *transcriptLayout
	placed  bool   // each row knows its place among them
	paint   int    // paintRevision: a change of theme redraws what is on screen only
	after   func() // what waits for them (chatFind.show)
}

// loading tells whether rows of the open chat are still being made.
func (ui *desktopUI) loading() bool { return ui.loadingChat != nil || ui.earlier != nil }

// end is the item the load stops before.
func (load *conversationLoad) end() int {
	if load.layout != nil {
		return load.until
	}
	return len(load.chat.Items)
}

// loadTailStep is how many items are made at a time for the end of a chat,
// and loadTailMost how many at most: past it no place to cut was found.
const loadTailStep, loadTailMost = 24, 600

// openAtEnd makes the last rows of a long chat, enough for the view and a
// screen above it, and starts on the others; false when it cannot.
func (ui *desktopUI) openAtEnd(chat *conversation) bool {
	width, view := ui.transcriptWidth(), ui.chatViewport.Size().Height
	if width <= 0 || view <= 0 {
		return false
	}
	from, height := len(chat.Items), float32(0)
	for from > chat.unread && height < 2*view {
		start := max(chat.unread, rowStart(chat.Items, from-loadTailStep))
		if len(chat.Items)-start > loadTailMost {
			if height >= view {
				break
			}
			ui.transcript.Objects = nil
			ui.items.reset()
			ui.views, ui.copyRows = map[int]any{}, map[int]*fyne.Container{}
			return false
		}
		rows := ui.rowsBefore(chat, from)
		rows.width = width
		rows.within(ui, func() {
			for i := start; i < from; i++ {
				ui.appendItem(chat, i)
			}
			for ; rows.measured < len(ui.transcript.Objects); height += transcriptGap {
				height += ui.measureLoading(rows).Height
			}
		})
		ui.putAbove(rows)
		from = start
	}
	ui.items.width = width
	if from > chat.unread {
		ui.earlier = ui.rowsBefore(chat, from)
		ui.earlier.warm = warmChat(chat.Items[:from], width)
	}
	return true
}

// rowStart is the last item at or before index that begins a row, whatever
// is above it: the transcript can be cut there.
func rowStart(items []agent.ChatItem, index int) int {
	for ; index > 0; index-- {
		if kind := items[index].Kind; kind == "user" || kind == "assistant" {
			return index
		}
	}
	return 0
}

// rowsBefore is a load of the rows above item until, made out of sight.
func (ui *desktopUI) rowsBefore(chat *conversation, until int) *conversationLoad {
	load := &conversationLoad{chat: chat, started: time.Now(), until: until, paint: paintRevision, layout: &transcriptLayout{ui: ui}}
	load.layout.reset()
	return load
}

// within runs make with the load's rows as the transcript's: what makes a
// chat's rows works on those out of sight.
func (load *conversationLoad) within(ui *desktopUI, make func()) {
	if load.layout != nil {
		objects, layout, loading := ui.transcript.Objects, ui.items, ui.loadingChat
		ui.transcript.Objects, ui.items, ui.loadingChat = load.objects, load.layout, load
		defer func() {
			load.objects = ui.transcript.Objects
			ui.transcript.Objects, ui.items, ui.loadingChat = objects, layout, loading
		}()
	}
	ui.building = true
	defer func() { ui.building = false }()
	make()
}

// putAbove puts rows made out of sight above those of the transcript.
func (ui *desktopUI) putAbove(load *conversationLoad) {
	load.layout.prepare(load.objects, load.width)
	ui.items.sync(ui.transcript.Objects)
	ui.items.putAbove(load.layout)
	ui.items.stale = ui.items.stale || ui.items.width > 0 && load.width != ui.items.width // measured again beside (remeasure)
	ui.transcript.Objects = append(load.objects, ui.transcript.Objects...)
	load.objects, load.layout = nil, nil
}

// showEarlier puts the rows above in their place, all made: what is on
// screen stays where it is.
func (ui *desktopUI) showEarlier(load *conversationLoad) {
	defer platform.DevSlow("showing the earlier messages", 8*time.Millisecond, time.Now())
	ui.earlier = nil
	count := len(load.objects)
	ui.putAbove(load)
	ui.syncCopies() // a turn may have ended meanwhile
	ui.items.prepare(ui.transcript.Objects, ui.items.width)
	if !ui.followTail && count < len(ui.items.tops) {
		ui.scroll.Offset.Y += ui.items.tops[count]
	}
	ui.panel.syncRows() // another call may be on display by now
	ui.syncUnreadNote()
	ui.relayoutColumn()
	canvas.Refresh(ui.transcript)
	ui.cacheCurrentChatView()
	platform.Devf("ui", "earlier messages ready: %d items in %s", load.until, time.Since(load.started).Round(time.Millisecond))
	if load.after != nil {
		load.after()
	}
	if load.chat.server != nil && ui.find.view.Visible() {
		ui.find.more()
	}
}

// finishEarlier makes the rows above at once, for what needs them all. The
// window waits: a second for a chat of ten thousand messages.
func (ui *desktopUI) finishEarlier() {
	for ui.earlier != nil && ui.loadingChat == nil && ui.transcriptWidth() > 0 {
		ui.advanceChatLoad()
	}
}

// stopEarlier gives up the rows above: another chat, or none, is shown.
func (ui *desktopUI) stopEarlier() {
	if ui.earlier != nil {
		ui.earlier.warm.stop()
	}
	ui.earlier = nil
}

func (ui *desktopUI) beginChatLoad(chat *conversation) {
	ui.loadingChat = &conversationLoad{chat: chat, started: time.Now(), first: true, warm: warmChat(chat.Items, ui.transcriptWidth())}
	ui.transcript.Hide()
	ui.welcome.Hide()
	// Show an empty scroll first, avoiding a recursive refresh of every
	// completed row when the finished conversation becomes visible.
	ui.scroll.Show()
	ui.chatWaitView.Show()
	ui.chatWait.setState("wait")
	ui.updateHeader()
	ui.renderChats()
}

func (ui *desktopUI) cancelChatLoad() {
	ui.stopEarlier()
	if ui.loadingChat != nil {
		ui.loadingChat.warm.stop()
	}
	ui.loadingChat = nil
	if ui.chatWait != nil {
		ui.chatWait.setState("brand")
	}
	if ui.chatWaitView != nil {
		ui.chatWaitView.Hide()
	}
}

func (ui *desktopUI) advanceChatLoad() {
	load := ui.loadingChat
	if load == nil {
		load = ui.earlier
	}
	if load == nil {
		return
	}
	if load.chat != ui.current || (ui.ctx != nil && ui.ctx.Err() != nil) {
		ui.cancelChatLoad()
		return
	}
	if load.first {
		load.first = false
		return // let the waiting state paint before starting the work
	}
	width := ui.transcriptWidth()
	if width <= 0 {
		return
	}
	if width != load.width {
		load.width, load.measured = width, 0
	}
	if len(load.chat.Items) < max(load.end(), len(load.items)) {
		ui.reloadChat(load.chat)
		return
	}
	if load.layout != nil && load.paint != paintRevision { // their colours are the last theme's
		after := load.after
		ui.stopEarlier()
		for index, view := range ui.views {
			if index < load.until {
				if preview, ok := view.(*generatedImagePreview); ok && preview.progress != nil {
					preview.progress.Stop()
				}
				delete(ui.views, index)
				delete(ui.copyRows, index)
			}
		}
		ui.earlier = ui.rowsBefore(load.chat, load.until)
		ui.earlier.warm, ui.earlier.after = warmChat(load.chat.Items[:load.until], width), after
		return
	}
	// A single message can exceed this soft budget; never move Fyne
	// widget operations to a worker goroutine to hide that cost.
	slice := chatLoadSlice
	if load.warm == nil {
		slice = chatLoadSliceAlone
	}
	var next func()
	load.within(ui, func() { next = ui.loadRows(load, time.Now().Add(slice)) })
	if next != nil {
		next()
	}
}

// loadRows makes rows until deadline. What it gives comes next, once the
// transcript is the one on screen again: showing them all, or starting over.
func (ui *desktopUI) loadRows(load *conversationLoad, deadline time.Time) func() {
	for time.Now().Before(deadline) {
		switch {
		case load.measured < len(ui.transcript.Objects):
			// Each row as soon as it is made: its words are let go before
			// the next one's come, instead of keeping the whole chat's.
			ui.measureLoading(load)
		case len(load.items) < load.end():
			index := len(load.items)
			position := len(ui.transcript.Objects)
			ui.appendItem(load.chat, index)
			if position == len(ui.transcript.Objects) {
				position = -1
			}
			if copyRow, ok := ui.copyRows[index]; ok && endsAnswer(load.chat, index) {
				copyRow.Show() // as syncCopies will have it: its height counts
			}
			load.positions = append(load.positions, position)
			load.items = append(load.items, snapshotChatItem(load.chat.Items[index]))
			load.states = append(load.states, runState(load.chat, index))
			load.copies = false
		case !load.copies && load.layout == nil:
			// The Copy buttons were set as the rows came. A row whose button
			// changed since (a turn ran, or ended) is measured again below.
			ui.syncCopies()
			load.copies = true
		case load.checked < len(load.items):
			index := load.checked
			item := load.chat.Items[index]
			state := runState(load.chat, index)
			if item.Kind != load.items[index].Kind {
				return func() { ui.reloadChat(load.chat) }
			}
			if !sameItem(item, load.items[index]) || state != load.states[index] {
				ui.replaceLoadingItem(load, index)
				load.items[index], load.states[index] = snapshotChatItem(item), state
			}
			if position := load.positions[index]; position >= 0 {
				view := ui.transcript.Objects[position]
				if !ui.items.known(view) {
					view.Hide()
					ui.items.measure(view, load.width)
				}
			}
			load.checked++
		case load.layout != nil && !load.placed:
			ui.items.prepare(ui.transcript.Objects, load.width)
			load.placed = true
		case load.layout != nil:
			return func() { ui.showEarlier(load) }
		default:
			return func() {
				ui.items.width = load.width // all cached heights use this width
				ui.rememberChatView(load)
				ui.cancelChatLoad()
				ui.finishChatLoad()
				canvas.Refresh(ui.transcript)
				platform.Devf("ui", "conversation ready: %d items in %s", len(load.items), time.Since(load.started).Round(time.Millisecond))
			}
		}
	}
	return nil
}

// measureLoading measures the next row out of sight: its height, without
// drawing objects that only the rows shown at the end would use.
func (ui *desktopUI) measureLoading(load *conversationLoad) fyne.Size {
	view := ui.transcript.Objects[load.measured]
	view.Hide()
	load.measured++
	return ui.items.measure(view, load.width)
}

// read is chat.Items[index]'s answer as read ahead, if it was.
func (load *conversationLoad) read(index int) *readMarkdown {
	if load == nil {
		return nil
	}
	return load.warm.take(index)
}

// sizes is what text, chat.Items[index]'s, measures, if found ahead.
func (load *conversationLoad) sizes(index int, text string) []flowSize {
	if read := load.read(index); read != nil && read.text == text {
		return read.sizes
	}
	return nil
}

// transcriptWidth is the width the open chat's rows have.
func (ui *desktopUI) transcriptWidth() float32 {
	return fyne.Min(760, fyne.Max(0, ui.chatViewport.Size().Width-24-fyne.Max(24, ui.panelToggleInset())))
}

// sameItem tells whether two chat items are the same, as reflect.DeepEqual
// would (but nil and empty lists are the same), at the cost of comparing
// strings that mostly share their bytes: through reflection, the check of
// every item cost a long chat's opening more than drawing it.
func sameItem(a, b agent.ChatItem) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.Title == b.Title && a.Text == b.Text && a.Tool == b.Tool &&
		a.Args == b.Args && a.Diff == b.Diff && a.Millis == b.Millis && a.Failed == b.Failed && a.Until == b.Until && a.Dismissed == b.Dismissed &&
		slices.Equal(a.Images, b.Images) && slices.Equal(a.Files, b.Files) &&
		(a.From == b.From || a.From != nil && b.From != nil && *a.From == *b.From)
}

func snapshotChatItem(item agent.ChatItem) agent.ChatItem {
	item.Images = slices.Clone(item.Images)
	item.Files = slices.Clone(item.Files)
	return item
}

func (ui *desktopUI) replaceLoadingItem(load *conversationLoad, index int) {
	position := load.positions[index]
	if position < 0 {
		return
	}
	old := ui.transcript.Objects[position]
	count := len(ui.transcript.Objects)
	ui.appendItem(load.chat, index)
	ui.transcript.Objects[position] = ui.transcript.Objects[count]
	ui.transcript.Objects = ui.transcript.Objects[:count]
	ui.items.replaced(old)
}
