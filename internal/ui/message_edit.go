// SPDX-License-Identifier: MPL-2.0

package ui

// Editing a message where it stands: its bubble becomes a text field, with
// Cancel and Save & send under it. Enter sends and Shift+Enter starts a new
// line, as in the prompt; Escape cancels. One message is edited at a time,
// and what was typed stays while the conversation is drawn again.

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
)

// messageEdit is the message being edited.
type messageEdit struct {
	chat  *conversation
	index int
	was   string     // the message's text
	text  string     // as edited so far
	entry *chatEntry // the same one however often the message is drawn: it keeps the keyboard
	view  *userImageView
	row   fyne.CanvasObject // the editor, in the message's place
	// the pictures beside the text, in the editor
	pictures *userImageView
}

// is says whether chat.Items[index] is the message being edited.
func (edit *messageEdit) is(chat *conversation, index int) bool {
	return edit != nil && edit.chat == chat && edit.index == index && index < len(chat.Items) && chat.Items[index].Text == edit.was
}

func (ui *desktopUI) editMessage(chat *conversation, index int) {
	if chat.server == nil && !ui.versionReady(chat) {
		return
	}
	view, ok := ui.liveView(chat, index).(*userImageView)
	if !ok {
		return
	}
	if ui.messageEdit.is(chat, index) && ui.messageEdit.view == view { // already
		ui.window.Canvas().Focus(ui.messageEdit.entry)
		return
	}
	if !ui.messageEdit.is(chat, index) {
		ui.closeMessageEdit()
		text := chat.Items[index].Text
		ui.messageEdit = &messageEdit{chat: chat, index: index, was: text, text: text}
	}
	ui.drawMessageEdit(view)
	ui.messageResized(view)
	entry := ui.messageEdit.entry
	ui.window.Canvas().Focus(entry)
	entry.Entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyPageDown}) // to the end, once its lines are wrapped
}

// drawMessageEdit puts the editor in the message's place. The pictures and
// files stay: they go with the new version.
func (ui *desktopUI) drawMessageEdit(view *userImageView) {
	edit := ui.messageEdit
	item := edit.chat.Items[edit.index]
	entry := edit.entry
	if entry == nil {
		entry = newChatEntry()
		entry.SetText(edit.text)
		typing := entry.OnChanged
		entry.OnChanged = func(text string) {
			edit.text = text
			typing(text)
		}
		entry.send, entry.steer, entry.escape = ui.sendMessageEdit, ui.sendMessageEdit, ui.closeMessageEdit
		entry.shortcut = ui.runShortcut
		entry.resized = func() { ui.messageResized(edit.view) }
	}

	content := container.NewVBox()
	pictures := &userImageView{pictures: newPictureStrip(4)}
	ui.setUserImages(pictures, item.Images)
	content.Add(pictures.pictures)
	if chips := fileChips(item.Files); chips != nil {
		content.Add(chips)
	}
	content.Add(entry)
	cancel := newRow("Cancel", nil, styleOutline, ui.closeMessageEdit)
	send := newRow("Save & send", nil, stylePrimary, ui.sendMessageEdit)
	edit.entry, edit.view, edit.pictures = entry, view, pictures
	hint := newFlowText(plainSpans("Starts a new version: the arrows go back to this one."), 12, colMuted)
	hint.tail, hint.tight = "", true
	edit.row = container.New(layout.NewCustomPaddedVBoxLayout(8), surface(content, colRaised, colAmber, 14, 2),
		container.New(&editFootLayout{hint: hint}, hint, container.New(layout.NewCustomPaddedHBoxLayout(8), cancel, send)))
	for _, object := range view.message.Objects {
		object.Hide()
	}
	view.message.Add(edit.row)
}

// editFootLayout sets the hint on the left of the buttons, or above them, on
// as many lines as it takes, where the chat has no room for both side by side.
type editFootLayout struct {
	hint    *flowText
	natural float32 // the hint's width on one line
	width   float32
}

func (l *editFootLayout) beside(buttons fyne.Size, width float32) bool {
	if l.natural == 0 {
		l.natural, _ = l.hint.extent()
		l.natural += 2 // a fraction of a pixel short, it would wrap
	}
	return l.natural+8+buttons.Width <= width
}

func (l *editFootLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	buttons := objects[1].MinSize()
	if l.width > 0 && !l.beside(buttons, l.width) {
		return fyne.NewSize(buttons.Width, objects[0].MinSize().Height+8+buttons.Height)
	}
	return buttons
}

func (l *editFootLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	l.width = size.Width
	buttons := objects[1].MinSize()
	width, top := size.Width, float32(0)
	beside := l.beside(buttons, size.Width)
	if beside {
		width = l.natural
	}
	l.hint.Resize(fyne.NewSize(width, l.hint.Size().Height))
	height := l.hint.MinSize().Height
	l.hint.Resize(fyne.NewSize(width, height))
	if beside {
		l.hint.Move(fyne.NewPos(0, (buttons.Height-height)/2))
	} else {
		l.hint.Move(fyne.NewPos(0, 0))
		top = height + 8
	}
	objects[1].Resize(buttons)
	objects[1].Move(fyne.NewPos(size.Width-buttons.Width, top))
}

// messageResized lays the conversation out again around a message.
func (ui *desktopUI) messageResized(view *userImageView) {
	ui.items.changed(view.box)
	ui.relayoutColumn()
}

// closeMessageEdit puts the message back as it was.
func (ui *desktopUI) closeMessageEdit() {
	edit := ui.messageEdit
	if edit == nil {
		return
	}
	ui.messageEdit = nil
	if ui.window.Canvas().Focused() == edit.entry {
		ui.window.Canvas().Focus(ui.prompt)
	}
	edit.view.message.Remove(edit.row)
	for _, object := range edit.view.message.Objects {
		object.Show()
	}
	if edit.chat == ui.current {
		ui.messageResized(edit.view)
	} else {
		ui.dropChatView(edit.chat) // kept with the editor's height
	}
}

// leaveMessageEdit gives the keyboard back to the prompt when another chat
// comes on screen: the message's text waits there.
func (ui *desktopUI) leaveMessageEdit(next *conversation) {
	if edit := ui.messageEdit; edit != nil && edit.chat != next && ui.window.Canvas().Focused() == fyne.Focusable(edit.entry) {
		ui.window.Canvas().Focus(ui.prompt)
	}
}

// sendMessageEdit starts a new version of the conversation at the message.
func (ui *desktopUI) sendMessageEdit() {
	edit := ui.messageEdit
	if edit == nil || edit.chat != ui.current || !edit.is(edit.chat, edit.index) {
		return
	}
	item := edit.chat.Items[edit.index]
	text := strings.TrimSpace(edit.text)
	if text == "" && len(item.Images) == 0 && len(item.Files) == 0 {
		return
	}
	if chat := edit.chat; chat.server != nil {
		if chat.server.current != chat.serverID {
			return // what is known of the running response is another chat's
		}
		if chat.server.meta.Running { // the server would refuse it, and the text would be lost
			ui.notice("Response in progress", "Stop the current response before editing or switching versions.")
			return
		}
		ui.closeMessageEdit()
		chat.server.action("/api/chats/"+chat.serverID+"/message", map[string]any{"index": edit.index, "action": "edit", "text": text})
		return
	}
	if !ui.versionReady(edit.chat) || !ui.ready() {
		return // the text stays
	}
	ui.closeMessageEdit()
	ui.startVersion(edit.chat, edit.index, agent.PromptMessage(text, item.Images, item.Files), false)
}
