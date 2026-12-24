// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"1loop/internal/agent"
)

// Over a picture or shader, each run of the agent's rows (an answer, its
// tool rows) has one rounded card behind it, a margin around them; the
// user's messages and the gaps between turns have none (#503). Before,
// each answer's text had a square backdrop of its own and tool rows none.
func TestTurnCards(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	saved := shaderBehind
	t.Cleanup(func() { shaderBehind = saved })
	shaderBehind = true
	ui := &desktopUI{}
	ui.items = &transcriptLayout{ui: ui}
	ui.items.reset()
	ui.items.cards = container.NewWithoutLayout()
	ui.transcript = container.New(ui.items)
	row := func(height float32) fyne.CanvasObject {
		r := canvas.NewRectangle(colText)
		r.SetMinSize(fyne.NewSize(100, height))
		return r
	}
	answer, tool, user, next := row(60), row(30), row(40), row(50)
	ui.items.alone(user)
	ui.transcript.Objects = []fyne.CanvasObject{answer, tool, user, next}
	ui.transcript.Resize(fyne.NewSize(700, 1000))
	relayout(ui.transcript)

	var shown []fyne.CanvasObject
	for _, card := range ui.items.cards.Objects {
		if card.Visible() {
			shown = append(shown, card)
		}
	}
	if len(shown) != 2 {
		t.Fatalf("%d cards, want 2: the answer with its tool row, then the next answer", len(shown))
	}
	first, second := shown[0], shown[1]
	if first.Position().Y != answer.Position().Y-cardPadY || first.Position().Y+first.Size().Height != tool.Position().Y+tool.Size().Height+cardPadY {
		t.Errorf("first card %v %v, rows from %v to %v", first.Position(), first.Size(), answer.Position().Y, tool.Position().Y+tool.Size().Height)
	}
	if first.Position().X != -cardPadX || first.Size().Width != 700+2*cardPadX {
		t.Errorf("first card's margin: %v %v", first.Position(), first.Size())
	}
	if top, bottom := user.Position().Y, user.Position().Y+user.Size().Height; first.Position().Y+first.Size().Height > top || second.Position().Y < bottom {
		t.Errorf("a card covers the user's message (%v to %v): %v, %v", top, bottom, first.Size(), second.Position())
	}

	shaderBehind = false // a plain background: no card
	relayout(ui.transcript)
	for _, card := range ui.items.cards.Objects {
		if card.Visible() {
			t.Fatal("a card over the plain background")
		}
	}
}

// Nothing of the last chat stays behind a long one that loads: neither its
// cards, nor what follows its messages (the placeholder paints nothing).
func TestNothingBehindALoadingChat(t *testing.T) {
	saved := shaderBehind
	t.Cleanup(func() { shaderBehind = saved })
	window, _ := deleteTreeWindow(t)
	shaderBehind = true
	chat, long := window.chatByID("root"), window.chatByID("other")
	chat.Items = []agent.ChatItem{{Kind: "user", Text: "hello"}, {Kind: "assistant", Text: "An answer."}}
	for range chatLoadThreshold + 1 {
		long.Items = append(long.Items, agent.ChatItem{Kind: "note", Text: "x"})
	}
	cards := func() (n int) {
		for _, card := range window.items.cards.Objects {
			if card.Visible() {
				n++
			}
		}
		return
	}
	window.openLocalChat(chat)
	if cards() == 0 {
		t.Fatal("no card behind the answer")
	}
	window.openLocalChat(long)
	if window.loadingChat == nil || cards() != 0 || window.column.Visible() {
		t.Errorf("loading %v, with %d cards, the last chat's column shown: %v", window.loadingChat != nil, cards(), window.column.Visible())
	}
	for deadline := time.Now().Add(10 * time.Second); window.loadingChat != nil && time.Now().Before(deadline); {
		window.advanceChatLoad()
	}
	if window.loadingChat != nil || !window.column.Visible() || !window.transcript.Visible() {
		t.Error("the chat does not show once loaded")
	}
	window.openLocalChat(chat)
	window.openLocalChat(&conversation{ID: "long2", Items: long.Items})
	window.openLocalChat(chat) // before it was loaded
	if !window.column.Visible() || cards() == 0 {
		t.Error("the chat does not come back after a load cut short")
	}
}
