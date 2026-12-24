// SPDX-License-Identifier: MPL-2.0

package ui

// Subchats on this computer (agent/subchats.go): the chats a conversation
// started, listed under it in the sidebar and in its panel's Tasks tab, and
// the reports their turns send back to it.

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/gitrepo"
)

var iconSubchat = lineIcon("subchat", `<path d="M3 3.5h7.5a1.5 1.5 0 0 1 1.5 1.5v3a1.5 1.5 0 0 1-1.5 1.5H7l-2.5 2v-2H3A1.5 1.5 0 0 1 1.5 8V5A1.5 1.5 0 0 1 3 3.5z"/><path d="M9 12.5h2.5l2 1.5v-1.5h.5a1 1 0 0 0 1-1v-2"/>`)

// subchatTree is the tree of this computer's chats (agent/subchat_tree.go).
func (ui *desktopUI) subchatTree() agent.SubchatTree[*conversation] {
	return agent.SubchatTree[*conversation]{
		Chats: ui.chats,
		Node: func(chat *conversation) agent.SubchatNode {
			return agent.SubchatNode{ID: chat.ID, Link: chat.Subchat, Folder: chat.Config.Workspace, Machine: chat.Config.MachineID, Working: chat.run != nil}
		},
		Worktree: func(folder string) bool { return ui.worktrees[folder] != "" },
	}
}

// subchatsOf are a chat's subchats, the newest first.
func (ui *desktopUI) subchatsOf(parent *conversation) []*conversation {
	return ui.subchatTree().Subchats(parent)
}

// parentOf is a subchat's parent, nil for another chat or a deleted parent.
func (ui *desktopUI) parentOf(chat *conversation) *conversation {
	if chat == nil {
		return nil
	}
	return ui.subchatTree().Parent(chat)
}

func (ui *desktopUI) subchatInfo(chat *conversation) agent.SubchatInfo {
	link := chat.Subchat
	waiting := chat.run != nil && (chat.run.approvalID != "" || chat.run.questionID != "")
	used := agent.ContextUsed(chat.History)
	if chat.run != nil && chat.run.turn != nil && chat.run.turn.usage > 0 {
		used = chat.run.turn.usage
	}
	return agent.SubchatInfo{ID: chat.ID, Title: chat.Title, State: agent.SubchatState(chat.run != nil, waiting, link.Ended),
		Folder: chat.Config.Workspace, Branch: link.Branch, Model: ui.modelName(chat.Config),
		Used: used, Last: agent.LastAnswer(chat.Items), Provider: chat.Config.Provider}
}

// subchatAccess is what the chat's subchat tool reaches.
func (ui *desktopUI) subchatAccess(chat *conversation) *agent.SubchatAccess {
	return agent.SubchatHost[*conversation]{
		Do:      ui.onUI,
		Tree:    ui.subchatTree,
		Info:    ui.subchatInfo,
		Title:   func(chat *conversation) string { return chat.Title },
		Config:  func(chat *conversation) agent.Config { return chat.Config },
		History: func(chat *conversation) []agent.Message { return chat.History },
		Choices: func() map[string]agent.ModelChoice { return ui.choices },
		Stop:    ui.stopSubchat,
		Start:   ui.startSubchat,
	}.Access(chat)
}

// startSubchat makes and starts a subchat of parent. It runs off the UI
// thread: making its worktree takes a moment.
func (ui *desktopUI) startSubchat(ctx context.Context, parent *conversation, request agent.SubchatRequest) (info agent.SubchatInfo, err error) {
	var cfg agent.Config
	var history []agent.Message
	var items []agent.ChatItem
	var machine agent.Machine
	ui.onUI(ctx, func() {
		if ui.chatByID(parent.ID) != parent {
			err = fmt.Errorf("The conversation was deleted")
			return
		}
		var choice *agent.ModelChoice
		if request.Model != "" {
			found, problem := agent.ChooseSubchatModel(ui.choices, request.Model, parent.Config)
			if problem != nil {
				err = problem
				return
			}
			choice = &found
		}
		effort, problem := agent.ResolveSubchatEffort(ui.choices, request.Model, request.Effort, parent.Config)
		if problem != nil {
			err = problem
			return
		}
		cfg = agent.SubchatConfig(parent.Config, choice, effort)
		machine = ui.attachmentMachine(cfg.MachineID)
		if request.Context == "fork" {
			agent.ForkConfig(&cfg, parent.Config)
			history = agent.ForkHistory(parent.History)
			items = slices.Clone(parent.Items)
		}
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return info, err
	}
	id := core.Identifier()[:16]
	var created gitrepo.Created
	note := ""
	if request.Isolation == "worktree" {
		if cfg.MachineID != "" {
			note = agent.NoMachineWorktree
		} else if created, note, err = agent.SubchatWorktree(ctx, gitrepo.Local, cfg.Workspace, request.Title, id); err != nil {
			return info, fmt.Errorf("Could not make the subchat's worktree: %v", err)
		}
	}
	var files []agent.FileAttachment
	if err == nil && len(request.Attachments.Files) > 0 { // copied into its workspace, as the composer's
		workspace := cfg.Workspace
		if created.Path != "" {
			workspace = created.Path
		}
		files, err = agent.DeliverFiles(ctx, machine, workspace, request.Attachments.Files)
	}
	ui.onUI(ctx, func() {
		if err != nil {
			return
		}
		if ui.chatByID(parent.ID) != parent {
			err = fmt.Errorf("The conversation was deleted")
			return
		}
		sub := &conversation{ID: id, Title: request.Title, Config: cfg, History: history, Items: items,
			Subchat: &agent.SubchatLink{Parent: parent.ID, Branch: created.Branch}, ReportTo: []string{parent.ID}}
		if created.Path != "" {
			if ui.worktrees == nil {
				ui.worktrees = map[string]string{}
			}
			ui.worktrees[created.Path] = ui.projectOf(cfg.Workspace)
			sub.Config.Workspace = created.Path
		}
		if request.Context == "fork" {
			sub.Items = append(sub.Items, agent.ChatItem{Kind: "note", Text: "Forked from “" + parent.Title + "”"})
		}
		ui.chats = append([]*conversation{sub}, ui.chats...)
		ui.startIn(sub, agent.PromptMessage(request.Brief, request.Attachments.Images, files), "")
		ui.panel.showTodo(parent) // its live state, beside the parent
		ui.panel.todoChanged(parent)
		info = ui.subchatInfo(sub)
		info.Note = note
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil && created.Path != "" && info.ID == "" { // no subchat works in it: it goes
		go func() {
			_, _ = agent.RemoveSubchatWorktree(context.WithoutCancel(ctx), gitrepo.Local, created.Path, true)
		}()
	}
	return info, err
}

// stopSubchat stops a subchat's turn, and those of the subchats under it.
func (ui *desktopUI) stopSubchat(sub *conversation) {
	for _, chat := range ui.subchatTree().With(sub) {
		if chat.run != nil {
			chat.run.cancel()
		}
	}
}

// subchatWorktree is the worktree a subchat of this computer was given,
// "" when it shares a folder or another chat works there too.
func (ui *desktopUI) subchatWorktree(chat *conversation) string {
	if own := ui.subchatTree().Worktrees([]*conversation{chat}); len(own) > 0 {
		return own[0]
	}
	return ""
}

// treeWorktrees are the worktrees deleting chat and its subchats leaves
// unused: those subchats were given and no other chat works in.
func (ui *desktopUI) treeWorktrees(chat *conversation) []string {
	tree := ui.subchatTree()
	return tree.Worktrees(tree.With(chat))
}

// confirmDeleteSubchat asks before deleting a chat whose subchats (or
// itself) have their own worktrees, and removes the worktrees and their
// branches with it unless the user keeps them.
func (ui *desktopUI) confirmDeleteSubchat(chat *conversation, text string) {
	folders := ui.treeWorktrees(chat)
	projects := map[string]string{}
	for _, folder := range folders {
		projects[folder] = ui.worktrees[folder]
	}
	title, detail := "Also remove its worktree and branch", "The folder "+worktreeFolder(folders[0])+" goes unless it has uncommitted changes; its branch only if merged."
	if chat.Subchat != nil && len(folders) == 1 && folders[0] == ui.subchatWorktree(chat) {
		title += " " + chat.Subchat.Branch
	} else {
		title = fmt.Sprintf("Also remove the %s of its subchats", core.Plural(len(folders), "worktree"))
		if len(folders) == 1 {
			title = "Also remove its subchat's worktree"
		}
		detail = "Each folder goes unless changed; each branch only if merged."
	}
	removeWorktree := true
	body := container.New(layout.NewCustomPaddedVBoxLayout(10), note(text),
		card(settingRow(title, detail, newToggle(true, func(on bool) { removeWorktree = on }))))
	var dialog *sheet
	remove := newRow("Delete", nil, stylePrimary, func() {
		dialog.Hide()
		ui.removeTree(chat)
		if !removeWorktree {
			return
		}
		go func() {
			for _, folder := range folders {
				ctx, cancel := context.WithTimeout(ui.ctx, time.Minute)
				kept, err := agent.RemoveSubchatWorktree(ctx, gitrepo.Local, folder, false)
				cancel()
				fyne.Do(func() {
					if err != nil {
						ui.notice("Worktree kept", folder+": "+err.Error())
						return
					}
					ui.forgetLocalWorktree(projects[folder], folder)
					if kept != "" {
						ui.notice("Worktree removed", kept)
					}
				})
			}
		}()
	})
	remove.danger = true
	dialog = ui.modal("Delete chat?", body, 500, nil, newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }), remove)
}

// worktreeFolder is a worktree's folder from its project's: .worktrees/…
func worktreeFolder(folder string) string {
	marker := string(filepath.Separator) + gitrepo.Folder + string(filepath.Separator)
	if i := strings.LastIndex(folder, marker); i >= 0 {
		return folder[i+1:]
	}
	return folder
}

// subchatCommand is /subchat <brief> in the composer.
func (ui *desktopUI) subchatCommand(brief string) {
	if problem := ui.splitOff(ui.current, brief); problem != "" {
		ui.notice("/subchat", problem)
		return
	}
	ui.prompt.clearSent()
}

// splitOff starts a subchat of parent for /subchat <brief>: the user splits
// work off it, fresh and in its own worktree. It says why not, if it cannot.
func (ui *desktopUI) splitOff(parent *conversation, brief string) string {
	brief = strings.TrimSpace(brief)
	switch {
	case brief == "":
		return "Write the task for the subchat: its files and what done means."
	case parent == nil:
		return "Open the conversation to start the subchat from first."
	case agent.SubchatLimit(ui.subchatTree().Depth(parent)) != "":
		return fmt.Sprintf("This subchat is %d levels down, the most: start it from “%s”.", agent.MaxSubchatDepth, parentTitle(ui, parent))
	}
	running := 0
	for _, sub := range ui.subchatsOf(parent) {
		if agent.SubchatActive(ui.subchatInfo(sub)) {
			running++
		}
	}
	if running >= agent.MaxRunningSubchats {
		return fmt.Sprintf("%d subchats of this chat are already working, the most at once.", running)
	}
	title := []rune(agent.FirstLine(brief))
	if len(title) > 36 {
		title = title[:36]
	}
	request := agent.SubchatRequest{Title: string(title), Brief: brief, Context: "fresh", Isolation: "worktree"}
	go func() {
		if _, err := ui.startSubchat(ui.ctx, parent, request); err != nil {
			fyne.Do(func() { ui.notice("/subchat", err.Error()) })
		}
	}()
	return ""
}

func parentTitle(ui *desktopUI, chat *conversation) string {
	if parent := ui.parentOf(chat); parent != nil {
		return parent.Title
	}
	return "its parent"
}

// startedSubchat is the subchat a start call made, from its result.
func startedSubchat(item agent.ChatItem) string {
	rest, ok := strings.CutPrefix(item.Text, "Started subchat ")
	if !ok || item.Tool != "subchat" {
		return ""
	}
	id, _, _ := strings.Cut(rest, " ")
	return id
}

// addSubchats lists a chat's subchats in its Tasks tab, after its
// background commands: their state, and Open and Stop.
func (panel *toolPanel) addSubchats(box *fyne.Container, chat *conversation) {
	if chat == nil {
		return
	}
	ui := panel.ui
	subs := ui.subchatsOf(chat)
	if len(subs) == 0 {
		return
	}
	title := textLine("Subchats", 16, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	total := 0
	for _, sub := range subs {
		total += ui.subchatInfo(sub).Used
	}
	box.Add(padded(22, 6, 0, 0, container.NewBorder(nil, nil, title, textLine(fmt.Sprintf("%s tokens together", core.CompactCount(total)), 12.5, colMuted))))
	for _, sub := range subs {
		sub := sub
		info := ui.subchatInfo(sub)
		status, state := "in_progress", "Working"
		switch info.State {
		case agent.SubchatWaiting:
			state = "Waiting for you"
		case agent.SubchatQueued:
			status, state = "pending", "Queued"
		case agent.SubchatDone:
			status, state = "completed", "Done"
		case agent.SubchatFailed:
			status, state = "pending", "Failed"
		case agent.SubchatStopped:
			status, state = "pending", "Stopped"
		}
		if info.Branch != "" {
			state += " · " + info.Branch
		}
		mark := newTaskMark(status, func() bool { return false })
		actions := container.NewHBox(newRow("Open", iconSubchat, styleChip, func() { ui.openChat(sub) }))
		if sub.run != nil {
			actions.Add(newRow("Stop", iconStop, styleChip, func() { ui.stopSubchat(sub) }))
		}
		name := newFitLabel(sub.Title, 13.5, colText)
		box.Add(padded(7, 7, 0, 0, container.NewBorder(nil, nil, container.NewVBox(mark), container.NewVBox(actions),
			padded(1, 0, 12, 8, container.NewVBox(name, textLine(state, 11.5, colMuted))))))
	}
	box.Add(layout.NewSpacer())
}

// openSubchat opens a subchat from its parent's start call: on this
// computer, or on the server the parent is on.
func (ui *desktopUI) openSubchat(parent *conversation, id string) {
	if parent.server != nil {
		parent.server.openChat(id)
		return
	}
	if sub := ui.chatByID(id); sub != nil {
		ui.openChat(sub)
	}
}

// openParent opens the open subchat's parent.
func (ui *desktopUI) openParent() {
	chat := ui.current
	if chat == nil {
		return
	}
	if chat.server != nil {
		if parent := chat.server.parentOf(chat.serverID); parent != "" {
			chat.server.openChat(parent)
		}
		return
	}
	if parent := ui.parentOf(chat); parent != nil {
		ui.openChat(parent)
	}
}

// showParentLink shows "Subchat of …" beside an open subchat's title.
func (ui *desktopUI) showParentLink() {
	if ui.parentLink == nil {
		return
	}
	title := ""
	if chat := ui.current; chat != nil && (ui.prefs == nil || !ui.prefs.open) {
		if chat.server != nil {
			title = chat.server.parentTitle(chat.serverID)
		} else if parent := ui.parentOf(chat); parent != nil {
			title = parent.Title
		}
	}
	if title == "" {
		ui.parentLink.Hide()
		return
	}
	if runes := []rune(title); len(runes) > 28 {
		title = string(runes[:28]) + "…"
	}
	ui.parentLink.SetText("Subchat of " + title)
	ui.parentLink.Show()
}

// parentOf is a server chat's parent, by its ID there.
func (remote *remoteDesktop) parentOf(id string) string {
	for _, chat := range remote.chats {
		if chat.ID == id {
			return chat.Parent
		}
	}
	return ""
}

// parentTitle is a server subchat's parent's title, "" for another chat.
func (remote *remoteDesktop) parentTitle(id string) string {
	parent := remote.parentOf(id)
	for _, chat := range remote.chats {
		if parent != "" && chat.ID == parent {
			return chat.Title
		}
	}
	return ""
}

// addSubchats lists the open server chat's subchats in its Tasks tab.
func (remote *remoteDesktop) addSubchats() {
	if len(remote.meta.Subchats) == 0 {
		return
	}
	remote.todoTasks.Add(sectionTitle("Subchats"))
	for _, sub := range remote.meta.Subchats {
		sub := sub
		state := map[string]string{agent.SubchatWorking: "Working", agent.SubchatWaiting: "Waiting for you", agent.SubchatQueued: "Queued", agent.SubchatDone: "Done",
			agent.SubchatFailed: "Failed", agent.SubchatStopped: "Stopped"}[sub.State]
		if sub.Branch != "" {
			state += " · " + sub.Branch
		}
		actions := container.NewHBox(newRow("Open", iconSubchat, styleChip, func() { remote.openChat(sub.ID) }))
		if agent.SubchatActive(sub) {
			actions.Add(newRow("Stop", iconStop, styleChip, func() { remote.action("/api/stop", map[string]string{"chat": sub.ID}) }))
		}
		remote.todoTasks.Add(container.NewBorder(nil, nil, nil, actions, container.NewVBox(textLine(sub.Title, 13, colText), textLine(state, 11.5, colMuted))))
	}
}
