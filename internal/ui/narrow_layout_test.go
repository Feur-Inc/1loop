// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// The composer's controls never overlap nor leave the card, however narrow
// the chat beside the side panel (#429).
func TestComposerControlsNeverOverlap(t *testing.T) {
	test.NewApp()
	block := func(width float32) *canvas.Rectangle {
		rect := canvas.NewRectangle(color.Black)
		rect.SetMinSize(fyne.NewSize(width, 30))
		return rect
	}
	model := newRow("Opus 5.5 · Claude Code", nil, styleChip, nil)
	model.truncate = true
	approval, ring := block(95), block(26)
	settings := container.New(composerSettingsLayout{model: model}, approval, model, ring)
	steer, stop, send := block(70), block(36), block(36)
	actions := container.New(composerActionsLayout{}, steer, stop, send)
	controls := container.New(&composerControlsLayout{}, settings, actions)
	type span struct {
		name     string
		from, to float32
	}
	// The chat is never under chatLeast wide: 48 around the card, 20 inside.
	for width := float32(chatLeast - 68); width <= 760; width += 3 {
		controls.Resize(fyne.NewSize(width, 40))
		var spans []span
		add := func(name string, parent *fyne.Container, object fyne.CanvasObject) {
			if x := object.Position().X; x > -5000 {
				spans = append(spans, span{name, parent.Position().X + x, parent.Position().X + x + object.Size().Width})
			}
		}
		add("approval", settings, approval)
		add("model", settings, model)
		add("ring", settings, ring)
		add("steer", actions, steer)
		add("stop", actions, stop)
		add("send", actions, send)
		for i, s := range spans {
			if s.from < -0.5 || s.to > width+0.5 {
				t.Fatalf("at %v, %s is at %v-%v", width, s.name, s.from, s.to)
			}
			for _, other := range spans[i+1:] {
				if s.from < other.to-0.5 && other.from < s.to-0.5 {
					t.Fatalf("at %v, %s (%v-%v) and %s (%v-%v) overlap", width, s.name, s.from, s.to, other.name, other.from, other.to)
				}
			}
		}
		if stop.Position().X < -5000 || send.Position().X < -5000 || approval.Position().X < -5000 {
			t.Fatalf("at %v, Stop, Send or the approval mode is out of sight", width)
		}
	}
	if steer.Position().X < -5000 || ring.Position().X < -5000 {
		t.Fatal("Steer or the ring is hidden with all the room")
	}
}

// Side by side, the chat and the panel keep room for what they show; where
// both cannot, the panel takes it all.
func TestPanelLeavesTheChatItsRoom(t *testing.T) {
	for total := float32(200); total < 1800; total += 7 {
		for _, wanted := range []float32{0, 320, 840} {
			width := panelWidthWithin(wanted, total)
			if panelCovers(total) {
				if width != total {
					t.Fatalf("of %v, a covering panel takes %v", total, width)
				}
				continue
			}
			if width < panelLeast-0.5 || total-width < chatLeast-0.5 {
				t.Fatalf("of %v (wanted %v), the panel takes %v", total, wanted, width)
			}
		}
	}
}

// The conversation is as wide as its view, whatever a row in it asks for: a
// row too wide drew all of it under the side panel, and it stayed so once
// the row was gone. The rows that asked for too much keep inside too.
func TestNoRowWidensTheConversation(t *testing.T) {
	question := agent.ChatItem{Kind: "user", ID: "q", Text: "Did you check every screen of the app since the beginning?"}
	answer := agent.ChatItem{Kind: "assistant", Text: "Yes, all of them, from the first capture to the last one."}
	card := agent.ChatItem{Kind: "tool", Tool: "wrap_up", Text: "ok",
		Args: `{"recap":"All the screens are checked.","ask":"Shall I go on?","actions":[{"label":"Compare with mock-ups"},{"label":"Stop here for today"}]}`}
	from := agent.ChatItem{Kind: "user", ID: "f", Text: "Done.", From: &agent.ChatSender{ID: "s", Title: "A subchat with quite a long title, longer than it shows"}}
	ui, _ := perfWindow(t, 4)
	for _, c := range []struct {
		name  string
		items []agent.ChatItem
		add   func(*conversation) // once the chat is on screen
	}{
		{"next-step card", []agent.ChatItem{question, answer, card}, nil},
		{"another chat's message", []agent.ChatItem{from, answer}, nil},
		{"message waiting", []agent.ChatItem{question, answer}, func(chat *conversation) {
			chat.steer = append(chat.steer, agent.PromptMessage("And this one too.", nil, nil))
			ui.renderPending()
		}},
		{"any row too wide", []agent.ChatItem{question, answer}, func(*conversation) {
			wide := canvas.NewRectangle(color.Black)
			wide.SetMinSize(fyne.NewSize(700, 20))
			ui.place(container.NewHBox(layout.NewSpacer(), wide))
		}},
	} {
		chat := &conversation{ID: c.name, Title: c.name, Items: c.items}
		ui.chats = append(ui.chats, chat)
		ui.openLocalChat(chat)
		for ui.loadingChat != nil {
			ui.advanceChatLoad()
		}
		if c.add != nil {
			c.add(chat)
		}
		ui.panel.shown, ui.panel.target = 1, 1
		// Narrower, then wider, then back, as when the window is maximised.
		for _, window := range []float32{900, 1600, 1000, 900} {
			ui.panel.width = 380
			ui.window.Resize(fyne.NewSize(window, 760))
			relayout(ui.split)
			for ui.items.stale {
				ui.remeasure()
			}
			ui.relayoutColumn()
			view, content := ui.scroll.Size(), ui.scroll.Content.Size()
			if abs32(content.Width-view.Width) > 0.5 {
				t.Errorf("%s, window %v: the conversation is %v wide in a view of %v", c.name, window, content.Width, view.Width)
			}
			if need := fyne.Max(view.Height, ui.scroll.Content.MinSize().Height); abs32(content.Height-need) > 0.5 {
				t.Errorf("%s, window %v: the conversation is %v high, it needs %v", c.name, window, content.Height, need)
			}
			if c.name == "any row too wide" {
				continue // it is cut, alone
			}
			for _, root := range []fyne.CanvasObject{ui.transcript, ui.nextStep, ui.pendingBox} {
				eachRow(root, func(row *tapRow) {
					at, _ := offsetIn(ui.scroll.Content, row)
					if right := at.X + row.Size().Width; at.X < 0 || right > view.Width+0.5 {
						t.Errorf("%s, window %v: %q is at %v-%v in a view of %v", c.name, window, row.text, at.X, right, view.Width)
					}
				})
			}
		}
	}
}

// eachRow calls visit for the buttons shown in object.
func eachRow(object fyne.CanvasObject, visit func(*tapRow)) {
	if !object.Visible() {
		return
	}
	switch object := object.(type) {
	case *tapRow:
		visit(object)
	case *fyne.Container:
		for _, child := range object.Objects {
			eachRow(child, visit)
		}
	}
}

// The lines of a wrapping row end at its right edge when asked, and an
// object wider than the row gets the row's width.
func TestWrapLayoutKeepsInside(t *testing.T) {
	block := func(width, height float32) *canvas.Rectangle {
		rect := canvas.NewRectangle(color.Black)
		rect.SetMinSize(fyne.NewSize(width, height))
		return rect
	}
	first, second, wide := block(100, 20), block(60, 30), block(400, 20)
	row := container.New(&wrapLayout{gap: 10, right: true}, first, second, wide)
	row.Resize(fyne.NewSize(200, 100))
	for _, c := range []struct {
		name string
		got  fyne.CanvasObject
		at   fyne.Position
		size fyne.Size
	}{
		{"first", first, fyne.NewPos(30, 5), fyne.NewSize(100, 20)},
		{"second", second, fyne.NewPos(140, 0), fyne.NewSize(60, 30)},
		{"too wide", wide, fyne.NewPos(0, 40), fyne.NewSize(200, 20)},
	} {
		if c.got.Position() != c.at || c.got.Size() != c.size {
			t.Errorf("%s: at %v, %v, want %v, %v", c.name, c.got.Position(), c.got.Size(), c.at, c.size)
		}
	}
	if height := row.MinSize().Height; height != 60 {
		t.Errorf("the row is %v high, want 60", height)
	}
}
