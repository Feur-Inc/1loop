// SPDX-License-Identifier: MPL-2.0

package ui

// A subchat the user converts to a normal chat (agent/subchat_detach.go):
// from its menu in the sidebar or the button beside its title, on this
// computer or on the server the window shows.

import (
	"errors"
	"net/http"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

// iconDetach is a conversation with an arrow out of it.
var iconDetach = lineIcon("detach", `<path d="M7.5 3.5h-4A1.5 1.5 0 0 0 2 5v4.5A1.5 1.5 0 0 0 3.5 11h.75v2.5L7 11h4a1.5 1.5 0 0 0 1.5-1.5v-1"/><path d="M10.5 2H14v3.5"/><path d="M14 2 8.5 7.5"/>`)

// newDetachButton is the button beside an open subchat's title, shown with
// the link to its parent.
func (ui *desktopUI) newDetachButton() *tapRow {
	button := newRow("", iconDetach, styleChip, func() { ui.focused().detachOpen() })
	button.onHover = func(in bool) {
		if in {
			ui.tips.show(button, agent.DetachAction)
		} else {
			ui.tips.hide()
		}
	}
	button.Hide()
	return button
}

// detachOpen is the button beside the title.
func (ui *desktopUI) detachOpen() {
	ui.tips.hide()
	if chat := ui.current; chat != nil && chat.server != nil {
		chat.server.askDetach(chat.serverID)
	} else if chat != nil {
		ui.askDetach(chat)
	}
}

// confirmDetach asks before converting a subchat, saying what changes.
func (ui *desktopUI) confirmDetach(text string, run func()) {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	var dialog *sheet
	dialog = ui.modal(agent.DetachAction+"?", label, 460, nil,
		newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }),
		newRow("Convert", nil, stylePrimary, func() { dialog.Hide(); run() }))
}

// askDetach converts a subchat of this computer once the user confirms.
func (ui *desktopUI) askDetach(chat *conversation) {
	if chat.Subchat == nil {
		return
	}
	parent := ""
	if found := ui.parentOf(chat); found != nil {
		parent = found.Title
	}
	working := chat.run != nil || chat.runningBackgroundTasks() > 0
	ui.confirmDetach(agent.DetachWarning(chat.Title, parent, working, false, len(ui.subtreeOf(chat))), func() { ui.detach(chat) })
}

// detach takes a subchat out of its parent's hands. Its turn, its queue,
// its tasks and its own subchats are left alone. One that was deleted, or
// is a normal chat already, stays as it is.
func (ui *desktopUI) detach(chat *conversation) {
	link := chat.Subchat
	if link == nil || ui.chatByID(chat.ID) != chat {
		return
	}
	parent := ui.parentOf(chat)
	info := ui.subchatInfo(chat)
	due := link.ReportDue(chat.ReportTo, chat.run != nil, chat.runningBackgroundTasks() > 0 || ui.treeWorking(chat))

	chat.Subchat = nil
	chat.ReportTo = agent.WithoutReportTo(chat.ReportTo, link.Parent)
	// It worked in the folder 1loop made for its parent: a chat with no
	// folder too, now. The folder goes with the last chat in it.
	if folder := agent.ScratchOf(ui.scratchBase(), chat.Config.Workspace); folder != "" && chat.Config.MachineID == "" {
		chat.Config.Scratch = folder
		if view := ui.viewOf(chat); view.current == chat {
			view.cfg.Scratch = folder
		}
	}
	title := ""
	if parent != nil {
		title = parent.Title
	}
	ui.addItem(chat, agent.ChatItem{Kind: "note", Text: agent.DetachedNote(title)})
	if parent != nil && (due || parent.run != nil) {
		sender := agent.ChatSender{ID: chat.ID, Title: agent.SubchatTitle(chat.Title), Hops: chat.hops + 1}
		ui.wake(parent, agent.DetachedNotice(sender, info, due))
		if view := ui.viewOf(parent); view.current == parent && parent.run != nil {
			view.renderQueue() // it waits there for the turn's next step
		}
	}
	ui.touchOrder(localTarget, "", chat.ID) // first among its project's chats, where the user finds it
	if parent != nil {
		ui.panel.todoChanged(parent) // its Tasks tab no longer lists it
	}
	ui.remote.metaChanged(chat)
	ui.updateHeader()
	ui.renderChats()
	ui.save()
}

// detachChat converts a subchat asked from the phone or the browser, which
// confirmed it.
func (server *remoteServer) detachChat(writer http.ResponseWriter, req *http.Request) {
	found := false
	server.onUI(func() {
		if chat := server.ui.chatByID(req.PathValue("id")); chat != nil {
			found = true
			server.ui.detach(chat)
		}
	})
	if !found {
		core.Fail(writer, http.StatusNotFound, "This chat no longer exists")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// cannotDetach says a server's refusal comes from an older version, which has
// no such route, and not from a chat that is gone.
func cannotDetach(err error) bool {
	var refused remoteError
	return errors.As(err, &refused) && (refused.status == http.StatusNotFound && strings.HasPrefix(refused.message, "404") || refused.status == http.StatusMethodNotAllowed)
}

// askDetach converts a subchat of the server once the user confirms.
func (remote *remoteDesktop) askDetach(id string) {
	var chat remoteapi.Chat
	for _, listed := range remote.chats {
		if listed.ID == id {
			chat = listed
		}
	}
	if chat.Parent == "" {
		return
	}
	ui := remote.parent
	text := agent.DetachWarning(chat.Title, remote.parentTitle(id), chat.Running, chat.Queued, len(serverSubtree(remote.chats, id)))
	ui.confirmDetach(text, func() {
		remote.act("/api/chats/"+id+"/detach", map[string]any{}, remoteAction{key: "detach:" + id, done: func(err error) {
			switch {
			case cannotDetach(err):
				ui.notice(agent.DetachAction, "This server cannot convert a subchat yet: update 1loop on it.")
			case err != nil:
				remote.failed(agent.DetachAction, err)
			default:
				ui.touchOrder(ui.activeTarget(), "", id)
				ui.renderChats()
			}
		}})
	})
}
