// SPDX-License-Identifier: MPL-2.0

package ui

// Local IPC server (#598): exposes 1loop's API and desktop window controls on
// a private per-user Unix socket (or loopback fallback on Windows), gated by
// a per-session bearer token written to ipc.json in the config directory.
//
// It shares the same remoteServer routes and remoteapi.Events hub as the
// phone remote, so every chat, project, Loopy and turn-lifecycle event flows
// to local scripts and "1loop ctl" even when the LAN phone remote is off.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/ipc"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
	"1loop/internal/update"
)

func (ui *desktopUI) startIPC() {
	if ui.ipcServer != nil {
		return
	}
	remote := ui.ensureRemote()
	mux := ui.ipcMux(remote)
	dir := filepath.Dir(ui.statePath)
	srv, err := ipc.Start(dir, remoteapi.Harden(mux))
	if err != nil {
		platform.Devf("ipc", "could not start local IPC: %v", err)
		return
	}
	ui.ipcServer = srv
	platform.Devf("ipc", "listening on %s %s (%s)", srv.Endpoint().Network, srv.Endpoint().Address, srv.EndpointPath())
}

// ipcMux builds the HTTP handler served over the local IPC socket: every
// phone/remote API route plus the desktop-only /api/ipc/* controls.
func (ui *desktopUI) ipcMux(remote *remoteServer) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, remote.Info())
	})
	mux.HandleFunc("GET /api/events", remote.Events().Serve)
	for pattern, handler := range remote.Routes() {
		mux.HandleFunc(pattern, handler)
	}
	mux.HandleFunc("GET /api/ipc/status", ui.ipcStatus)
	mux.HandleFunc("POST /api/ipc/window/show", ui.ipcWindowShow)
	mux.HandleFunc("POST /api/ipc/open", ui.ipcOpen)
	mux.HandleFunc("GET /api/ipc/events", ui.ipcEvents)
	return mux
}

func (ui *desktopUI) ipcStatus(w http.ResponseWriter, _ *http.Request) {
	var status ipc.Status
	ui.remote.onUI(func() {
		status = ui.snapshotIPCStatus()
	})
	core.WriteJSON(w, http.StatusOK, status)
}

func (ui *desktopUI) snapshotIPCStatus() ipc.Status {
	focused := ui.focused()
	status := ipc.Status{
		Version:          update.Version,
		PID:              os.Getpid(),
		ApprovalMode:     ui.approvalMode,
		InLoopy:          focused != nil && focused.inLoopy,
		ProjectsCount:    len(ui.projects),
		ChatsCount:       len(ui.chats),
		RunningChats:     []ipc.ChatRef{},
		PendingApprovals: []ipc.PendingApproval{},
		PendingQuestions: []ipc.PendingQuestion{},
		Windows:          make([]ipc.WindowInfo, 0, len(ui.windows)),
	}
	if focused != nil {
		status.ActiveWorkspace = focused.cfg.Workspace
		if focused.current != nil {
			ref := chatRef(focused.current)
			status.ActiveChat = &ref
		}
	}
	for i, win := range ui.windows {
		info := ipc.WindowInfo{
			Index:     i,
			Main:      i == 0,
			Focused:   win == focused,
			InLoopy:   win.inLoopy,
			Workspace: win.cfg.Workspace,
		}
		if win.current != nil {
			info.ChatID = win.current.ID
			info.ChatTitle = win.current.Title
		}
		status.Windows = append(status.Windows, info)
	}
	for _, chat := range ui.chats {
		if chat.run != nil {
			status.RunningChats = append(status.RunningChats, chatRef(chat))
			if chat.run.approvalID != "" {
				status.PendingApprovals = append(status.PendingApprovals, ipc.PendingApproval{
					ID:        chat.run.approvalID,
					Chat:      chat.ID,
					ChatTitle: chat.Title,
					Title:     chat.run.approvalTitle,
					Preview:   chat.run.approvalPreview,
					Review:    chat.run.approvalReview,
				})
			}
			if chat.run.questionID != "" {
				status.PendingQuestions = append(status.PendingQuestions, ipc.PendingQuestion{
					ID:        chat.run.questionID,
					Chat:      chat.ID,
					ChatTitle: chat.Title,
					Count:     len(chat.run.questionList),
				})
			}
		}
	}
	return status
}

func chatRef(chat *conversation) ipc.ChatRef {
	return ipc.ChatRef{
		ID:        chat.ID,
		Title:     chat.Title,
		Workspace: chat.Config.Workspace,
		Provider:  chat.Config.Provider,
		Model:     chat.Config.Model,
		Effort:    chat.Config.Effort,
		Running:   chat.run != nil,
		Paused:    chat.run != nil && chat.run.paused,
		Failed:    chat.failed,
		Queued:    len(chat.queue) + len(chat.steer),
	}
}

func (ui *desktopUI) ipcWindowShow(w http.ResponseWriter, r *http.Request) {
	var body ipc.ShowRequest
	_ = core.ReadJSON(r, &body)
	found := true
	ui.remote.onUI(func() {
		if body.Chat != "" {
			chat := ui.chatByID(body.Chat)
			if chat == nil {
				found = false
				return
			}
			view := ui.viewOf(chat)
			view.showWindow()
			return
		}
		ui.mainView().showWindow()
	})
	if !found {
		core.Fail(w, http.StatusNotFound, "Chat not found")
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (ui *desktopUI) ipcOpen(w http.ResponseWriter, r *http.Request) {
	var body ipc.OpenRequest
	if core.ReadJSON(r, &body) != nil {
		core.Fail(w, http.StatusBadRequest, "Invalid request")
		return
	}
	focus := true
	if body.Focus != nil {
		focus = *body.Focus
	}
	var resolvedWorkspace string
	if body.Workspace != "" {
		root, err := agent.ResolveWorkspace(body.Workspace)
		if err != nil {
			core.Fail(w, http.StatusBadRequest, err.Error())
			return
		}
		resolvedWorkspace = root
	}
	var (
		reply   ipc.OpenReply
		status  = http.StatusOK
		problem string
	)
	ui.remote.onUI(func() {
		view := ui.mainView()
		switch {
		case body.Loopy:
			view.openLoopy()
			if focus {
				view.showWindow()
			}
		case body.Chat != "":
			chat := ui.chatByID(body.Chat)
			if chat == nil {
				status, problem = http.StatusNotFound, "Chat not found"
				return
			}
			if view.inLoopy {
				view.showSpace(false)
			}
			view.openChat(chat)
			if focus {
				ui.viewOf(chat).showWindow()
			}
		case resolvedWorkspace != "":
			if view.inLoopy {
				view.showSpace(false)
			}
			view.openProjectOn(localTarget, resolvedWorkspace)
			if body.NewChat {
				view.startNew()
			}
			if focus {
				view.showWindow()
			}
		case body.NewChat:
			if view.inLoopy {
				view.showSpace(false)
			}
			view.startNew()
			if focus {
				view.showWindow()
			}
		default:
			if focus {
				view.showWindow()
			}
		}
		cur := ui.focused()
		if cur == nil {
			cur = view
		}
		reply = ipc.OpenReply{
			OK:        true,
			Workspace: cur.cfg.Workspace,
			InLoopy:   cur.inLoopy,
		}
		if cur.current != nil {
			reply.Chat = cur.current.ID
		}
	})
	if problem != "" {
		core.Fail(w, status, problem)
		return
	}
	core.WriteJSON(w, http.StatusOK, reply)
}

func (ui *desktopUI) ipcEvents(w http.ResponseWriter, r *http.Request) {
	wantChat := strings.TrimSpace(r.URL.Query().Get("chat"))
	var wantTypes map[string]bool
	if raw := strings.TrimSpace(r.URL.Query().Get("types")); raw != "" {
		wantTypes = map[string]bool{}
		for _, part := range strings.Split(raw, ",") {
			if name := strings.TrimSpace(part); name != "" {
				wantTypes[name] = true
			}
		}
	}
	var accept func(kind string, data []byte) bool
	if wantChat != "" || len(wantTypes) > 0 {
		accept = func(kind string, data []byte) bool {
			if len(wantTypes) > 0 && !wantTypes[kind] {
				return false
			}
			if wantChat == "" {
				return true
			}
			var probe struct {
				Chat string `json:"chat"`
				ID   string `json:"id"`
			}
			if json.Unmarshal(data, &probe) != nil {
				return false
			}
			if probe.Chat != "" {
				return probe.Chat == wantChat
			}
			return probe.ID == wantChat
		}
	}
	ui.remote.Events().ServeFiltered(w, r, accept)
}

func lastChatMessage(chat *conversation) string {
	if chat == nil {
		return ""
	}
	for i := len(chat.Items) - 1; i >= 0; i-- {
		item := chat.Items[i]
		if (item.Kind == "assistant" || item.Kind == "error") && strings.TrimSpace(item.Text) != "" {
			return item.Text
		}
	}
	return ""
}
