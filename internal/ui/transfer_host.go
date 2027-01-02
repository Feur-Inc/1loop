// SPDX-License-Identifier: MPL-2.0

package ui

// Chats and projects transferred to another device, or from one
// (projectsync.Transfer): what the engine needs of this desktop. What the
// user sees of it is in transfer_view.go.

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
)

// transferHost is the desktop as projectsync.Host. The engine calls it from
// its own goroutines, never from the interface's thread: each call waits for
// that thread.
type transferHost struct{ ui *desktopUI }

var errClosing = errors.New("1loop is closing")

// do runs f on the interface's thread, in the main window.
func (host transferHost) do(f func(ui *desktopUI)) error {
	if host.ui.ctx.Err() != nil {
		return errClosing
	}
	fyne.DoAndWait(func() { f(host.ui.mainView()) })
	return nil
}

// save writes the chats on the disk before it returns, without holding the
// window up.
func (host transferHost) save() error {
	return host.saveWith(func(*desktopUI) {})
}

// saveWith writes what an edit leaves, before anything else changes.
func (host transferHost) saveWith(edit func(ui *desktopUI)) error {
	var write func() error
	if err := host.do(func(ui *desktopUI) {
		edit(ui)
		write = ui.stateWrite()
	}); err != nil {
		return err
	}
	if write == nil {
		return fmt.Errorf("1loop cannot save here until it is restarted")
	}
	return write()
}

func (host transferHost) Find(project string) (found string, err error) {
	if closing := host.do(func(ui *desktopUI) {
		if slices.ContainsFunc(ui.chats, func(chat *conversation) bool { return chat.Config.Scratch == project && project != "" }) {
			found = project
			return
		}
		for _, folder := range append(slices.Clone(ui.projects), slices.Collect(maps.Keys(ui.worktrees))...) {
			if folder == project {
				found, err = folder, nil
				return
			}
			if filepath.Base(folder) == project && ui.worktrees[folder] == "" {
				if found != "" {
					err = fmt.Errorf("More than one project is called %s", project)
				}
				found = folder
			}
		}
		if found == "" {
			err = fmt.Errorf("No project %q here: %w", project, os.ErrNotExist)
		}
	}); closing != nil {
		return "", closing
	}
	if err != nil {
		found = ""
	}
	return found, err
}

func (host transferHost) Place(name string, scratch bool) (string, error) {
	if scratch {
		return projectsync.PlaceIn(host.ui.scratchBase(), name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return projectsync.PlaceIn(filepath.Join(home, "1loop-projects"), name) // where copied ones go too
}

func (host transferHost) Scratch(folder string) bool {
	return agent.IsScratchWorkspace(host.ui.scratchBase(), folder)
}

func (host transferHost) Ready() (err error) {
	if closing := host.do(func(ui *desktopUI) {
		switch {
		case ui.modelsLoading:
			err = fmt.Errorf("Its models are still loading: try again in a moment")
		case ui.ownConfig().Model == "":
			err = fmt.Errorf("Choose a connection and a model there first")
		}
	}); closing != nil {
		return closing
	}
	return err
}

// ownConfig is what a new chat of this computer starts with, whatever the
// window shows.
func (ui *desktopUI) ownConfig() agent.Config {
	cfg := ui.cfg
	if ui.server != nil {
		cfg = ui.localCfg
	}
	cfg.MachineID, cfg.Scratch, cfg.RanWith = "", "", nil
	cfg.ClearSessions()
	return cfg
}

func (host transferHost) Register(folder string, trees []projectsync.Worktree, settings projectsync.Settings) error {
	return host.do(func(ui *desktopUI) {
		ui.ensureProject(folder)
		for _, tree := range trees {
			if ui.worktrees == nil {
				ui.worktrees = map[string]string{}
			}
			ui.worktrees[tree.Folder] = folder
		}
		ui.keepProjectEnv(localTarget, folder, projectsync.MergeEnv(ui.projectEnvOf(localTarget, folder), settings.Env))
		order := remoteapi.SidebarOrder{Rank: ui.sideRank, ChatFolders: ui.chatFolders}
		settings.PlaceIn(&order, folder)
		ui.sideRank, ui.chatFolders = order.Rank, order.ChatFolders
		ui.save()
		ui.renderChats()
	})
}

func (host transferHost) SettingsOf(folder string, chats []string) (settings projectsync.Settings) {
	host.do(func(ui *desktopUI) {
		settings = projectsync.PlacesOf(remoteapi.SidebarOrder{Rank: ui.sideRank, ChatFolders: ui.chatFolders}, folder, chats)
		settings.Env = ui.projectEnvOf(localTarget, folder)
	})
	return settings
}

func (host transferHost) Passengers(folders, ids []string) (list []projectsync.Passenger) {
	host.do(func(ui *desktopUI) {
		for _, chat := range ui.chats {
			machine := chat.Config.MachineID != "" // its folder is there, whatever its name
			if !slices.Contains(ids, chat.ID) && (machine || !slices.Contains(folders, chat.Config.Workspace)) {
				continue
			}
			// A run edits its items in place: the list is copied.
			passenger := projectsync.Passenger{Chat: projectsync.Chat{ID: chat.ID, Title: chat.Title, Config: chat.Config, History: slices.Clone(chat.History), Items: slices.Clone(chat.Items),
				Todo: chat.Todo.Copy(), Version: chat.Version, Versions: copyVersions(chat.Versions), Goal: chat.Goal.Copy(), Subchat: chat.Subchat.Copy()},
				Running: chat.run != nil, Stay: projectsync.Stay{Away: chat.Away.Copy(), Twin: chat.Twin.Copy()}}
			if machine {
				passenger.Problem = projectsync.OnMachine
			}
			list = append(list, passenger)
		}
	})
	return list
}

func (host transferHost) Pause(transfer, device string, ids []string, how string) (busy []string, err error) {
	if closing := host.do(func(ui *desktopUI) {
		for _, id := range ids {
			chat := ui.chatByID(id)
			if chat == nil {
				continue
			}
			run := chat.run
			waits := run != nil && (run.approvalID != "" || run.questionID != "")
			if how == projectsync.PauseBeside && chat.Away == nil && (run == nil || waits) {
				continue // it writes nothing until the user answers
			}
			if chat.Away == nil {
				chat.Away = &projectsync.Away{Transfer: transfer, Device: device, State: projectsync.Leaving, Goal: chat.Goal.Active()}
				ui.awayChanged(chat)
			}
			if chat.Away.Transfer != transfer || chat.Away.State != projectsync.Leaving {
				err = fmt.Errorf("“%s” is already being transferred", chat.Title)
				return
			}
			if run != nil {
				chat.Away.Working = true
				switch {
				case how == projectsync.PauseNow || waits && how == projectsync.PauseStep:
					if !run.cut {
						run.cut, chat.Away.Cut = true, true
						run.cancel()
					}
				case run.pause != nil: // else it compacts its context: that ends by itself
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
			for _, view := range ui.allPanes() {
				if view.editing != nil && view.editing.chat == chat {
					view.finishEdit(false) // the message goes back in the queue
				}
			}
			if len(chat.steer)+len(chat.queue) > 0 {
				chat.Away.Queue = slices.Concat(chat.Away.Queue, chat.steer, chat.queue)
				chat.steer, chat.queue = nil, nil
				ui.awayChanged(chat)
			}
		}
		ui.save()
	}); closing != nil {
		return nil, closing
	}
	return busy, err
}

// awayChanged shows that a chat came, left or goes on.
func (ui *desktopUI) awayChanged(chat *conversation) {
	if view := ui.viewOf(chat); view.current == chat {
		view.renderQueue()
	}
	ui.remote.metaChanged(chat)
	ui.renderChats()
}

func (host transferHost) Mark(states map[string]projectsync.Stay) error {
	before := map[*conversation]projectsync.Stay{}
	saveErr := host.saveWith(func(ui *desktopUI) {
		for id, stay := range states {
			if chat := ui.chatByID(id); chat != nil {
				before[chat] = projectsync.Stay{Away: chat.Away, Twin: chat.Twin}
				chat.Away, chat.Twin = stay.Away, stay.Twin
			}
		}
	})
	if err := host.do(func(ui *desktopUI) {
		for chat, was := range before {
			if saveErr != nil {
				chat.Away, chat.Twin = was.Away, was.Twin
			} else if (projectsync.Stay{Away: chat.Away, Twin: chat.Twin}).Left(was.Away) {
				chat.tasks.StopAll() // its commands: the agent makes them again there
				chat.ReportTo = nil
				if chat.Away == nil {
					chat.Goal.Pause()
					ui.save()
				}
			}
			ui.awayChanged(chat)
		}
	}); saveErr == nil {
		return err
	}
	return saveErr
}

func (host transferHost) Resume(id string, message func(projectsync.Away) agent.Message) error {
	return host.do(func(ui *desktopUI) {
		if chat := ui.chatByID(id); chat != nil && chat.Away != nil {
			ui.goOn(chat, message)
		}
	})
}

// goOn lets a chat that was held work here.
func (ui *desktopUI) goOn(chat *conversation, message func(projectsync.Away) agent.Message) {
	away := *chat.Away
	chat.Away, chat.lastLeft = nil, nil
	chat.queue = append(away.Queue, chat.queue...)
	if away.Goal {
		chat.Goal.Continue()
	}
	if chat.run == nil {
		if len(away.ReportTo) > 0 {
			chat.ReportTo = away.ReportTo
		}
		if away.Working {
			ui.startIn(chat, message(away), "")
		} else if next, ok := ui.takeNext(chat); ok {
			ui.startIn(chat, next, "")
		} else if next, ok := chat.Goal.Next(chat.Config.Provider); ok && away.Goal {
			ui.startIn(chat, next, "")
		}
	}
	ui.awayChanged(chat)
	ui.save()
}

// continueHere goes on here with a chat that is on another device. It says
// why it cannot, "" when it does.
func (ui *desktopUI) continueHere(chat *conversation) string {
	if problem := projectsync.StaysAway(chat.Away); problem != "" || chat.Away == nil {
		return problem
	}
	if chat.Away.Working && ui.modelsLoading {
		return "The models are still loading."
	}
	ui.goOn(chat, func(away projectsync.Away) agent.Message {
		return agent.TransferredMessage(away.Device, false, away.Cut)
	})
	return ""
}

// continueChat is POST /api/chats/{id}/continue, for a phone.
func (server *remoteServer) continueChat(w http.ResponseWriter, r *http.Request) {
	status, problem := http.StatusNotFound, "Chat not found"
	server.onUI(func() {
		if chat := server.ui.chatByID(r.PathValue("id")); chat != nil {
			status, problem = http.StatusConflict, server.ui.continueHere(chat)
		}
	})
	if problem != "" {
		core.Fail(w, status, problem)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func awayForPhone(away *projectsync.Away) *remoteapi.Away {
	if away == nil {
		return nil
	}
	return &remoteapi.Away{Device: away.Device, State: away.State, Folder: away.Folder, Chat: away.Chat}
}

// arrivedConfig is what a chat that comes works with here: the account of
// its session, else its own model on one of this computer's accounts, else
// what it or the computer used last.
func (ui *desktopUI) arrivedConfig(arrival projectsync.Arrival, existing *conversation) agent.Config {
	from, base := arrival.Config, ui.ownConfig()
	if existing != nil {
		base = existing.Config
	}
	base.Workspace, base.MachineID, base.Scratch, base.RanWith = arrival.Folder, "", "", nil
	base.ClearSessions()
	best, session := arrival.Choose(ui.choices, base)
	cfg := base
	if best != nil {
		previous := base
		previous.Effort, previous.ServiceTier = from.Effort, from.ServiceTier
		cfg = choiceConfig(*best, previous)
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

func (host transferHost) Arrive(arrivals []projectsync.Arrival) error {
	var added, known []*conversation
	before := map[*conversation]conversation{}
	var problem error
	saveErr := host.saveWith(func(ui *desktopUI) {
		for _, arrival := range arrivals {
			if existing := ui.chatByID(arrival.ID); existing != nil && existing.run != nil {
				problem = fmt.Errorf("“%s” is at work here", existing.Title)
				return
			}
		}
		known = ui.chats
		coming := map[string]bool{}
		for _, arrival := range arrivals {
			coming[arrival.ID] = true
		}
		for _, arrival := range arrivals {
			chat := ui.chatByID(arrival.ID)
			cfg := ui.arrivedConfig(arrival, chat)
			copied := arrival.Chat
			if arrival.Session == nil || cfg.Session == "" {
				copied = copied.AtWorkspace(cfg)
			} else {
				copied = copied.InSession(cfg)
			}
			if copied.Todo == nil {
				copied.Todo = &agent.TodoState{}
			}
			if chat == nil {
				chat = &conversation{ID: arrival.ID}
				added = append(added, chat)
				ui.chats = slices.Concat(added, known)
			} else {
				before[chat] = *chat
			}
			chat.Title, chat.Config, chat.History, chat.Items = copied.Title, copied.Config, copied.History, copied.Items
			chat.Todo, chat.Goal, chat.Version, chat.Versions = copied.Todo, copied.Goal, copied.Version, copied.Versions
			chat.todoCount = len(chat.Todo.Snapshot())
			chat.Cache, chat.Compaction, chat.review, chat.ContextUsage, chat.handoff = &agent.ContextCache{}, &agent.CompactionState{}, nil, nil, nil
			chat.Away, chat.Twin = arrival.Away, nil
			if link := copied.Subchat; link != nil && (coming[link.Parent] || ui.chatByID(link.Parent) != nil) {
				chat.Subchat = link
			}
			agent.DropClaudeChat(chat.ID)
		}
	})
	if problem != nil {
		return problem
	}
	err := host.do(func(ui *desktopUI) {
		if saveErr != nil {
			ui.chats = slices.DeleteFunc(slices.Clone(ui.chats), func(chat *conversation) bool { return slices.Contains(added, chat) })
			for chat, was := range before {
				*chat = was
			}
		}
		for chat := range before {
			if view := ui.viewOf(chat); view.current == chat {
				view.reloadChat(chat)
			}
			ui.remote.replaceChat(chat)
		}
		ui.renderChats()
	})
	if saveErr != nil {
		return saveErr
	}
	return err
}

func (host transferHost) Forget(folder string, trees []projectsync.Worktree, ids []string) error {
	if err := host.do(func(ui *desktopUI) {
		var gone []*conversation
		for _, id := range ids {
			if chat := ui.chatByID(id); chat != nil {
				gone = append(gone, chat)
			}
		}
		if folder != "" {
			folders := []string{folder}
			for _, tree := range trees {
				delete(ui.worktrees, tree.Folder)
				folders = append(folders, tree.Folder)
			}
			ui.projects = slices.DeleteFunc(slices.Clone(ui.projects), func(project string) bool { return project == folder })
			ui.moveProjectEnv(folder, "")
			ui.chatFolders.RemoveProject(projectKey(localTarget, folder))
			next := ""
			if len(ui.projects) > 0 {
				next = ui.projects[0]
			}
			for _, view := range ui.allPanes() {
				if slices.Contains(folders, view.localCfg.Workspace) {
					view.localCfg.Workspace = next
				}
				if view.server == nil && view.cfg.MachineID == "" && slices.Contains(folders, view.cfg.Workspace) {
					view.cfg.Workspace, view.cfg.Scratch, view.current = next, "", nil
					view.startNew()
				}
			}
		}
		ui.removeChats(gone...)
	}); err != nil {
		return err
	}
	return host.save()
}

func (host transferHost) Removable(folder string) error {
	var projects []string
	if err := host.do(func(ui *desktopUI) { projects = slices.Clone(ui.projects) }); err != nil {
		return err
	}
	return projectsync.Removable(folder, projects, filepath.Dir(host.ui.statePath))
}

func (host transferHost) connections() (list []agent.Connection) {
	host.do(func(ui *desktopUI) { list = slices.Clone(ui.connectionsList) })
	return list
}

func (host transferHost) SessionFolder(session *agent.TravelSession, workspace string) string {
	for _, connection := range host.connections() {
		if folder := session.SessionFolder(connection, workspace); folder != "" {
			return folder
		}
	}
	return ""
}

func (host transferHost) Accounts() []agent.TravelAccount {
	return agent.TravelAccounts(host.connections())
}

func workerOf(chat *conversation) projectsync.Worker {
	return projectsync.Worker{ID: chat.ID, Title: chat.Title, Folder: chat.Config.Workspace, Scratch: chat.Config.InScratch()}
}

// workingChats are the chats at work on this computer, for "Transfer
// running work".
func (ui *desktopUI) workingChats() []projectsync.Worker {
	var working []projectsync.Worker
	for _, chat := range ui.chats {
		if chat.Away == nil && (chat.run != nil || len(chat.queue) > 0 || chat.Goal.Active()) {
			worker := workerOf(chat)
			if chat.Config.MachineID != "" {
				worker.Problem = projectsync.OnMachine
			}
			for above := chat; above.Subchat != nil && len(worker.Above) <= agent.MaxSubchatDepth; {
				if above = ui.chatByID(above.Subchat.Parent); above == nil || above.Away != nil || above.Config.MachineID != "" {
					break
				}
				worker.Above = append(worker.Above, workerOf(above))
			}
			working = append(working, worker)
		}
	}
	return working
}
