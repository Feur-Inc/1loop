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
// the waiting ring and navigation remain responsive during large imports.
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
	// A single message can exceed this soft budget; never move Fyne
	// widget operations to a worker goroutine to hide that cost.
	slice := chatLoadSlice
	if load.warm == nil {
		slice = chatLoadSliceAlone
	}
	deadline := time.Now().Add(slice)
	ui.building = true
	defer func() { ui.building = false }()
	for time.Now().Before(deadline) && ui.loadingChat == load {
		if len(load.chat.Items) < len(load.items) {
			ui.reloadChat(load.chat)
			return
		}
		switch {
		case load.measured < len(ui.transcript.Objects):
			// Each row as soon as it is made: its words are let go before
			// the next one's come, instead of keeping the whole chat's.
			ui.measureLoading(load)
		case len(load.items) < len(load.chat.Items):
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
		case !load.copies:
			// The Copy buttons were set as the rows came. A row whose button
			// changed since (a turn ran, or ended) is measured again below.
			ui.syncCopies()
			load.copies = true
		case load.checked < len(load.items):
			index := load.checked
			item := load.chat.Items[index]
			state := runState(load.chat, index)
			if item.Kind != load.items[index].Kind {
				ui.reloadChat(load.chat)
				return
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
		default:
			ui.building = false
			ui.items.width = load.width // all cached heights use this width
			ui.rememberChatView(load)
			ui.cancelChatLoad()
			ui.finishChatLoad()
			canvas.Refresh(ui.transcript)
			platform.Devf("ui", "conversation ready: %d items in %s", len(load.items), time.Since(load.started).Round(time.Millisecond))
			return
		}
	}
}

// measureLoading measures the next row out of sight: its height, without
// drawing objects that only the rows shown at the end would use.
func (ui *desktopUI) measureLoading(load *conversationLoad) {
	view := ui.transcript.Objects[load.measured]
	view.Hide()
	ui.items.measure(view, load.width)
	load.measured++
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
	return fyne.Min(760, fyne.Max(0, ui.chatViewport.Size().Width-48))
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
