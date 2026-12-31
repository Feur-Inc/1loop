// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"strings"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// mixedChat is a long chat of every common kind of item, with calls in a row.
func mixedChat(id string, count int) *conversation {
	chat := &conversation{ID: id, Title: id}
	for i := 0; len(chat.Items) < count; i++ {
		chat.Items = append(chat.Items, agent.ChatItem{Kind: "user", Text: fmt.Sprintf("Question %d %s", i, strings.Repeat("with words ", i%30))})
		for j := range i % 5 {
			chat.Items = append(chat.Items, agent.ChatItem{Kind: "tool", Tool: "shell", Args: fmt.Sprintf(`{"command":"make %d"}`, j), Text: "ok"})
		}
		chat.Items = append(chat.Items, agent.ChatItem{Kind: "assistant", Text: fmt.Sprintf("Answer %d\n\n- one\n- two\n\n```go\nx := %d\n```\n\n%s", i, i, strings.Repeat("more words ", i%50))})
		if i%7 == 0 {
			chat.Items = append(chat.Items, agent.ChatItem{Kind: "note", Text: "Context compacted."}, agent.ChatItem{Kind: "error", Text: "It failed."})
		}
	}
	return chat
}

func loadAll(ui *desktopUI) {
	for ui.loading() {
		ui.advanceChatLoad()
	}
}

// loadBehind opens the chat as when its width is not known: whole, behind
// the waiting ring.
func loadBehind(ui *desktopUI, chat *conversation) {
	ui.openLocalChat(chat)
	ui.stopEarlier()
	ui.transcript.Objects = nil
	ui.items.reset()
	ui.views, ui.copyRows = map[int]any{}, map[int]*fyne.Container{}
	ui.beginChatLoad(chat)
	loadAll(ui)
}

// at is where chat.Items[index]'s row is on the window.
func rowAt(t *testing.T, ui *desktopUI, index int) float32 {
	t.Helper()
	object := ui.itemObject(index)
	if object == nil {
		t.Fatalf("item %d has no row", index)
	}
	at, _ := offsetIn(ui.scroll.Content, object)
	return at.Y - ui.scroll.Offset.Y
}

func lastOf(chat *conversation, kind string) int {
	for i := len(chat.Items) - 1; i >= 0; i-- {
		if chat.Items[i].Kind == kind {
			return i
		}
	}
	return -1
}

// A long chat shows its end as soon as it opens, then is the same as one
// whose rows were all made first.
func TestLongChatOpensAtItsEnd(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	ui.chats = append(ui.chats, long)
	loadBehind(ui, long)
	want, bottom := ui.items.rows, ui.scroll.Offset
	answer := lastOf(long, "assistant")
	place := rowAt(t, ui, answer)

	ui.openLocalChat(ui.chats[0])
	ui.forgetChatViews()
	ui.openLocalChat(long)
	if ui.loadingChat != nil || ui.earlier == nil || !ui.transcript.Visible() || !ui.scroll.Visible() || ui.chatWaitView.Visible() {
		t.Fatal("the end of the chat is not shown at once")
	}
	if made := len(long.Items) - ui.earlier.until; made > loadTailMost {
		t.Fatalf("%d items were made to show the end", made)
	}
	if got := rowAt(t, ui, answer); got != place {
		t.Errorf("the last answer is at %v, want %v", got, place)
	}
	checkTranscript(t, ui, "its end")
	end := ui.itemObject(answer)
	loadAll(ui)
	if len(ui.items.rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(ui.items.rows), len(want))
	}
	for i := range want {
		if got := ui.items.rows[i]; got.size != want[i].size || got.width != want[i].width || ui.items.index[got.object] != i {
			t.Errorf("row %d: %v at %v, index %d, want %v at %v", i, got.size, got.width, ui.items.index[got.object], want[i].size, want[i].width)
		}
	}
	if ui.scroll.Offset != bottom || rowAt(t, ui, answer) != place || ui.itemObject(answer) != end {
		t.Errorf("the view moved: %v, want %v", ui.scroll.Offset, bottom)
	}
	checkTranscript(t, ui, "whole")
	ui.scroll.ScrollToOffset(fyne.NewPos(0, 0))
	ui.relayoutColumn()
	checkTranscript(t, ui, "its beginning")
}

// What the reader is looking at stays in place when the rows above come.
func TestEarlierRowsMoveNothing(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	ui.scroll.ScrollToOffset(fyne.NewPos(0, 120))
	ui.scroll.OnScrolled(ui.scroll.Offset)
	if ui.followTail {
		t.Fatal("still following the end")
	}
	index := ui.earlier.until + 3
	for long.Items[index].Kind != "assistant" {
		index++
	}
	place := rowAt(t, ui, index)
	loadAll(ui)
	if got := rowAt(t, ui, index); abs32(got-place) > 0.01 || ui.followTail {
		t.Errorf("the row went from %v to %v, following the end: %v", place, got, ui.followTail)
	}
	checkTranscript(t, ui, "scrolled")
}

// The agent goes on while the rows above are made: what it adds shows at
// once, what it changes above is taken in, and its end gives the button.
func TestAgentWorksWhileEarlierRowsAreMade(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1200)
	ui.chats = append(ui.chats, long)
	current := ui.newTurn(long, long.Config)
	long.Items = append(long.Items, agent.ChatItem{Kind: "user", Text: "go on"})
	ui.runStarted(long, &chatRun{turn: current, cancel: func() {}})
	ui.openLocalChat(long)
	for range 3 {
		ui.advanceChatLoad()
	}
	until := ui.earlier.until
	current.handle(uiEvent{"delta", "Written meanwhile"})
	answer := lastOf(long, "assistant")
	if view, ok := ui.views[answer].(*markdownView); !ok || !view.box.Visible() {
		t.Fatal("what the agent writes is not on screen")
	}
	above := 0
	for long.Items[above].Kind != "assistant" {
		above++
	}
	long.Items[above].Text = "Changed above\n\nin two paragraphs"
	if ui.liveView(long, above) != nil {
		t.Error("a row not shown yet was given")
	}
	loadAll(ui)
	if until >= answer {
		t.Fatal("the answer was not in the end shown")
	}
	if got, want := ui.views[above].(*markdownView).source, long.Items[above].Text; got != want {
		t.Errorf("the row above says %q", got)
	}
	if ui.copyRows[answer].Visible() {
		t.Error("a Copy button on an answer still written")
	}
	current.handle(uiEvent{"message_end", nil})
	ui.runEnded(long, "done")
	if !ui.copyRows[answer].Visible() {
		t.Error("no Copy button once the agent ended")
	}
	checkTranscript(t, ui, "the agent at work")
}

// Leaving the chat, cutting it short or a new theme during the load.
func TestEarlierRowsGivenUp(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1200)
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	ui.advanceChatLoad()
	ui.openLocalChat(ui.chats[0])
	if ui.earlier != nil {
		t.Fatal("still making the rows of a chat that was left")
	}
	rows := len(ui.transcript.Objects)
	ui.advanceChatLoad()
	if len(ui.transcript.Objects) != rows {
		t.Fatal("rows of another chat came in")
	}

	ui.openLocalChat(long)
	ui.advanceChatLoad()
	load := ui.earlier
	paintRevision++
	loadAll(ui)
	if load.objects != nil && len(ui.transcript.Objects) > 0 && ui.transcript.Objects[0] == load.objects[0] {
		t.Error("rows in the last theme's colours were kept")
	}
	checkTranscript(t, ui, "another theme")
	whole := len(ui.transcript.Objects)

	ui.openLocalChat(ui.chats[0])
	ui.forgetChatViews()
	ui.openLocalChat(long)
	ui.advanceChatLoad()
	long.Items = long.Items[:300]
	loadAll(ui)
	if n := len(ui.transcript.Objects); n == 0 || n >= whole {
		t.Fatalf("%d rows for a chat cut to 300 items", n)
	}
	checkTranscript(t, ui, "cut short")
}

// A chat without a place to cut it is made whole, behind the waiting ring.
func TestChatWithNowhereToCut(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	calls := &conversation{ID: "calls", Title: "calls"}
	calls.Items = append(calls.Items, agent.ChatItem{Kind: "user", Text: "go"})
	for i := range 2 * loadTailMost {
		calls.Items = append(calls.Items, agent.ChatItem{Kind: "tool", Tool: "shell", Args: fmt.Sprintf(`{"command":"%d"}`, i)})
	}
	ui.chats = append(ui.chats, calls)
	ui.openLocalChat(calls)
	if ui.loadingChat == nil || ui.earlier != nil {
		t.Fatal("the chat is not loaded whole")
	}
	loadAll(ui)
	checkTranscript(t, ui, "calls only")
}

// A search that goes to a message above waits for it.
func TestFindInEarlierRows(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1200)
	for i := range long.Items {
		if long.Items[i].Kind == "assistant" {
			long.Items[i].Text = "The needle is here."
			break
		}
	}
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	ui.findInChat()
	ui.find.field.SetText("needle")
	if len(ui.find.matches) != 1 {
		t.Fatalf("%d matches", len(ui.find.matches))
	}
	ui.find.show()
	loadAll(ui)
	at := rowAt(t, ui, ui.find.matches[0].item)
	if at < 0 || at > ui.scroll.Size().Height {
		t.Errorf("the match is at %v, out of a view of %v", at, ui.scroll.Size().Height)
	}
}

// A picture that comes for a row still being made above changes that row
// alone: what is on screen is neither made again nor moved.
func TestPictureForARowBeingMadeAbove(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	long.Items[0].Images = []core.ImagePart{{Mime: "image/png"}}
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	load, end := ui.earlier, ui.itemObject(lastOf(long, "assistant"))
	ui.advanceChatLoad()
	ui.followTail = false
	long.Items[0].Images[0].Data = testPicture(t, 40, 30, 3).Data
	ui.refreshItemImages(long, 0)
	if ui.earlier != load || ui.followTail || ui.itemObject(lastOf(long, "assistant")) != end {
		t.Fatal("the chat was opened again")
	}
	loadAll(ui)
	if view, ok := ui.views[0].(*userImageView); !ok || len(view.pictures.Objects) != 1 {
		t.Errorf("the message has no picture: %T", ui.views[0])
	}
}

// The rows are made for the width they get, beside the button that opens
// the panel too: none is measured again, and nothing moves when they show.
func TestRowsMadeForTheirWidthBesideThePanelButton(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	ui.chats = append(ui.chats, long)
	ui.window.Resize(fyne.NewSize(700, 700))
	ui.panel.target = 0
	ui.panelToggle.Show()
	if ui.panelToggleInset() <= 24 {
		t.Fatalf("the button takes no room: %v", ui.panelToggleInset())
	}
	ui.openLocalChat(long)
	if want := ui.transcript.Size().Width; ui.transcriptWidth() != want {
		t.Errorf("rows made for %v, the transcript is %v wide", ui.transcriptWidth(), want)
	}
	loadAll(ui)
	for i, row := range ui.items.rows {
		if row.width != ui.transcript.Size().Width {
			t.Fatalf("row %d was measured for %v, the transcript is %v wide", i, row.width, ui.transcript.Size().Width)
		}
	}
}

// Select all takes the messages still being made above too.
func TestSelectAllTakesTheEarlierRows(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	ui.chats = append(ui.chats, long)
	loadBehind(ui, long)
	ui.chatSel.selectAll()
	want := ui.chatSel.selectedText()
	ui.openLocalChat(ui.chats[0])
	ui.forgetChatViews()
	ui.openLocalChat(long)
	if ui.earlier == nil {
		t.Fatal("nothing left to make")
	}
	ui.chatSel.selectAll()
	if text := ui.chatSel.selectedText(); text != want {
		t.Errorf("%d bytes selected, from %.40q; %d in the chat made whole, from %.40q", len(text), text, len(want), want)
	}
}

// The bar closed before the rows above came: the view stays where it is.
func TestFindClosedBeforeTheEarlierRowsCome(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	long.Items[0].Text = "the needle"
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	ui.findInChat()
	ui.find.field.SetText("needle")
	ui.find.search(true)
	if ui.earlier == nil || ui.earlier.after == nil {
		t.Fatal("the match does not wait for its row")
	}
	ui.find.close()
	loadAll(ui)
	if !ui.followTail {
		t.Error("the view went to a match no longer looked for")
	}
}

// A change of theme leaves none of the rows made above in the last one's.
func TestThemeChangeForgetsTheEarlierRows(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := mixedChat("long", 1500)
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	for range 3 {
		ui.advanceChatLoad()
	}
	until := ui.earlier.until
	paintRevision++
	ui.advanceChatLoad()
	for index := range ui.views {
		if index < until {
			t.Fatalf("item %d keeps its view", index)
		}
	}
	loadAll(ui)
	checkTranscript(t, ui, "after the theme")
}
