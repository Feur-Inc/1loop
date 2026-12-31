// SPDX-License-Identifier: MPL-2.0

package server

// A subchat the user converts to a normal chat (agent/subchat_detach.go).

import (
	"log"
	"net/http"
	"slices"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

// detachChat is POST /api/chats/{id}/detach: the subchat becomes a normal
// chat, at work or not. A chat that is one already stays as it is.
func (server *headlessServer) detachChat(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		core.Fail(w, 404, "Chat not found")
		return
	}
	server.detachLocked(chat)
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

// detachLocked takes a subchat out of its parent's hands. Its turn, its
// queue, its tasks and its own subchats are left alone; one waiting in the
// subchat queue starts, as a message in a normal chat does.
func (server *headlessServer) detachLocked(chat *serverChat) {
	link := chat.Subchat
	if link == nil {
		return
	}
	parent := server.parentLocked(chat)
	info := server.subchatInfoLocked(chat)
	background := server.treeWorkingLocked(chat, 0) ||
		slices.ContainsFunc(chat.tasks.Snapshot(), func(task agent.BackgroundTaskInfo) bool { return task.Running })
	due := link.ReportDue(chat.ReportTo, chat.run != nil, background)

	chat.Subchat = nil
	chat.ReportTo = agent.WithoutReportTo(chat.ReportTo, link.Parent)
	for i, turn := range server.cutOffs { // a restart cut its turn off, and that was still to be told
		if turn.chat == chat {
			due = true
			server.cutOffs[i].reportTo = agent.WithoutReportTo(turn.reportTo, link.Parent)
		}
	}
	// It worked in the folder 1loop made for its parent: a chat with no
	// folder too, now. The folder goes with the last chat in it.
	if folder := agent.ScratchOf(server.scratchBase(), chat.Config.Workspace); folder != "" && chat.Config.MachineID == "" {
		chat.Config.Scratch = folder
	}
	title := ""
	if parent != nil {
		title = parent.Title
	}
	server.changedLocked(chat, server.addLocked(chat, agent.ChatItem{Kind: "note", Text: agent.DetachedNote(title)}))
	// First among its project's chats, where the user finds it.
	server.sidebar.Touch(time.Now().UnixNano(), remoteapi.ChatKey(chat.ID))
	if err := server.saveSettingsLocked(); err != nil {
		log.Printf("Unable to save the sidebar's order: %v", err)
	}

	if chat.QueuedSubchat != nil {
		brief := *chat.QueuedSubchat
		chat.QueuedSubchat, chat.QueuedReason = nil, ""
		server.subchatQueue = slices.DeleteFunc(server.subchatQueue, func(queued *serverChat) bool { return queued == chat })
		server.runLocked(chat, brief)
	}
	if parent != nil && (due || parent.run != nil) {
		sender := agent.ChatSender{ID: chat.ID, Title: agent.SubchatTitle(chat.Title), Hops: chat.hops + 1}
		server.noticeLocked(parent, agent.DetachedNotice(sender, info, due))
	}
	server.broadcastLocked("chats", server.chatsEventLocked())
	server.broadcastLocked("meta", server.metaLocked(chat))
	if parent != nil {
		server.broadcastLocked("meta", server.metaLocked(parent))
	}
	server.scheduleSaveLocked()
	server.drainSubchatQueueLocked() // it no longer counts among those at work
}

// noticeLocked wakes chat with message, unless its own turn is about to
// resume after a restart: the resumed turn reads it then, rather than a new
// one starting in its place.
func (server *headlessServer) noticeLocked(chat *serverChat, message agent.Message) {
	if chat.run == nil && slices.ContainsFunc(server.cutOffs, func(turn cutOffTurn) bool { return turn.chat == chat && turn.resume != nil }) {
		chat.steer = append(chat.steer, message)
		return
	}
	server.wakeLocked(chat, message)
}
