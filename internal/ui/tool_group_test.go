// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/palette"
	"1loop/internal/remoteapi"
)

func groupPart(t *testing.T, w, h int, ink uint8) core.ImagePart {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	img.Set(0, 0, color.NRGBA{R: ink, A: 0xff})
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	return core.ImagePart{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(raw.Bytes())}
}

// groupWindow shows a chat at work, whose items the test adds.
func groupWindow(t *testing.T) (*desktopUI, *conversation) {
	t.Helper()
	toolCallsApart = false
	window, _ := deleteTreeWindow(t)
	window.window.Resize(fyne.NewSize(1100, 700))
	chat := window.chatByID("root")
	chat.Items = []agent.ChatItem{{Kind: "user", Text: "Fix it"}}
	chat.run = &chatRun{cancel: func() {}}
	chat.run.turn = window.newTurn(chat, chat.Config)
	window.openLocalChat(chat)
	t.Cleanup(func() { toolCallsApart = false })
	return window, chat
}

func addCall(ui *desktopUI, chat *conversation, tool, args string) int {
	index := ui.addItem(chat, agent.ChatItem{Kind: "tool", Tool: tool, Args: args})
	chat.run.turn.setRow(index, "running")
	return index
}

func endCall(ui *desktopUI, chat *conversation, index int, change func(*agent.ChatItem)) {
	if change != nil {
		change(&chat.Items[index])
	}
	chat.run.turn.setRow(index, "done")
	delete(chat.run.turn.states, index)
}

// The calls between two messages are one card: the last three in view while
// the agent works, its title alone once it writes, every call after a click.
func TestToolCallsGroup(t *testing.T) {
	ui, chat := groupWindow(t)
	for i := range 5 {
		index := addCall(ui, chat, "shell", fmt.Sprintf(`{"command":"go test ./pkg%d"}`, i))
		endCall(ui, chat, index, nil)
	}
	group := ui.lastToolGroup()
	if group == nil || len(group.rows) != 5 || len(ui.transcript.Objects) != 2 {
		t.Fatalf("5 calls: group %v in %d rows", group, len(ui.transcript.Objects))
	}
	row := toolRowHeight()
	if want := 4*row + 2*toolGroupPad; group.Size().Height != want {
		t.Errorf("at work: %v high, want %v (a title and 3 calls)", group.Size().Height, want)
	}
	shown := func() (list []int) {
		for i, call := range group.rows {
			if call.Visible() && call.Position().Y >= 0 && call.Position().Y < group.pose.body {
				list = append(list, i)
			}
		}
		return
	}
	test.WidgetRenderer(group)
	if got := fmt.Sprint(shown()); got != "[2 3 4]" {
		t.Errorf("calls in view at work: %s", got)
	}
	checkTranscript(t, ui, "at work")

	ui.addItem(chat, agent.ChatItem{Kind: "assistant", Text: "Done."})
	if want := row + 2*toolGroupPad; group.Size().Height != want || group.live {
		t.Errorf("once it writes: %v high, want %v", group.Size().Height, want)
	}
	if title, count, failed := group.title(); title != "Ran 5 commands" || count != "" || failed != "" {
		t.Errorf("title %q %q %q", title, count, failed)
	}
	checkTranscript(t, ui, "folded")

	group.drawn.head.Tapped(nil)
	if want := 6*row + 2*toolGroupPad; group.Size().Height != want {
		t.Errorf("unfolded: %v high, want %v", group.Size().Height, want)
	}
	if got := fmt.Sprint(shown()); got != "[0 1 2 3 4]" {
		t.Errorf("calls in view unfolded: %s", got)
	}
	checkTranscript(t, ui, "unfolded")

	// What comes after the message is another group.
	addCall(ui, chat, "shell", `{"command":"ls"}`)
	if next := ui.lastToolGroup(); next == nil || next == group || len(next.rows) != 1 {
		t.Errorf("a call after a message: group %v", next)
	}
}

// A call alone keeps its line, without a card.
func TestToolCallAlone(t *testing.T) {
	ui, chat := groupWindow(t)
	index := addCall(ui, chat, "shell", `{"command":"ls"}`)
	endCall(ui, chat, index, nil)
	group := ui.lastToolGroup()
	if group == nil || group.Size().Height != toolRowHeight() || group.pose.card != 0 {
		t.Fatalf("one call: %+v", group)
	}
	chat.run = nil
	ui.syncRun()
	if group.live || group.Size().Height != toolRowHeight() {
		t.Errorf("one call once the turn ends: live %v, %v high", group.live, group.Size().Height)
	}
}

// The turn's end folds the group even when no message follows, and a call
// waiting for the user is in view however many came after it.
func TestToolGroupStates(t *testing.T) {
	ui, chat := groupWindow(t)
	for i := range 6 {
		addCall(ui, chat, "shell", fmt.Sprintf(`{"command":"%d"}`, i))
	}
	group := ui.lastToolGroup()
	chat.run.turn.setRow(2, "pending")
	if got := group.pose.scroll; got != toolRowHeight() {
		t.Errorf("the second call waits for approval: rolled %v, want %v", got, toolRowHeight())
	}
	endCall(ui, chat, 2, func(item *agent.ChatItem) { item.Failed = "exit status 1" })
	if got := group.pose.scroll; got != 3*toolRowHeight() {
		t.Errorf("after the approval: rolled %v, want %v", got, 3*toolRowHeight())
	}
	chat.run.turn.finish()
	chat.run = nil
	ui.syncRun()
	if group.live || group.pose.body != 0 {
		t.Errorf("the turn ended: live %v, body %v", group.live, group.pose.body)
	}
	if _, _, failed := group.title(); failed != "1 failed" {
		t.Errorf("title says %q: the stopped calls did not fail", failed)
	}
}

// The pictures the calls looked at stay under the title, the last ones on
// one line, all of them once unfolded.
func TestToolGroupPictures(t *testing.T) {
	ui, chat := groupWindow(t)
	for i := range 12 {
		index := addCall(ui, chat, "read_file", fmt.Sprintf(`{"path":"%d.png"}`, i))
		endCall(ui, chat, index, func(item *agent.ChatItem) {
			item.Images = []core.ImagePart{groupPart(t, 320, 180, uint8(i))}
		})
	}
	ui.addItem(chat, agent.ChatItem{Kind: "assistant", Text: "Seen."})
	group := ui.transcript.Objects[1].(*toolGroup)
	pictures := &group.pictures
	if len(pictures.list) != 12 || pictures.hidden == 0 || pictures.height != groupPictureHeight+groupPictureGap {
		t.Fatalf("%d pictures, %d hidden, %v high", len(pictures.list), pictures.hidden, pictures.height)
	}
	if want := toolRowHeight() + 2*toolGroupPad + pictures.height; group.Size().Height != want {
		t.Errorf("folded: %v high, want %v", group.Size().Height, want)
	}
	test.WidgetRenderer(group)
	drawn := func(i int) bool {
		tile := pictures.list[i].tile
		return tile != nil && slices.Contains(pictures.box().Objects, fyne.CanvasObject(tile))
	}
	if !drawn(11) || drawn(0) {
		t.Errorf("the last picture is drawn: %v, the first: %v, want only the last", drawn(11), drawn(0))
	}
	group.toggle()
	if pictures.hidden != 0 || !drawn(0) || !drawn(11) || pictures.height <= groupPictureHeight+groupPictureGap {
		t.Errorf("unfolded: %d hidden, first drawn %v, last drawn %v, %v high", pictures.hidden, drawn(0), drawn(11), pictures.height)
	}
	checkTranscript(t, ui, "pictures unfolded")
}

// Turned off, each call has its own line again, in the open chat too, and
// back on they are grouped as before.
func TestGroupToolCallsSetting(t *testing.T) {
	ui, chat := groupWindow(t)
	for i := range 4 {
		endCall(ui, chat, addCall(ui, chat, "shell", fmt.Sprintf(`{"command":"%d"}`, i)), nil)
	}
	ui.addItem(chat, agent.ChatItem{Kind: "assistant", Text: "Done."})
	addCall(ui, chat, "shell", `{"command":"last"}`)
	ui.setGroupToolCalls(false)
	if n := len(ui.transcript.Objects); n != 7 {
		t.Fatalf("apart: %d rows, want 7", n)
	}
	checkTranscript(t, ui, "apart")
	addCall(ui, chat, "shell", `{"command":"apart"}`)
	if _, ok := ui.transcript.Objects[7].(*toolRow); !ok {
		t.Errorf("a new call apart is a %T", ui.transcript.Objects[7])
	}
	ui.setGroupToolCalls(true)
	if n := len(ui.transcript.Objects); n != 4 {
		t.Fatalf("grouped again: %d rows, want 4", n)
	}
	first, last := ui.transcript.Objects[1].(*toolGroup), ui.transcript.Objects[3].(*toolGroup)
	if first.live || !last.live || len(first.rows) != 4 || len(last.rows) != 2 {
		t.Errorf("grouped again: %d calls (live %v), %d calls (live %v)", len(first.rows), first.live, len(last.rows), last.live)
	}
	checkTranscript(t, ui, "grouped again")
}

// A long chat, built over several frames, has the same groups, and thousands
// of calls unfolded draw only those around the view.
func TestToolGroupsOfALongChat(t *testing.T) {
	ui, chat := groupWindow(t)
	chat.run = nil
	chat.Items = nil
	for i := range 20 {
		chat.Items = append(chat.Items, agent.ChatItem{Kind: "user", Text: fmt.Sprintf("Message %d", i)})
		for j := range 100 {
			chat.Items = append(chat.Items, agent.ChatItem{Kind: "tool", Tool: "shell", Args: fmt.Sprintf(`{"command":"%d"}`, j)})
		}
	}
	ui.reloadChat(chat)
	for range 10000 {
		if ui.loadingChat == nil {
			break
		}
		ui.advanceChatLoad()
	}
	if ui.loadingChat != nil || len(ui.transcript.Objects) != 40 {
		t.Fatalf("loading %v, %d rows, want 40", ui.loadingChat != nil, len(ui.transcript.Objects))
	}
	checkTranscript(t, ui, "a long chat")
	group := ui.lastToolGroup()
	test.WidgetRenderer(group)
	group.toggle()
	drawn := 0
	for _, row := range group.rows {
		if row.Visible() {
			drawn++
		}
	}
	if drawn == 0 || drawn > 80 {
		t.Errorf("%d of 100 calls drawn", drawn)
	}
	checkTranscript(t, ui, "a long group unfolded")
}

// What 1loop tells the agent of its TODO list is a call among the others: it
// does not cut the card in two, and a click opens the tasks. Other notes keep
// their own line.
func TestTodoNotesAreCalls(t *testing.T) {
	ui, chat := groupWindow(t)
	addCall(ui, chat, "shell", `{"command":"ls"}`)
	note := ui.addItem(chat, agent.ChatItem{Kind: "note", Text: agent.TodoReminderNote})
	addCall(ui, chat, "update_todo", `{}`)
	group := ui.lastToolGroup()
	if group == nil || len(group.rows) != 3 || len(ui.transcript.Objects) != 2 {
		t.Fatalf("a reminder between two calls: %v in %d rows", group, len(ui.transcript.Objects))
	}
	row, ok := ui.views[note].(*toolRow)
	if !ok || row.group != group {
		t.Fatalf("the reminder is a %T", ui.views[note])
	}
	row.Tapped(nil)
	if panel := ui.panel.of(chat); panel.active < 0 || panel.tabs[panel.active].kind != "todo" {
		t.Error("a click on the reminder does not open the tasks")
	}
	ui.addItem(chat, agent.ChatItem{Kind: "note", Text: "Context lightened"})
	if ui.lastToolGroup() != nil {
		t.Error("another note went in the card")
	}
	ui.addItem(chat, agent.ChatItem{Kind: "note", Text: agent.TodoCheckNote})
	if group := ui.lastToolGroup(); group == nil || group.pose.card != 0 {
		t.Error("a check alone is not a plain line")
	}
	checkTranscript(t, ui, "with reminders")
}

// A server's chat opened while it works shows its last calls: they are drawn
// before what the server says of its state.
func TestToolGroupOfAWorkingServerChat(t *testing.T) {
	ui, remote, _ := serverWindow(t, nil)
	var items []remoteapi.Item
	for i := range 5 {
		items = append(items, remoteapi.Item{Kind: "tool", Tool: "shell", Args: fmt.Sprintf(`{"command":"%d"}`, i)})
	}
	read := func(tag string, running bool) *toolGroup {
		remote.chatCache("c1").reading = true
		remote.applyRead("c1", remoteChatRead{changed: true, tag: tag, seq: 1, items: items, meta: remoteapi.Meta{Chat: "c1", Running: running}})
		return ui.lastToolGroup()
	}
	remote.openChat("c1")
	if group := read(`"t1"`, true); group == nil || !group.live || group.target().body != toolGroupWindow*toolRowHeight() {
		t.Fatalf("at work, the group is folded: %+v", group)
	}
	if group := read(`"t2"`, false); group == nil || group.live {
		t.Errorf("once it stopped, the group is live")
	}
}

// What is out of view when the theme changes comes back in its colours: the
// calls of a folded group, and the "+3" of an unfolded one.
func TestToolGroupAfterAThemeChange(t *testing.T) {
	ui, chat := groupWindow(t)
	defer setColours(palette.Dark, palette.AccentColor(""))
	for i := range 12 {
		index := addCall(ui, chat, "read_file", fmt.Sprintf(`{"path":"%d.png"}`, i))
		endCall(ui, chat, index, func(item *agent.ChatItem) { item.Images = []core.ImagePart{groupPart(t, 320, 180, uint8(i))} })
	}
	ui.addItem(chat, agent.ChatItem{Kind: "assistant", Text: "Seen."})
	group := ui.transcript.Objects[1].(*toolGroup)
	test.WidgetRenderer(group)
	switchTo := func(colours palette.Tokens) {
		repaint(recolour(setColours(colours, palette.AccentColor(""))), false)
	}
	drawn := func(when string) {
		t.Helper()
		renderer := test.WidgetRenderer(group.rows[0]).(*toolRowRenderer)
		if renderer.target.Color != colText || renderer.icon.Resource != tinted(itemGlyph(group.rows[0].item), colMuted) {
			t.Errorf("%s, a call is drawn in %v, want %v", when, renderer.target.Color, colText)
		}
	}
	group.toggle()
	drawn("unfolded")
	group.toggle()
	if group.rows[0].Visible() {
		t.Fatal("the folded group still draws its calls")
	}
	switchTo(palette.Light)
	group.toggle()
	drawn("after a change while folded")
	switchTo(palette.Dark) // the "+3" is away now
	group.toggle()
	pictures := &group.pictures
	if pictures.hidden == 0 || pictures.tile.FillColor != colRaised || pictures.count.Color != colMuted {
		t.Errorf("after a change while unfolded, the +%d is %v on %v", pictures.hidden, pictures.count.Color, pictures.tile.FillColor)
	}
	for _, picture := range pictures.list {
		if picture.cover != nil && slices.Contains(pictures.box().Objects, fyne.CanvasObject(picture.cover)) {
			if got := picture.cover.FillColor.(color.NRGBA); got.A > 0 && (got.R != colRaised.R || got.B != colRaised.B) {
				t.Errorf("a picture's tile is %v, want %v", got, colRaised)
			}
		}
	}
}
