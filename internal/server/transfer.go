// SPDX-License-Identifier: MPL-2.0

package server

// Chats and projects transferred to another device, or from one
// (projectsync.Transfer): what the engine needs of this server, and the
// routes the phone's app leads them with.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
)

// transferHost is the server as projectsync.Host.
type transferHost struct{ *headlessServer }

func (server transferHost) Find(project string) (string, error) {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.scratchChatLocked(project) {
		return project, nil
	}
	found := ""
	for _, folder := range append(slices.Clone(server.projects), worktreeFolders(server.worktrees)...) {
		if folder == project {
			if server.projectMachines[folder] != "" {
				return "", fmt.Errorf("This project is on an SSH machine: add that machine on the other device instead")
			}
			return folder, nil
		}
		if filepath.Base(folder) == project && server.projectMachines[folder] == "" && server.worktrees[folder] == "" {
			if found != "" {
				return "", fmt.Errorf("More than one project is called %s", project)
			}
			found = folder
		}
	}
	if found == "" {
		return "", fmt.Errorf("No project %q here: %w", project, os.ErrNotExist)
	}
	return found, nil
}

func worktreeFolders(worktrees map[string]string) []string {
	folders := make([]string, 0, len(worktrees))
	for folder := range worktrees {
		folders = append(folders, folder)
	}
	return folders
}

func (server transferHost) Place(name string, scratch bool) (string, error) {
	base := server.projectBase()
	if scratch {
		base = server.scratchBase()
	}
	return projectsync.PlaceIn(base, name)
}

func (server transferHost) Scratch(folder string) bool {
	return agent.IsScratchWorkspace(server.scratchBase(), folder)
}

func (server transferHost) Ready() error {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.cfg.Model == "" {
		return fmt.Errorf("Configure a provider and model there first")
	}
	return nil
}

func (server transferHost) Register(folder string, trees []projectsync.Worktree, settings projectsync.Settings) error {
	if server.local { // the home of the phone's tools
		if err := os.MkdirAll(filepath.Join(folder, ".home"), 0755); err != nil {
			return err
		}
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if !slices.Contains(server.projects, folder) {
		server.projects = append(server.projects, folder)
	}
	for _, tree := range trees {
		if server.worktrees == nil {
			server.worktrees = map[string]string{}
		}
		server.worktrees[tree.Folder] = folder
	}
	server.setProjectEnvLocked(folder, projectsync.MergeEnv(server.projectEnv[folder], settings.Env))
	settings.PlaceIn(&server.sidebar, folder)
	if err := server.saveSettingsLocked(); err != nil {
		return err
	}
	server.broadcastLocked("projects", server.projectsReplyLocked())
	return nil
}

func (server transferHost) SettingsOf(folder string, chats []string) projectsync.Settings {
	server.mu.Lock()
	defer server.mu.Unlock()
	settings := projectsync.PlacesOf(server.sidebar, folder, chats)
	settings.Env = server.projectEnvLocked(folder)
	return settings
}

func (server transferHost) Passengers(folders, ids []string) []projectsync.Passenger {
	server.mu.Lock()
	defer server.mu.Unlock()
	var list []projectsync.Passenger
	for _, chat := range server.chats {
		if !slices.Contains(ids, chat.ID) && !slices.Contains(folders, chat.Config.Workspace) {
			continue
		}
		// A run edits its items in place: the list is copied.
		passenger := projectsync.Passenger{Chat: projectsync.Chat{ID: chat.ID, Title: chat.Title, Config: chat.Config, History: slices.Clone(chat.History), Items: slices.Clone(chat.Items),
			Todo: chat.Todo.Copy(), Version: chat.Version, Versions: agent.CopyVersions(chat.Versions), Goal: chat.Goal.Copy(), Subchat: chat.Subchat.Copy()},
			Running: chat.run != nil || chat.QueuedSubchat != nil, Stay: projectsync.Stay{Away: chat.Away.Copy(), Twin: chat.Twin.Copy()}}
		if chat.Config.MachineID != "" {
			passenger.Problem = projectsync.OnMachine
		}
		list = append(list, passenger)
	}
	return list
}

func (server transferHost) Pause(transfer, device string, ids []string, how string) (busy []string, err error) {
	server.mu.Lock()
	defer server.mu.Unlock()
	for _, id := range ids {
		chat := server.chatLocked(id)
		if chat == nil {
			continue
		}
		run := chat.run
		waits := run != nil && (run.approval != nil || run.question != nil)
		if how == projectsync.PauseBeside && chat.Away == nil && (run == nil || waits) {
			continue // it writes nothing until the user answers
		}
		if chat.Away == nil {
			chat.Away = &projectsync.Away{Transfer: transfer, Device: device, State: projectsync.Leaving, Goal: chat.Goal.Active()}
			server.awayChangedLocked(chat)
		}
		if chat.Away.Transfer != transfer || chat.Away.State != projectsync.Leaving {
			return nil, fmt.Errorf("“%s” is already being transferred", chat.Title)
		}
		if run != nil {
			chat.Away.Working = true
			switch {
			case how == projectsync.PauseNow || waits && how == projectsync.PauseStep:
				if !run.cut {
					run.cut, chat.Away.Cut = true, true
					run.cancel()
				}
			default:
				run.pause.Ask() // an agent that cannot pause ends its answer
			}
			chat.Away.ReportTo = slices.Clone(chat.ReportTo)
			busy = append(busy, chat.Title)
			run.leaving = true
			continue
		}
		if chat.lastLeft != nil { // the run just ended: was there more to do?
			chat.Away.Working = chat.lastLeft.paused
			chat.lastLeft = nil
		}
		if brief := chat.QueuedSubchat; brief != nil { // it never started
			chat.Away.Queue = append(chat.Away.Queue, *brief)
			chat.Away.ReportTo = slices.Clone(chat.ReportTo)
			chat.QueuedSubchat, chat.QueuedReason = nil, ""
			server.subchatQueue = slices.DeleteFunc(server.subchatQueue, func(queued *serverChat) bool { return queued == chat })
		}
		if len(chat.steer)+len(chat.queue) > 0 {
			chat.Away.Queue = slices.Concat(chat.Away.Queue, chat.steer, chat.queue)
			chat.steer, chat.queue = nil, nil
			server.changedLocked(chat, -1)
		}
	}
	server.scheduleSaveLocked()
	return busy, nil
}

// awayChangedLocked tells the clients that a chat came, left or goes on.
func (server *headlessServer) awayChangedLocked(chat *serverChat) {
	server.broadcastLocked("meta", server.metaLocked(chat))
	server.broadcastLocked("chats", server.chatsEventLocked())
}

func (server transferHost) Mark(states map[string]projectsync.Stay) error {
	server.mu.Lock()
	defer server.mu.Unlock()
	before := map[*serverChat]projectsync.Stay{}
	for id, stay := range states {
		if chat := server.chatLocked(id); chat != nil {
			before[chat] = projectsync.Stay{Away: chat.Away, Twin: chat.Twin}
			chat.Away, chat.Twin = stay.Away, stay.Twin
		}
	}
	if err := server.saveOutsideLocked(); err != nil {
		for chat, was := range before {
			chat.Away, chat.Twin = was.Away, was.Twin
		}
		return err
	}
	for chat, was := range before {
		if (projectsync.Stay{Away: chat.Away, Twin: chat.Twin}).Left(was.Away) {
			chat.tasks.StopAll() // its commands: the agent makes them again there
			chat.ReportTo = nil
			if chat.Away == nil {
				chat.Goal.Pause()
				server.scheduleSaveLocked()
			}
		}
		server.awayChangedLocked(chat)
	}
	return nil
}

func (server transferHost) Resume(id string, message func(projectsync.Away) agent.Message) error {
	server.mu.Lock()
	defer server.mu.Unlock()
	chat := server.chatLocked(id)
	if chat == nil || chat.Away == nil {
		return nil
	}
	server.goOnLocked(chat, message)
	return nil
}

// goOnLocked lets a chat that was held work here.
func (server *headlessServer) goOnLocked(chat *serverChat, message func(projectsync.Away) agent.Message) {
	away := *chat.Away
	chat.Away, chat.lastLeft = nil, nil
	chat.queue = append(away.Queue, chat.queue...)
	if away.Goal {
		chat.Goal.Continue()
	}
	if chat.run == nil {
		if len(away.ReportTo) > 0 {
			chat.ReportTo = server.reportToLocked(chat, away.ReportTo)
		}
		if away.Working {
			server.runLocked(chat, message(away))
		} else if len(chat.queue) > 0 {
			next := chat.queue[0]
			chat.queue = chat.queue[1:]
			server.runLocked(chat, next)
		} else if next, ok := chat.Goal.Next(chat.Config.Provider); ok && away.Goal {
			server.runLocked(chat, next)
		}
	}
	server.awayChangedLocked(chat)
	server.scheduleSaveLocked()
}

// continueHere is POST /api/chats/{id}/continue: the user goes on here with
// a chat that is on another device.
func (server *headlessServer) continueHere(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		core.Fail(w, 404, "Chat not found")
		return
	}
	if problem := projectsync.StaysAway(chat.Away); problem != "" {
		core.Fail(w, 409, problem)
		return
	}
	if chat.Away != nil {
		server.goOnLocked(chat, func(away projectsync.Away) agent.Message {
			return agent.TransferredMessage(away.Device, false, away.Cut)
		})
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

// awayRefusal is why a message to a chat that is on another device is not
// taken, "" when it is here.
func (chat *serverChat) awayRefusal() string {
	if chat.Away == nil {
		return ""
	}
	return projectsync.AwayText(chat.Away)
}

// arrivedConfigLocked is what a chat that comes works with here: the account
// of its session, else its own model on one of this server's accounts, else
// what it or the server used last.
func (server *headlessServer) arrivedConfigLocked(arrival projectsync.Arrival, existing *serverChat) agent.Config {
	from := arrival.Config
	base := server.cfg
	if existing != nil {
		base = existing.Config
	}
	base.Workspace, base.MachineID, base.Scratch = arrival.Folder, "", ""
	base.ClearSessions()
	base.RanWith = nil
	best, session := arrival.Choose(server.choices, base)
	cfg := base
	if best != nil {
		previous := base
		previous.Effort = from.Effort
		cfg = server.configFor(*best, previous)
		cfg.Workspace = arrival.Folder
	}
	cfg.RanWith = agent.CopiedRanWith(from)
	if session {
		arrival.Session.Attach(&cfg, best.Connection)
		identity := agent.IdentityOf(cfg)
		cfg.RanWith = &identity // the same account: nothing to hand over
	}
	if arrival.Scratch {
		cfg.Scratch = arrival.Folder
	}
	return cfg
}

func (server transferHost) Arrive(arrivals []projectsync.Arrival) error {
	server.mu.Lock()
	defer server.mu.Unlock()
	for _, arrival := range arrivals {
		if existing := server.chatLocked(arrival.ID); existing != nil && existing.run != nil {
			return fmt.Errorf("“%s” is at work here", existing.Title)
		}
	}
	var added []*serverChat
	type before struct{ chat, was *serverChat }
	var changed []before
	known := server.chats
	for _, arrival := range arrivals {
		existing := server.chatLocked(arrival.ID)
		cfg := server.arrivedConfigLocked(arrival, existing)
		copied := arrival.Chat
		if arrival.Session == nil || cfg.Session == "" {
			copied = copied.AtWorkspace(cfg)
		} else {
			copied = copied.InSession(cfg)
		}
		if copied.Todo == nil {
			copied.Todo = &agent.TodoState{}
		}
		chat := existing
		if chat == nil {
			chat = &serverChat{ID: arrival.ID}
			added = append(added, chat)
			server.chats = slices.Concat(added, known)
		} else {
			was := *chat
			changed = append(changed, before{chat, &was})
		}
		chat.Title, chat.Config, chat.History, chat.Items = copied.Title, copied.Config, copied.History, copied.Items
		chat.Todo, chat.Goal, chat.Version, chat.Versions = copied.Todo, copied.Goal, copied.Version, copied.Versions
		chat.Cache, chat.Compaction, chat.review, chat.ContextUsage = &agent.ContextCache{}, &agent.CompactionState{}, nil, nil
		chat.Away, chat.Twin = arrival.Away, nil
		if copied.Subchat != nil && server.chatLocked(copied.Subchat.Parent) != nil || slices.ContainsFunc(arrivals, func(other projectsync.Arrival) bool {
			return copied.Subchat != nil && other.ID == copied.Subchat.Parent
		}) {
			chat.Subchat = copied.Subchat
		}
		agent.DropClaudeChat(chat.ID)
	}
	if err := server.saveOutsideLocked(); err != nil {
		server.chats = known
		for _, saved := range changed {
			*saved.chat = *saved.was
		}
		return err
	}
	for _, saved := range changed {
		server.broadcastLocked("replace", map[string]string{"chat": saved.chat.ID})
	}
	server.broadcastLocked("chats", server.chatsEventLocked())
	return nil
}

func (server transferHost) Forget(folder string, trees []projectsync.Worktree, ids []string) error {
	server.mu.Lock()
	var gone []*serverChat
	for _, id := range ids {
		if chat := server.chatLocked(id); chat != nil {
			gone = append(gone, chat)
		}
	}
	if folder != "" && slices.Contains(server.projects, folder) {
		server.projects = slices.DeleteFunc(slices.Clone(server.projects), func(project string) bool { return project == folder })
		for _, tree := range trees {
			delete(server.worktrees, tree.Folder)
		}
		server.moveProjectEnvLocked(folder, "")
		server.sidebar.RemoveProject(remoteapi.ProjectKey(folder))
		if server.cfg.Workspace == folder || server.worktrees[server.cfg.Workspace] == folder {
			server.cfg.Workspace = ""
			if len(server.projects) > 0 {
				server.cfg.Workspace = server.projects[0]
			}
		}
		if err := server.saveSettingsLocked(); err != nil {
			server.mu.Unlock()
			return err
		}
		server.broadcastLocked("projects", server.projectsReplyLocked())
	}
	if len(gone) == 0 {
		server.mu.Unlock()
		return nil
	}
	_, err := server.deleteChatsLocked(gone) // it releases the lock
	return err
}

func (server transferHost) Removable(folder string) error {
	server.mu.Lock()
	projects := slices.Clone(server.projects)
	server.mu.Unlock()
	kept := []string{server.dir}
	if !server.local {
		kept = append(kept, server.root) // what the server may touch
	}
	return projectsync.Removable(folder, projects, kept...)
}

func (server transferHost) SessionFolder(session *agent.TravelSession, workspace string) string {
	server.mu.Lock()
	connections := slices.Clone(server.connections)
	server.mu.Unlock()
	for _, connection := range connections {
		if folder := session.SessionFolder(connection, workspace); folder != "" {
			return folder
		}
	}
	return ""
}

func (server transferHost) Accounts() []agent.TravelAccount {
	server.mu.Lock()
	connections := slices.Clone(server.connections)
	server.mu.Unlock()
	return agent.TravelAccounts(connections)
}

// resumeTransfers ends the transfers the last stop interrupted.
func (server *headlessServer) resumeTransfers() {
	server.syncEngine().Resume(server.ctx, server.transferName(), server.leader.Add)
}

// transferName is what the other device calls this one.
func (server *headlessServer) transferName() string {
	if server.local {
		return "the phone" // "This phone" is what it is called on itself
	}
	return server.name
}

// transferRequest is what the phone's app asks for: work to send to a paired
// device, or to bring from it.
type transferRequest struct {
	ID        string // of a preview, to go on from it
	Preview   bool   // only say what it would do
	Peer      projectsync.Peer
	PeerName  string
	Direction string // "push" from this phone, or "pull" to it
	Keep      bool   // a copy stays where it was
	All       bool   // ignored files and secrets too
	Recent    bool   // of large chats, their recent part only
	Items     []struct {
		Project string   // its folder on the source
		Chats   []string // null: the whole project
		Title   string
	}
	// Working stands for Items: every agent at work on this phone.
	Working bool
}

// startTransfers is POST /api/local/transfers.
func (server *headlessServer) startTransfers(w http.ResponseWriter, r *http.Request) {
	var args transferRequest
	if core.ReadJSON(r, &args) != nil || args.Peer.URL == "" || args.Peer.Token == "" || args.Direction != "push" && args.Direction != "pull" || len(args.Items) == 0 && !args.Working {
		core.Fail(w, 400, "Invalid transfer request")
		return
	}
	engine := server.syncEngine()
	make := func(project, title string, chats []string) *projectsync.Transfer {
		return &projectsync.Transfer{Local: engine, Peer: args.Peer, Name: server.transferName(), PeerName: args.PeerName, Push: args.Direction == "push",
			Project: project, Chats: chats, Keep: args.Keep, All: args.All, Recent: args.Recent, Title: title}
	}
	var transfers []*projectsync.Transfer
	for _, item := range args.Items {
		transfers = append(transfers, make(item.Project, item.Title, item.Chats))
	}
	var stays []string
	if args.Working {
		working := server.workingChats()
		stays = projectsync.Staying(working)
		for _, work := range projectsync.Working(working) {
			transfers = append(transfers, make(work.Project, work.Title, work.Chats))
		}
	}
	if len(transfers) == 0 {
		core.Fail(w, 409, "No agent is at work here")
		return
	}
	if args.ID != "" && len(transfers) == 1 {
		transfers[0].GoOnFrom(args.ID)
	}
	if args.Preview {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		_, preview, err := projectsync.PreviewAll(ctx, transfers)
		if err != nil {
			core.Fail(w, 409, err.Error())
			return
		}
		preview.Stays = append(preview.Stays, stays...)
		id, to := "", args.PeerName
		if args.Direction == "pull" {
			to = "this phone"
		}
		if len(transfers) == 1 {
			id = transfers[0].ID()
		} else {
			go func() { // they are compared again when they start
				for _, transfer := range transfers {
					transfer.Forget()
				}
			}()
		}
		reply := map[string]any{"id": id, "preview": preview, "lines": preview.Lines(to, args.Keep)}
		if preview.Changed() != "" { // the app asks before that is replaced
			from := "this phone"
			if args.Direction == "pull" {
				from = args.PeerName
			}
			reply["conflict"] = preview.ConflictText(from, to)
		}
		if len(preview.Large) > 0 { // the app asks how much of them goes
			reply["large"] = preview.LargeText(to, args.Keep)
		}
		core.WriteJSON(w, 200, reply)
		return
	}
	server.leader.Start(server.ctx, transfers, nil)
	server.localTransfers(w, r)
}

func workerOf(chat *serverChat) projectsync.Worker {
	return projectsync.Worker{ID: chat.ID, Title: chat.Title, Folder: chat.Config.Workspace, Scratch: chat.Config.InScratch()}
}

// workingChats are the chats at work here, for "Transfer running work".
func (server *headlessServer) workingChats() []projectsync.Worker {
	server.mu.Lock()
	defer server.mu.Unlock()
	var working []projectsync.Worker
	for _, chat := range server.chats {
		if chat.Away == nil && (chat.run != nil || chat.QueuedSubchat != nil || len(chat.queue) > 0 || chat.Goal.Active()) {
			worker := workerOf(chat)
			if chat.Config.MachineID != "" {
				worker.Problem = projectsync.OnMachine
			}
			for above := chat; above.Subchat != nil && len(worker.Above) <= agent.MaxSubchatDepth; {
				if above = server.chatLocked(above.Subchat.Parent); above == nil || above.Away != nil || above.Config.MachineID != "" {
					break
				}
				worker.Above = append(worker.Above, workerOf(above))
			}
			working = append(working, worker)
		}
	}
	return working
}

// localTransfers is GET /api/local/transfers: where each is.
func (server *headlessServer) localTransfers(w http.ResponseWriter, _ *http.Request) {
	states := server.leader.Progress()
	part, _, left := projectsync.Overall(states)
	list := []map[string]any{}
	for _, state := range states {
		list = append(list, map[string]any{"state": state, "part": state.Part(), "text": state.Text(), "finished": state.Finished()})
	}
	core.WriteJSON(w, 200, map[string]any{"transfers": list, "part": part, "left": left, "busy": server.leader.Busy(),
		"working": len(server.workingChats())}) // 0: this phone can be turned off
}

// changeTransfer is POST /api/local/transfers/{id}/{action}: hurry (do not
// wait for the agents' step), cancel, or dismiss one that is over.
func (server *headlessServer) changeTransfer(w http.ResponseWriter, r *http.Request) {
	transfer := server.leader.Transfer(r.PathValue("id"))
	if transfer == nil {
		core.Fail(w, 404, "This transfer is over")
		return
	}
	switch r.PathValue("action") {
	case "hurry":
		transfer.Hurry()
	case "cancel":
		transfer.Cancel()
	case "dismiss":
		server.leader.Dismiss(transfer.ID())
	default:
		core.Fail(w, 400, errors.New("Unknown action").Error())
		return
	}
	server.localTransfers(w, r)
}

// awayOf is where a chat is, or its copy is, as the clients read it.
func (server *headlessServer) awayOf(away *projectsync.Away) *remoteapi.Away {
	if away == nil {
		return nil
	}
	return &remoteapi.Away{Device: strings.TrimSpace(away.Device), State: away.State, Folder: away.Folder, Chat: away.Chat, Peer: away.Peer(server.syncEngine())}
}
