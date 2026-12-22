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

func (server *headlessServer) subchatsLocked(parent *serverChat) []*serverChat {
	var out []*serverChat
	for _, chat := range server.chats {
		if chat.Subchat != nil && chat.Subchat.Parent == parent.ID {
			out = append(out, chat)
		}
	}
	return out
}

func (server *headlessServer) parentLocked(chat *serverChat) *serverChat {
	if chat.Subchat == nil {
		return nil
	}
	return server.chatLocked(chat.Subchat.Parent)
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
	return server.ownWorktreeLocked(chat, []*serverChat{chat})
}

// ownWorktreeLocked is chat's worktree when no chat but those of group
// works there, "" otherwise.
func (server *headlessServer) ownWorktreeLocked(chat *serverChat, group []*serverChat) string {
	if chat.Subchat == nil || chat.Subchat.Branch == "" { // a branch: it was given a worktree
		return ""
	}
	for _, other := range server.chats {
		if !slices.Contains(group, other) && other.Config.Workspace == chat.Config.Workspace {
			return ""
		}
	}
	return chat.Config.Workspace
}

// subtreeLocked are the chats under chat, at every level, parents first.
func (server *headlessServer) subtreeLocked(chat *serverChat) []*serverChat {
	parents := map[string]string{}
	for _, other := range server.chats {
		parents[other.ID] = ""
		if other.Subchat != nil {
			parents[other.ID] = other.Subchat.Parent
		}
	}
	var out []*serverChat
	for _, id := range agent.SubchatSubtree(chat.ID, parents) {
		if found := server.chatLocked(id); found != nil {
			out = append(out, found)
		}
	}
	return out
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

// subchatDepthLocked is a chat's level: 0 for a chat a user started, 1 for
// its subchat, 2 for theirs (agent.MaxSubchatDepth).
func (server *headlessServer) subchatDepthLocked(chat *serverChat) int {
	return agent.SubchatDepth(chat.ID, func(id string) string {
		if found := server.chatLocked(id); found != nil && found.Subchat != nil && server.chatLocked(found.Subchat.Parent) != nil {
			return found.Subchat.Parent
		}
		return ""
	})
}

// stopTreeLocked stops a chat's turn, and those of the subchats under it.
func (server *headlessServer) stopTreeLocked(chat *serverChat, depth int) {
	server.stopTreeNoDrainLocked(chat, depth)
	if depth == 0 {
		server.drainSubchatQueueLocked()
	}
}

func (server *headlessServer) stopTreeNoDrainLocked(chat *serverChat, depth int) {
	if chat.QueuedSubchat != nil {
		server.cancelQueuedSubchatNoDrainLocked(chat)
	}
	if chat.run != nil {
		chat.run.cancel()
	}
	if depth > agent.MaxSubchatDepth { // a loop of links: stop there
		return
	}
	for _, sub := range server.subchatsLocked(chat) {
		server.stopTreeNoDrainLocked(sub, depth+1)
	}
}

// treeWorkingLocked says whether a subchat under chat, at any depth, works.
func (server *headlessServer) treeWorkingLocked(chat *serverChat, depth int) bool {
	for _, sub := range server.subchatsLocked(chat) {
		if sub.run != nil || sub.QueuedSubchat != nil || depth < agent.MaxSubchatDepth && server.treeWorkingLocked(sub, depth+1) {
			return true
		}
	}
	return false
}

// subchatAccess is what the chat's subchat tool reaches: its subchats, and
// in a subchat its parent's title.
func (server *headlessServer) subchatAccess(chat *serverChat) *agent.SubchatAccess {
	access := &agent.SubchatAccess{
		MaxSubchats: server.effectiveMaxSubchatsLocked(),
		List: func(context.Context) (list []agent.SubchatInfo) {
			server.mu.Lock()
			defer server.mu.Unlock()
			for _, sub := range server.subchatsLocked(chat) {
				list = append(list, server.subchatInfoLocked(sub))
			}
			return list
		},
		Stop: func(_ context.Context, id string) error {
			server.mu.Lock()
			defer server.mu.Unlock()
			sub := server.chatLocked(id)
			if sub == nil || sub.Subchat == nil || sub.Subchat.Parent != chat.ID {
				return fmt.Errorf("No subchat %s here", id)
			}
			if sub.run == nil && sub.QueuedSubchat == nil && !server.treeWorkingLocked(sub, 0) {
				return agent.SubchatNotWorking(server.subchatInfoLocked(sub))
			}
			server.stopTreeLocked(sub, 0)
			return nil
		},
	}
	if chat.Subchat != nil {
		access.ParentTitle = "(deleted)"
		if parent := server.parentLocked(chat); parent != nil {
			access.ParentTitle = parent.Title
		}
		access.Depth = server.subchatDepthLocked(chat)
	}
	if agent.SubchatLimit(access.Depth) != "" { // the deepest level: no subchat of its own
		return access
	}
	access.Start = func(ctx context.Context, request agent.SubchatRequest) (agent.SubchatInfo, error) {
		return server.startSubchat(ctx, chat, request)
	}
	access.ForkSize = func(context.Context) int {
		server.mu.Lock()
		defer server.mu.Unlock()
		return agent.ContextUsed(chat.History)
	}
	access.Model = func(_ context.Context, name string) (string, error) {
		server.mu.Lock()
		defer server.mu.Unlock()
		found, err := agent.ChooseSubchatModel(server.choicesForLocked(chat.Config), name, chat.Config)
		return found.Display(), err
	}
	access.Effort = func(_ context.Context, model, effort string) (string, error) {
		server.mu.Lock()
		defer server.mu.Unlock()
		return agent.ResolveSubchatEffort(server.choicesForLocked(chat.Config), model, effort, chat.Config)
	}
	return access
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
		found, err := agent.ChooseSubchatModel(server.choicesForLocked(parent.Config), request.Model, parent.Config)
		if err != nil {
			server.mu.Unlock()
			return agent.SubchatInfo{}, err
		}
		choice = &found
	}
	effort, err := agent.ResolveSubchatEffort(server.choicesForLocked(parent.Config), request.Model, request.Effort, parent.Config)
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
	if request.Isolation == "worktree" {
		var err error
		if created, note, err = agent.SubchatWorktree(ctx, gitrepo.Local, cfg.Workspace, request.Title, id); err != nil {
			return agent.SubchatInfo{}, fmt.Errorf("Could not make the subchat's worktree: %v", err)
		}
		if created.Path != "" {
			gitTarget{server}.Opened(project, created.Path)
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
	case agent.SubchatLimit(server.subchatDepthLocked(parent)) != "":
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
