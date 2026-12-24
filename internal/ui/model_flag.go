// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
)

// The card a chat shows when a Claude model's safeguards flagged a request
// (agent/model_flag.go): another model answered, or the turn ended and the
// user chooses how to go on.

const flagHelp = "https://code.claude.com/docs/en/model-config#automatic-model-fallback"

func (ui *desktopUI) flagCard(chat *conversation, index int) fyne.CanvasObject {
	item := chat.Items[index]
	flag := *item.Flag
	model := agent.ModelName(flag.Model)
	title, body := "Session paused", model+"'s safeguards flagged this message, so Claude Code stopped before answering. Ordinary work can be flagged by mistake."
	switch {
	case flag.Local:
		title, body = "A subagent used "+agent.ModelName(flag.Fallback), model+"'s safeguards flagged its request. This chat keeps its model."
	case flag.Fallback != "":
		title, body = "Switched to "+agent.ModelName(flag.Fallback), model+"'s safeguards flagged this message, so Claude Code answered it with "+agent.ModelName(flag.Fallback)+". This chat stays on it until you choose another model. Ordinary work can be flagged by mistake."
	}
	heading := textLine(title, 14.5, colText)
	heading.TextStyle.Bold = true
	icon := canvas.NewImageFromResource(tinted(iconShield, colAmber))
	icon.SetMinSize(fyne.NewSquareSize(16))
	text := newFlowText(plainSpans(body), 13.5, colMuted)
	text.tail, text.tight = "", true
	lines := []fyne.CanvasObject{container.New(layout.NewCustomPaddedHBoxLayout(8), container.NewCenter(icon), heading), container.NewStack(text, newSelectLayer(ui, text))}
	if about := flag.FlagSubject(); about != "" {
		lines = append(lines, textLine("Details: "+about+" safeguards", 12.5, colFaint))
	}
	more := newRow("Learn more", nil, styleChip, func() { openLink(flagHelp) })
	buttons := []fyne.CanvasObject{more, layout.NewSpacer()}
	at := userItemBefore(chat, index)
	if flag.Fallback == "" && at >= 0 {
		edit := newRow("Edit prompt and retry", nil, styleOutline, func() { ui.editMessage(chat, at) })
		buttons = append(buttons, edit)
		if other := flag.Alternative(); other != "" && ui.canUseModel(chat, other) {
			buttons = append(buttons, newRow("Switch to "+agent.ModelName(other), nil, stylePrimary, func() { ui.retryWithModel(chat, index, other) }))
		}
	}
	lines = append(lines, padded(4, 0, 0, 0, container.New(&flagButtonsLayout{}, buttons...)))
	return padded(4, 4, 0, 0, surface(container.New(layout.NewCustomPaddedVBoxLayout(8), lines...), colSurface, colBorder, 12, 14))
}

// flagButtonsLayout is a line of buttons, the first at the left and the
// others at the right; one under the other where the chat is narrow.
type flagButtonsLayout struct{ width float32 }

const flagButtonsGap = 8

func (spec *flagButtonsLayout) stacked(o []fyne.CanvasObject) bool {
	needed := float32(0)
	for _, object := range o {
		needed += object.MinSize().Width + flagButtonsGap
	}
	return spec.width > 0 && needed-flagButtonsGap > spec.width
}

func (spec *flagButtonsLayout) MinSize(o []fyne.CanvasObject) fyne.Size {
	var size fyne.Size
	stacked := spec.stacked(o)
	for _, object := range o {
		least := object.MinSize()
		size.Width = fyne.Max(size.Width, least.Width)
		if stacked && least.Height > 0 {
			size.Height += least.Height + flagButtonsGap
		} else {
			size.Height = fyne.Max(size.Height, least.Height)
		}
	}
	return size
}

func (spec *flagButtonsLayout) Layout(o []fyne.CanvasObject, size fyne.Size) {
	spec.width = size.Width
	if spec.stacked(o) {
		y := float32(0)
		for i := len(o) - 1; i >= 0; i-- { // the main button first
			least := o[i].MinSize()
			if least.Height == 0 {
				continue
			}
			o[i].Resize(fyne.NewSize(fyne.Min(size.Width, least.Width), least.Height))
			o[i].Move(fyne.NewPos(0, y))
			y += least.Height + flagButtonsGap
		}
		return
	}
	x := size.Width
	for i := len(o) - 1; i >= 0; i-- {
		least := o[i].MinSize()
		o[i].Resize(least)
		x -= least.Width
		if i == 0 {
			x = 0
		}
		o[i].Move(fyne.NewPos(x, (size.Height-least.Height)/2))
		x -= flagButtonsGap
	}
}

// serverModel is the label of a server's model that runs the Claude model id
// with a chat's account, "" when it offers none.
func (remote *remoteDesktop) serverModel(chat *conversation, id string) string {
	// The chat's model as last heard: an opened chat waits for the server's.
	shown := chat.Config.Model
	if remote.current == chat.serverID && remote.meta.Model != "" {
		shown = remote.meta.Model
	}
	account := ""
	for _, model := range remote.models {
		if model.Label == shown {
			account = model.Account
		}
	}
	if account == "" { // a model its list does not have: its one Claude Code account, if so
		for _, other := range remote.accounts {
			if other.Provider != "claudecode" {
				continue
			}
			if account != "" {
				return ""
			}
			account = other.ID
		}
	}
	label := ""
	for _, model := range remote.models {
		if account == "" || model.Account != account || model.ID == "default" {
			continue
		}
		if model.ID == id {
			return model.Label
		}
		// An alias ("opus") says which version it is only in its name.
		if name, _, _ := strings.Cut(model.Name, " · "); label == "" && strings.TrimPrefix(name, "Claude ") == agent.ModelName(id) {
			label = model.Label
		}
	}
	return label
}

// canUseModel tells whether the chat can go on with the Claude model id:
// Claude Code takes any model's full ID here, a server one of its list.
func (ui *desktopUI) canUseModel(chat *conversation, id string) bool {
	return chat.server == nil || chat.server.serverModel(chat, id) != ""
}

// setChatModel gives a chat the Claude model id, by its place in the
// connection's list or else by its full ID.
func (ui *desktopUI) setChatModel(chat *conversation, id string) {
	view := ui.viewOf(chat)
	label, choice, listed := agent.FindClaudeModel(ui.choices, chat.Config.ConnectionID, id)
	if listed {
		id = choice.ID
	}
	chat.Config.Model, chat.Config.DefaultPreset = id, false
	if chat != view.current {
		ui.remote.metaChanged(chat)
		return
	}
	if listed {
		view.model.Selected = label
		view.selectModel(choice)
		return
	}
	view.cfg.Model, view.cfg.DefaultPreset = id, false
	view.displayMissingChatModel(id)
	ui.remote.metaChanged(chat)
}

// retryWithModel answers the flagged message again with another model.
func (ui *desktopUI) retryWithModel(chat *conversation, index int, id string) {
	if remote := chat.server; remote != nil {
		label := remote.serverModel(chat, id)
		if label == "" { // gone since the card was drawn
			ui.notice("Model", "The server no longer offers "+agent.ModelName(id)+" with this chat's account.")
			return
		}
		remote.act("/api/model", map[string]string{"chat": chat.serverID, "label": label}, remoteAction{key: "model:label:" + chat.serverID, title: "Model", done: func(err error) {
			if err != nil {
				ui.notice("Model", err.Error())
				return
			}
			ui.retryMessage(chat, index)
		}})
		return
	}
	if !ui.versionReady(chat) {
		return
	}
	ui.setChatModel(chat, id)
	ui.save()
	ui.retryMessage(chat, index)
}
