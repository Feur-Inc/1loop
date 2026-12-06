// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"
)

// loopyBubbles lays bubbles out as Loopy's feed does, in a window: Loopy's
// and the user's ("me: " before the text), and returns them.
func loopyBubbles(t *testing.T, texts ...string) (*desktopUI, []*loopyBubble) {
	t.Helper()
	test.NewTempApp(t)
	ui := &desktopUI{desktopApp: &desktopApp{}, views: map[int]any{}, inLoopy: true}
	ui.chatSel.ui = ui
	ui.loopy = &loopyMode{ui: ui, feed: container.NewVBox()}
	var bubbles []*loopyBubble
	for _, text := range texts {
		mine := len(text) > 4 && text[:4] == "me: "
		if mine {
			text = text[4:]
		}
		bubble := newLoopyBubble(ui, text, mine, "")
		bubbles = append(bubbles, bubble)
		ui.loopy.feed.Add(padded(3, 3, 0, 0, bubble.row))
	}
	window := test.NewWindow(ui.loopy.feed)
	t.Cleanup(window.Close)
	window.Resize(fyne.NewSize(672, 600))
	ui.window = window
	return ui, bubbles
}

// Loopy's bubbles and the user's are selected as answers are: a word, and
// from one bubble to the next.
func TestLoopyBubblesAreSelectable(t *testing.T) {
	ui, bubbles := loopyBubbles(t, "Your train leaves at 9:14 tomorrow.", "me: Thanks, book a seat please")
	loopy, mine := bubbles[0].layer, bubbles[1].layer
	click(loopy, runeAt(t, loopy, "train", 1), 2, 0)
	selected(t, ui, "a double click in Loopy's bubble", "train")
	ui.chatSel.clicks.reset()
	click(mine, runeAt(t, mine, "seat", 1), 2, 0)
	selected(t, ui, "a double click in the user's bubble", "seat")

	ui.chatSel.clicks.reset()
	click(loopy, runeAt(t, loopy, "tomorrow", 0), 1, 0)
	click(mine, runeAt(t, mine, ", book", 0), 1, fyne.KeyModifierShift)
	selected(t, ui, "Shift+click from Loopy's bubble into the user's", "tomorrow.\n\nThanks")
}

// pressed is what the window gives a press at to, as Fyne's driver finds
// it (processMouseClicked): the topmost object taking taps or the mouse.
func pressed(root fyne.CanvasObject, at fyne.Position) fyne.CanvasObject {
	var found fyne.CanvasObject
	var walk func(fyne.CanvasObject, fyne.Position)
	walk = func(object fyne.CanvasObject, origin fyne.Position) {
		if !object.Visible() {
			return
		}
		pos, size := origin.Add(object.Position()), object.Size()
		if at.X < pos.X || at.Y < pos.Y || at.X >= pos.X+size.Width || at.Y >= pos.Y+size.Height {
			return
		}
		switch object.(type) {
		case fyne.Tappable, fyne.SecondaryTappable, fyne.DoubleTappable, fyne.Focusable, desktop.Mouseable:
			found = object
		}
		switch o := object.(type) {
		case *fyne.Container:
			for _, child := range o.Objects {
				walk(child, pos)
			}
		case fyne.Widget:
			for _, child := range test.WidgetRenderer(o).Objects() {
				walk(child, pos)
			}
		}
	}
	walk(root, fyne.Position{})
	return found
}

// A press on a bubble's text reaches its selection layer, in the window:
// nothing taking taps lies over it (#789).
func TestLoopyBubbleTextTakesThePress(t *testing.T) {
	ui, bubbles := loopyBubbles(t, "Your train leaves at 9:14 tomorrow.", "me: Thanks, book a seat please")
	for i, bubble := range bubbles {
		at := fyne.CurrentApp().Driver().AbsolutePositionForObject(bubble.layer).Add(runeAt(t, bubble.layer, "a", 0))
		if got := pressed(ui.window.Content(), at); got != bubble.layer {
			t.Fatalf("bubble %d: a press on its text goes to %T, want its selection layer", i, got)
		}
	}
}

// A right click opens the bubble's reactions, unless text is selected: the
// selection's menu (Copy…) opens then, not both. On the text the layer
// takes it, on the margins the bubble's tap.
func TestLoopyBubbleRightClickKeepsTheSelectionMenu(t *testing.T) {
	ui, bubbles := loopyBubbles(t, "Your train leaves at 9:14 tomorrow.")
	bubble := bubbles[0]
	reactions := 0
	bubble.onMenu = func() { reactions++ }
	tap := bubble.box.Objects[1].(*bubbleTap)
	right := &desktop.MouseEvent{Button: desktop.MouseButtonSecondary}
	bubble.layer.MouseDown(right)
	tap.TappedSecondary(&fyne.PointEvent{})
	if reactions != 2 {
		t.Fatalf("a right click with nothing selected opened the reactions %d times, want 2", reactions)
	}
	click(bubble.layer, runeAt(t, bubble.layer, "train", 1), 2, 0)
	selected(t, ui, "a double click", "train")
	bubble.layer.MouseDown(right)
	tap.TappedSecondary(&fyne.PointEvent{})
	if reactions != 2 {
		t.Fatal("a right click on selected text also opened the reactions")
	}
}
