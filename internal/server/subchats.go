// SPDX-License-Identifier: MPL-2.0

package server

// Subchats on the server (agent/subchats.go): the chats a conversation
// started, their state in its meta for the clients, and the reports their
// turns send back to it.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/gitrepo"
)

// subchatTreeLocked is the tree of the server's chats
// (agent/subchat_tree.go).
func (server *headlessServer) subchatTreeLocked() agent.SubchatTree[*serverChat] {
	return agent.SubchatTree[*serverChat]{
		Chats: server.chats,
		Node: func(chat *serverChat) agent.SubchatNode {
			return agent.SubchatNode{ID: chat.ID, Link: chat.Subchat, Folder: chat.Config.Workspace, Machine: chat.Config.MachineID,
				Working: chat.run != nil || chat.QueuedSubchat != nil}
		},
		Worktree: func(folder string) bool { return server.worktrees[folder] != "" },
	}
}

func (server *headlessServer) subchatsLocked(parent *serverChat) []*serverChat {
	return server.subchatTreeLocked().Subchats(parent)
}

func (server *headlessServer) parentLocked(chat *serverChat) *serverChat {
	return server.subchatTreeLocked().Parent(chat)
}

func (server *headlessServer) subchatInfoLocked(chat *serverChat) agent.SubchatInfo {
	waiting := chat.run != nil && (chat.run.approval != nil || chat.run.question != nil)
	used := agent.ContextUsed(chat.History)
	if chat.run != nil && chat.run.used > 0 {
		used = chat.run.used
	}
	state := agent.SubchatState(chat.run != nil, waiting, chat.Subchat.Ended)
	if chat.QueuedSubchat != nil {
		state = agent.SubchatQueued
	}
	return agent.SubchatInfo{ID: chat.ID, Title: chat.Title, State: state,
		Folder: chat.Config.Workspace, Branch: chat.Subchat.Branch, Model: server.labelLocked(chat.Config),
		Used: used, Last: agent.LastAnswer(chat.Items), Provider: chat.Config.Provider}
}

// subchatWorktreeLocked is the worktree a subchat was given, "" when it
// shares a folder or another chat works there too.
func (server *headlessServer) subchatWorktreeLocked(chat *serverChat) string {
	if own := server.treeWorktreesLocked([]*serverChat{chat}); len(own) > 0 {
		return own[0]
	}
	return ""
}

// treeWorktreesLocked are the worktrees that go with the chats of group.
func (server *headlessServer) treeWorktreesLocked(group []*serverChat) []string {
	return server.subchatTreeLocked().Worktrees(group)
}

// wakeLocked gives chat a message that is not its user's: a task's end,
// another chat's message or a turn's report (chats.go). It joins the
// running turn, or starts one, which reports to the chats that caused it.
func (server *headlessServer) wakeLocked(chat *serverChat, message agent.Message) {
	if server.chatLocked(chat.ID) != chat || server.closing || server.ctx.Err() != nil {
		return
	}
	parent := ""
	if chat.Subchat != nil {
		parent = chat.Subchat.Parent
	}
	chat.ReportTo = agent.ReportTo(chat.ReportTo, message, parent)
	if chat.run != nil {
		chat.steer = append(chat.steer, message)
		server.changedLocked(chat, -1)
		return
	}
	server.runLocked(chat, message)
}

// stopTreeLocked stops a chat's turn, and those of the subchats under it.
func (server *headlessServer) stopTreeLocked(chat *serverChat) {
	for _, member := range server.subchatTreeLocked().With(chat) {
		if member.QueuedSubchat != nil {
			server.cancelQueuedSubchatNoDrainLocked(member)
		}
		if member.run != nil {
			member.run.cancel()
		}
	}
	server.drainSubchatQueueLocked()
}

// subchatAccess is what the chat's subchat tool reaches.
func (server *headlessServer) subchatAccess(chat *serverChat) *agent.SubchatAccess {
	return agent.SubchatHost[*serverChat]{
		Do: func(_ context.Context, f func()) {
			server.mu.Lock()
			defer server.mu.Unlock()
			f()
		},
		Tree:    server.subchatTreeLocked,
		Info:    server.subchatInfoLocked,
		Title:   func(chat *serverChat) string { return chat.Title },
		Config:  func(chat *serverChat) agent.Config { return chat.Config },
		History: func(chat *serverChat) []agent.Message { return chat.History },
		Choices: func() map[string]agent.ModelChoice { return server.choices },
		Stop:    server.stopTreeLocked,
		Start:   server.startSubchat,
		Most:    server.effectiveMaxSubchatsLocked(),
	}.Access(chat)
}

// startSubchat makes and starts a subchat of parent, in a worktree of the
// server's project when asked.
func (server *headlessServer) startSubchat(ctx context.Context, parent *serverChat, request agent.SubchatRequest) (agent.SubchatInfo, error) {
	server.mu.Lock()
	if server.chatLocked(parent.ID) != parent {
		server.mu.Unlock()
		return agent.SubchatInfo{}, fmt.Errorf("The conversation was deleted")
	}
	var choice *agent.ModelChoice
	if request.Model != "" {
		found, err := agent.ChooseSubchatModel(server.choices, request.Model, parent.Config)
		if err != nil {
			server.mu.Unlock()
			return agent.SubchatInfo{}, err
		}
		choice = &found
	}
	effort, err := agent.ResolveSubchatEffort(server.choices, request.Model, request.Effort, parent.Config)
	if err != nil {
		server.mu.Unlock()
		return agent.SubchatInfo{}, err
	}
	cfg := agent.SubchatConfig(parent.Config, choice, effort)
	var history []agent.Message
	var items []agent.ChatItem
	if request.Context == "fork" {
		agent.ForkConfig(&cfg, parent.Config)
		history = agent.ForkHistory(parent.History)
		items = slices.Clone(parent.Items)
	}
	machine := server.attachmentMachineLocked(cfg.MachineID)
	project := cfg.Workspace
	if server.worktreeLocked(project) {
		project = server.worktrees[project]
	}
	server.mu.Unlock()

	id := core.Identifier()[:16]
	var created gitrepo.Created
	note := ""
	if request.Isolation == "worktree" && cfg.MachineID != "" {
		note = agent.NoMachineWorktree
	} else if request.Isolation == "worktree" {
		var err error
		if created, note, err = agent.SubchatWorktree(ctx, gitrepo.Local, cfg.Workspace, request.Title, id); err != nil {
			return agent.SubchatInfo{}, fmt.Errorf("Could not make the subchat's worktree: %v", err)
		}
		if created.Path != "" {
			server.listWorktree(project, created.Path)
			cfg.Workspace = created.Path
		}
	}
	files, err := agent.DeliverFiles(ctx, machine, cfg.Workspace, request.Attachments.Files)
	if err != nil {
		if created.Path != "" { // no subchat works in it: it goes
			go func() {
				if _, err := agent.RemoveSubchatWorktree(context.WithoutCancel(ctx), gitrepo.Local, created.Path, true); err == nil {
					gitTarget{server}.Removed(project, created.Path)
				}
			}()
		}
		return agent.SubchatInfo{}, err
	}

	server.mu.Lock()
	defer server.mu.Unlock()
	if server.chatLocked(parent.ID) != parent {
		if created.Path != "" { // no subchat works in it: it goes
			go func() {
				if _, err := agent.RemoveSubchatWorktree(context.WithoutCancel(ctx), gitrepo.Local, created.Path, true); err == nil {
					gitTarget{server}.Removed(project, created.Path)
				}
			}()
		}
		return agent.SubchatInfo{}, fmt.Errorf("The conversation was deleted")
	}
	sub := &serverChat{ID: id, Title: request.Title, Config: cfg, History: history, Items: items,
		Todo: &agent.TodoState{}, Cache: &agent.ContextCache{},
		Subchat: &agent.SubchatLink{Parent: parent.ID, Branch: created.Branch}, ReportTo: []string{parent.ID}}
	if request.Context == "fork" {
		server.addLocked(sub, agent.ChatItem{Kind: "note", Text: "Forked from “" + parent.Title + "”"})
	}
	server.chats = append([]*serverChat{sub}, server.chats...)
	queued, queueReason := server.startOrQueueSubchatLocked(sub, agent.PromptMessage(request.Brief, request.Attachments.Images, files))
	server.broadcastLocked("meta", server.metaLocked(parent))
	server.scheduleSaveLocked()
	info := server.subchatInfoLocked(sub)
	if queued && queueReason != "" {
		if note != "" {
			note += "\n" + queueReason
		} else {
			note = queueReason
		}
	}
	info.Note = note
	return info, nil
}

// subchatCommandLocked is /subchat <brief> sent in a chat: the user splits
// work off it, fresh and in its own worktree. The worktree is made in the
// background; the reply comes at once.
func (server *headlessServer) subchatCommandLocked(parent *serverChat, brief string) error {
	brief = strings.TrimSpace(brief)
	switch {
	case brief == "":
		return fmt.Errorf("Write what the subchat should do after /subchat: the task, the files and what done means")
	case parent == nil:
		return fmt.Errorf("Open the conversation to start the subchat from first")
	case agent.SubchatLimit(server.subchatTreeLocked().Depth(parent)) != "":
		return fmt.Errorf("This subchat is %d levels down, the most: start it from its parent", agent.MaxSubchatDepth)
	}
	running := 0
	for _, sub := range server.subchatsLocked(parent) {
		if agent.SubchatActive(server.subchatInfoLocked(sub)) {
			running++
		}
	}
	maxActive := max(agent.MaxRunningSubchats, server.effectiveMaxSubchatsLocked())
	if running >= maxActive {
		return fmt.Errorf("%d subchats of this chat are already working, the most at once", running)
	}
	title := []rune(agent.FirstLine(brief))
	if len(title) > 50 {
		title = title[:50]
	}
	request := agent.SubchatRequest{Title: string(title), Brief: brief, Context: "fresh", Isolation: "worktree"}
	go func() {
		if _, err := server.startSubchat(server.ctx, parent, request); err != nil {
			server.mu.Lock()
			defer server.mu.Unlock()
			if server.chatLocked(parent.ID) == parent {
				index := server.addLocked(parent, agent.ChatItem{Kind: "error", Text: "/subchat: " + err.Error()})
				server.changedLocked(parent, index)
			}
		}
	}()
	return nil
}

// serverRestarted is what cut a turn off, as its chat and the chats it
// reported to are told (agent.CutOffTurn).
const serverRestarted = "the server restarted"

// cutOffTurn is a turn the last stop of the server cut off: the chats it
// was to report to, and the message that resumes it (nil: it waits).
type cutOffTurn struct {
	chat     *serverChat
	reportTo []string
	resume   *agent.Message
}

// resumeCutOffLocked goes on after a restart with the turns it cut off
// (#584), once: those that can resume in their session do, then the chats
// they were to report to (a subchat's parent always) are told, with the
// last answer. start begins a turn (runLocked).
func (server *headlessServer) resumeCutOffLocked(start func(*serverChat, agent.Message)) {
	cutOffs := server.cutOffs
	server.cutOffs = nil
	cut := map[string]bool{}
	for _, turn := range cutOffs {
		cut[turn.chat.ID] = true
	}
	resumed := map[string]bool{}
	for _, turn := range cutOffs {
		chat := turn.chat
		// Deleted meanwhile, or the user already went on with it.
		if turn.resume == nil || server.chatLocked(chat.ID) != chat || chat.run != nil {
			continue
		}
		chat.ReportTo = server.reportToLocked(chat, turn.reportTo) // its end reports as the cut one would have
		chat.Resumed = true
		resumed[chat.ID] = true
		start(chat, *turn.resume)
	}
	for _, turn := range cutOffs {
		chat := turn.chat
		if server.chatLocked(chat.ID) != chat {
			continue
		}
		info := agent.SubchatInfo{ID: chat.ID, Title: agent.SubchatTitle(chat.Title), Folder: chat.Config.Workspace, Last: agent.LastAnswer(chat.Items)}
		if chat.Subchat != nil {
			info = server.subchatInfoLocked(chat)
		}
		sender := agent.ChatSender{ID: chat.ID, Title: info.Title, Hops: chat.hops + 1}
		for _, id := range server.reportToLocked(chat, turn.reportTo) {
			if target := server.chatLocked(id); target != nil {
				server.wakeLocked(target, agent.InterruptedReport(sender, relationLocked(target, chat), info, serverRestarted, resumed[chat.ID], cut[id]))
			}
		}
	}
	server.scheduleSaveLocked()
	if len(server.subchatQueue) > 0 {
		server.drainSubchatQueueLocked()
	}
}

// reportToLocked is reportTo with chat's parent, for a subchat whose
// parent is still there.
func (server *headlessServer) reportToLocked(chat *serverChat, reportTo []string) []string {
	reportTo = slices.Clone(reportTo)
	if parent := server.parentLocked(chat); parent != nil && !slices.Contains(reportTo, parent.ID) {
		reportTo = append(reportTo, parent.ID)
	}
	return reportTo
}
