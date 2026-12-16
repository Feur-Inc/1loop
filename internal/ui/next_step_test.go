// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// rowsWith are the rows under object that show icon.
func rowsWith(object fyne.CanvasObject, icon fyne.Resource) []*tapRow {
	var found []*tapRow
	var walk func(fyne.CanvasObject)
	walk = func(object fyne.CanvasObject) {
		switch value := object.(type) {
		case *tapRow:
			if value.icon == icon {
				found = append(found, value)
			}
		case *fyne.Container:
			for _, child := range value.Objects {
				walk(child)
			}
		}
	}
	walk(object)
	return found
}

// The next-step card's × closes it without a reply (#869): the card goes,
// the chat stops waiting on the user, nothing is sent to the model, and it
// stays closed when the chat is drawn again.
func TestNextStepCardCloses(t *testing.T) {
	test.NewTempApp(t)
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1200, 800))
	args := `{"recap":"Done.","ask":"Ship it?","actions":[{"label":"Ship"}],"blocked":true}`
	chat := &conversation{ID: "c", Title: "Chat", Items: []agent.ChatItem{
		{Kind: "user", Text: "go"}, {Kind: "assistant", Text: "Did it."},
		{Kind: "tool", Tool: "wrap_up", Args: args, Text: "Shown."}, {Kind: "assistant", Text: "Closing."}}}
	ui.chats = []*conversation{chat}
	ui.openLocalChat(chat)
	ui.relayoutColumn()
	if _, blocked := agent.WrapUpStatus(chat.Items); !blocked {
		t.Fatal("the open card does not wait on the user")
	}
	closers := rowsWith(ui.nextStep, iconClose)
	if len(closers) != 1 {
		t.Fatalf("%d close buttons on the card", len(closers))
	}

	closers[0].onTap()
	if len(ui.nextStep.Objects) != 0 {
		t.Fatal("the card is still drawn")
	}
	if !chat.Items[2].Dismissed || len(chat.Items) != 4 || chat.run != nil || len(chat.steer) != 0 || len(chat.queue) != 0 {
		t.Fatalf("after closing: items %+v, run %v", chat.Items, chat.run != nil)
	}
	if _, blocked := agent.WrapUpStatus(chat.Items); blocked {
		t.Fatal("the chat still waits on the user")
	}

	ui.nextStepKey = "" // drawn again, as when the chat opens
	ui.syncNextStep()
	if len(ui.nextStep.Objects) != 0 {
		t.Fatal("the closed card came back")
	}
	chat.Items = append(chat.Items, agent.ChatItem{Kind: "user", Text: "something else"})
	if _, ok := answeredWrapUp(chat.Items, 4); ok {
		t.Fatal("the closed card is drawn above the next message")
	}
}
