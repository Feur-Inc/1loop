// SPDX-License-Identifier: MPL-2.0

package server

// The headless server's HTTP API: the same routes as the desktop's phone
// remote (internal/ui/phone_server.go), served over HTTPS to paired devices only.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"1loop/internal/agent"
	"1loop/internal/browser"
	"1loop/internal/core"
	"1loop/internal/extensions"
	"1loop/internal/gitforge"
	"1loop/internal/githubconnector"
	"1loop/internal/gitrepo"
	"1loop/internal/loopy/engine"
	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
	"1loop/internal/usage"
)

// routes are the server's HTTP API: the phone API's shared layer
// (remoteapi.NewMux) with this engine's routes, and the server's own
// public ones: its web client, the phone app's /api/local/*, Loopy's hook.
func (server *headlessServer) routes() http.Handler {
	mux := remoteapi.NewMux(server, !server.local) // a phone's engine pairs on its sharing listener (networkRoutes)
	if server.webDir != "" && !server.local {
		mux.Handle("GET /app/", webClient(server.webDir))
		mux.Handle("GET /{$}", http.RedirectHandler("/app/", http.StatusFound))
	}
	if server.local {
		mux.HandleFunc("POST /api/local/capabilities", server.localOnly(func(w http.ResponseWriter, r *http.Request) {
			var state struct{ Phone bool }
			if core.ReadJSON(r, &state) != nil {
				core.Fail(w, 400, "Invalid capability state")
				return
			}
			server.phoneAvailable.Store(state.Phone)
			server.mu.Lock()
			for _, chat := range server.chats {
				if chat.run != nil {
					select {
					case chat.run.capabilities <- struct{}{}:
					default:
					}
				}
			}
			server.mu.Unlock()
			core.WriteJSON(w, 200, map[string]bool{"ok": true})
		}))
		mux.HandleFunc("GET /api/local/busy", server.localOnly(server.localBusy))
		mux.HandleFunc("GET /api/local/connections", server.localOnly(server.localConnections))
		mux.HandleFunc("POST /api/local/connections", server.localOnly(server.saveLocalConnection))
		mux.HandleFunc("POST /api/local/connections/models", server.localOnly(server.draftLocalConnectionModels))
		mux.HandleFunc("GET /api/local/connections/{id}/models", server.localOnly(server.localConnectionModels))
		mux.HandleFunc("POST /api/local/connections/{id}/login", server.localOnly(server.localConnectionLogin))
		mux.HandleFunc("POST /api/local/connections/{id}/disconnect", server.localOnly(server.localConnectionDisconnect))
		mux.HandleFunc("POST /api/local/connections/refresh", server.localOnly(server.refreshLocalModels))
		mux.HandleFunc("GET /api/local/claude/login", server.localOnly(server.claudeLoginState))
		mux.HandleFunc("POST /api/local/claude/login", server.localOnly(server.beginClaudeLogin))
		mux.HandleFunc("POST /api/local/sync", server.localOnly(server.localSync))
		mux.HandleFunc("GET /api/local/transfers", server.localOnly(server.localTransfers))
		mux.HandleFunc("POST /api/local/transfers", server.localOnly(server.startTransfers))
		mux.HandleFunc("POST /api/local/transfers/{id}/{action}", server.localOnly(server.changeTransfer))
		mux.HandleFunc("GET /api/local/sharing", server.localOnly(server.sharingState))
		mux.HandleFunc("POST /api/local/sharing", server.localOnly(server.setSharing))
		mux.HandleFunc("POST /api/local/pairings/{id}", server.localOnly(server.answerPairing))
		mux.HandleFunc("POST /api/local/devices/{index}/revoke", server.localOnly(server.revokeDevice))
		mux.HandleFunc("POST /api/local/shutdown", server.localOnly(func(w http.ResponseWriter, r *http.Request) {
			core.WriteJSON(w, 200, map[string]bool{"ok": true})
			server.shutdown()
		}))
	}
	mux.HandleFunc("POST /api/loopy/hook/{token}", engine.HookHandler(server.loopyEngine)) // the token is the key
	// A paired device's own token only (lent_browser.go).
	mux.HandleFunc("GET "+browser.LendPath, server.attachBrowser)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteapi.Protect(w, r) // the limits and headers the desktop's remote shares
		if !server.local && crossOrigin(w, r) {
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Info is GET /api/info (remoteapi.Engine).
func (server *headlessServer) Info() map[string]any {
	return map[string]any{"name": server.name, "protocol": 1, "headless": true, "secure": true, "consolePairing": !server.local}
}

// Events are GET /api/events (remoteapi.Engine).
func (server *headlessServer) Events() *remoteapi.Events { return server.hub }

// Routes are the server's routes behind a paired device's token
// (remoteapi.Engine).
func (server *headlessServer) Routes() map[string]http.HandlerFunc {
	endpoints := map[string]http.HandlerFunc{
		"GET /api/projects":                            server.projectFolders,
		"POST /api/projects":                           server.addProject,
		"POST /api/projects/{action}":                  server.changeProject,
		"GET /api/projects/env":                        server.readProjectEnv,
		"POST /api/projects/env":                       server.saveProjectEnv,
		"GET /api/projects/model":                      server.readProjectModel,
		"POST /api/projects/model":                     server.saveProjectModel,
		"GET /api/state":                               server.state,
		"POST /api/install/{what}":                     server.install,
		"GET /api/limits":                              server.limits,
		"GET /api/chats/{id}":                          server.chat,
		"POST /api/chats/{id}/delete":                  server.deleteChat,
		"POST /api/chats/{id}/rename":                  server.renameChat,
		"POST /api/chats/{id}/tasks/{task}/stop":       server.stopTask,
		"POST /api/browser/clear":                      server.clearBrowser,
		"POST /api/chats/{id}/message":                 server.editMessage,
		"POST /api/chats/{id}/version":                 server.selectVersion,
		"POST /api/chats/{id}/queue":                   server.editQueue,
		"POST /api/attachments":                        server.uploadAttachment,
		"GET /api/update":                              server.updateStatus,
		"POST /api/update":                             server.installUpdate,
		"GET /api/files":                               server.projectFiles(remoteapi.ListFiles),
		"GET /api/files/content":                       server.projectFiles(remoteapi.FileContent),
		"GET /api/files/download":                      server.projectFiles(remoteapi.DownloadFile),
		"POST /api/files/upload":                       server.projectFiles(remoteapi.UploadFile),
		"GET /api/projects/memory":                     server.projectFiles(remoteapi.ProjectMemory),
		"POST /api/projects/memory":                    server.projectFiles(remoteapi.SaveProjectMemory),
		"POST /api/send":                               server.send,
		"POST /api/sidebar":                            server.changeSidebar,
		"POST /api/stop":                               server.stop,
		"POST /api/next-step/dismiss":                  server.dismissNextStep,
		"POST /api/approve":                            server.approve,
		"GET /api/review":                              server.review,
		"GET /api/search":                              server.searchChats,
		"POST /api/answer":                             server.answer,
		"POST /api/preferences":                        server.setPreferences,
		"POST /api/memory":                             server.setMemory,
		"POST /api/wrap-up":                            server.setWrapUp,
		"POST /api/dynamic-compaction":                 server.setDynamicCompaction,
		"POST /api/max-subchats":                       server.setMaxSubchats,
		"POST /api/model":                              server.setModel,
		"POST /api/auto-resume":                        server.setAutoResume,
		"POST /api/naming-model":                       server.setNamingModel,
		"POST /api/model/compaction":                   server.setModelCompaction,
		"POST /api/model/defaults":                     server.setDefaultModels,
		"POST /api/approval-mode":                      server.setApprovalMode,
		"GET /api/chats/{id}/context":                  server.chatContext,
		"GET /api/chats/{id}/compactions":              server.compactions,
		"GET /api/mentions":                            server.mentions,
		"GET /api/chats/{id}/panel":                    server.panelTabs,
		"GET /api/chats/{id}/panel/{key}":              server.panelTab,
		"GET /api/chats/{id}/panel/{key}/screen":       server.panelScreen,
		"GET /api/chats/{id}/panel/{key}/stream":       server.panelStream,
		"POST /api/chats/{id}/panel/{key}/input":       server.panelInput,
		"POST /api/chats/{id}/panel":                   server.editPanel,
		"GET /api/hooks":                               remoteapi.GetHooks,
		"POST /api/hooks":                              remoteapi.SaveHooks,
		"GET /api/chats/{id}/items/{index}/images/{n}": server.itemImage,
		"GET /api/devices":                             server.pairedDevices,
		"POST /api/devices/{id}/revoke":                server.revokePairedDevice,
	}
	if !server.local {
		// The server's accounts, for its paired devices; the phone app's own
		// engine keeps its accounts to the phone (/api/local/connections).
		endpoints["GET /api/pairings"] = server.pairings
		endpoints["POST /api/pairings/{id}"] = server.answerPairing
		endpoints["GET /api/connections"] = server.localConnections
		endpoints["POST /api/connections"] = server.saveNetworkConnection
		endpoints["POST /api/connections/models"] = server.draftLocalConnectionModels
		endpoints["GET /api/connections/{id}/models"] = server.localConnectionModels
		endpoints["POST /api/connections/{id}/disconnect"] = server.localConnectionDisconnect
		endpoints["POST /api/connections/{id}/login"] = server.networkConnectionLogin
		endpoints["POST /api/connections/{id}/login/complete"] = server.networkConnectionLoginComplete
		endpoints["POST /api/connections/refresh"] = server.refreshLocalModels
	}
	syncEngine := server.syncEngine()
	syncManifest, syncExport, syncImport := syncEngine.Routes()
	endpoints["GET /api/sync/base"] = syncEngine.BaseRoute
	endpoints[projectsync.TransferRoute] = syncEngine.ServeTransfer
	endpoints["POST /api/chats/{id}/continue"] = server.continueHere
	endpoints["POST /api/sync/base"] = syncEngine.BaseRoute
	endpoints["GET /api/sync/manifest"] = syncManifest
	endpoints["POST /api/sync/export"] = syncExport
	endpoints["POST /api/sync/import"] = syncImport
	// Skills, plugins and MCP servers (internal/extensions); a change is
	// told to the clients.
	for path, handler := range extensions.Handlers(func() {
		server.mu.Lock()
		server.broadcastLocked("extensions", map[string]bool{"changed": true})
		server.mu.Unlock()
	}) {
		endpoints[path] = handler
	}
	for path, handler := range githubconnector.Handlers() {
		endpoints[path] = handler
	}
	for path, handler := range gitforge.Handlers() {
		endpoints[path] = handler
	}
	for path, handler := range usage.Handlers(server.usage, server.prices, server.usageNames, server.accountDisabled, nil) {
		if path == "GET /api/usage" {
			serve := handler
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("chat") == "" {
					server.noteAllLimits() // the subscriptions' pace, read fresh
				}
				serve(w, r)
			}
		}
		endpoints[path] = handler
	}
	server.loopyRoutes(endpoints)
	for path, handler := range gitrepo.Handlers(gitTarget{server}, githubconnector.Default.Authorizations) {
		endpoints[path] = handler
	}
	return endpoints
}

func (server *headlessServer) state(w http.ResponseWriter, r *http.Request) {
	claudeCode := hasClaudeCode() // disk LookPath outside server.mu
	server.mu.Lock()
	snapshot := map[string]any{
		"name":              server.name,
		"projects":          slices.Clone(server.projects),
		"worktrees":         maps.Clone(server.worktrees),
		"machines":          server.machinesLocked(),
		"projectMachines":   server.projectMachinesLocked(),
		"workspace":         server.cfg.Workspace,
		"projectManagement": true,
		"projectActions":    true,
		"chats":             server.summariesLocked(),
		"sidebar":           server.sidebarLocked(),
		"settings":          server.settingsLocked(),
		"browser":           server.hasBrowser(), // false: no Browser Use here (the slim image, no client lending its browser)
		"ownBrowser":        server.ownBrowser(), // false: no Chromium of its own (Install Chromium)
		"lentBrowser":       server.browserStateLocked()["lentBrowser"],
		"claudeCode":        claudeCode, // false: no claude command (the slim image)
		"installs":          server.installsLocked(),
	}
	seq := server.hub.Seq()
	server.mu.Unlock()
	writeSnapshot(w, r, seq, snapshot)
}

func (server *headlessServer) chat(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		server.mu.Unlock()
		core.Fail(w, 404, "Chat not found")
		return
	}
	first, end := remoteapi.Page(r, len(chat.Items))
	items := make([]remoteapi.Item, 0, end-first)
	for i := first; i < end; i++ {
		items = append(items, server.itemLocked(chat, i))
	}
	snapshot := map[string]any{
		"chat":  remoteapi.Chat{ID: chat.ID, Title: chat.Title, Workspace: chat.Config.Workspace, Machine: server.machineLabelLocked(chat.Config.MachineID), Running: chat.run != nil, Items: len(chat.Items)},
		"items": items,
		"first": first,
		"total": len(chat.Items),
		"meta":  server.metaLocked(chat),
	}
	seq := server.hub.Seq()
	server.mu.Unlock()
	writeSnapshot(w, r, seq, snapshot)
}

// writeSnapshot answers a read of the state or of a chat with the
// number of the last event sent (X-1loop-Seq): the events after it are
// newer than this answer. Its ETag spares the body when nothing changed
// since the client's copy (If-None-Match). Both are new with #591: older
// clients ignore them. Runs without server.mu so JSON marshaling, hashing
// and slow TCP writes never stall other requests or agent state updates.
func writeSnapshot(w http.ResponseWriter, r *http.Request, seq uint64, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		core.Fail(w, 500, "Unable to encode the reply")
		return
	}
	sum := sha256.Sum256(data)
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("X-1loop-Seq", strconv.FormatUint(seq, 10))
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	w.Write(append(data, '\n'))
}

// chatContext is the chat's window by category with the MCP tools' list.
func (server *headlessServer) chatContext(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		server.mu.Unlock()
		core.Fail(w, 404, "Chat not found")
		return
	}
	cfg := chat.Config
	history := slices.Clone(chat.History)
	cached := chat.ContextUsage
	classic := server.classic
	server.mu.Unlock()
	usage := agent.ChatContextUsage(cfg, history, cached, classic)
	if usage == nil {
		core.Fail(w, 404, "No context usage yet")
		return
	}
	core.WriteJSON(w, 200, usage)
}

// compactions are the chat's last ones, before and after (#128).
func (server *headlessServer) compactions(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		server.mu.Unlock()
		core.Fail(w, 404, "Chat not found")
		return
	}
	records := chat.Compaction.List()
	server.mu.Unlock()
	core.WriteJSON(w, 200, map[string]any{"records": records})
}

// mentions are what a chat's composer offers after "@" (?chat=, a new
// chat's without it).
func (server *headlessServer) mentions(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	chat := server.chatLocked(r.URL.Query().Get("chat"))
	if chat == nil {
		chat = &serverChat{Config: server.cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}}
	}
	cfg := server.runConfigLocked(chat, nil)
	server.mu.Unlock()
	mentions := agent.Mentions(cfg)
	if mentions == nil {
		mentions = []agent.Mention{}
	}
	core.WriteJSON(w, 200, map[string]any{"mentions": mentions})
}

// renameChat gives a chat the title typed on a phone or in the web client.
func (server *headlessServer) renameChat(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Title string `json:"title"`
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	title := remoteapi.CleanChatTitle(args.Title)
	if title == "" {
		core.Fail(w, 400, "A chat needs a title")
		return
	}
	server.mu.Lock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		server.mu.Unlock()
		core.Fail(w, 404, "Chat not found")
		return
	}
	err := server.setTitleLocked(chat, title)
	server.mu.Unlock()
	if err != nil {
		core.Fail(w, 500, err.Error())
		return
	}
	core.WriteJSON(w, 200, map[string]any{"ok": true, "title": title})
}

// deleteChatsLocked deletes these chats, stopping those that run, and
// releases the lock.
func (server *headlessServer) deleteChatsLocked(gone []*serverChat) ([]string, error) {
	previous := server.chats
	kept := make([]*serverChat, 0, len(previous))
	for _, candidate := range previous {
		if !slices.Contains(gone, candidate) {
			kept = append(kept, candidate)
		}
	}
	server.chats = kept
	if err := server.saveOutsideLocked(); err != nil {
		server.chats = restoredChats(previous, server.chats, gone)
		server.mu.Unlock()
		return nil, err
	}
	var tabs []*serverTab
	filed := len(server.sidebar.Filed)
	deleted := make([]string, 0, len(gone))
	for _, member := range gone {
		deleted = append(deleted, member.ID)
		server.sidebar.Forget(member.ID)
		if member.run != nil {
			member.run.cancel()
			member.run = nil
		}
		member.QueuedSubchat = nil
		member.QueuedReason = ""
		member.queue, member.steer = nil, nil
		member.tasks.StopAll()
		agent.DropClaudeChat(member.ID)
		if member.Config.Scratch != "" {
			go func(path string) { _ = agent.RemoveScratchWorkspace(server.scratchBase(), path) }(member.Config.Scratch)
		}
		tabs = append(tabs, member.tabs...)
		member.tabs = nil
	}
	server.subchatQueue = slices.DeleteFunc(server.subchatQueue, func(c *serverChat) bool { return slices.Contains(gone, c) })
	server.drainSubchatQueueLocked()
	if len(server.sidebar.Filed) != filed {
		if err := server.saveSettingsLocked(); err != nil {
			log.Printf("Unable to save the chat folders: %v", err)
		}
	}
	server.broadcastLocked("chats", server.chatsEventLocked())
	server.mu.Unlock()
	for _, tab := range tabs {
		tab.close()
	}
	return deleted, nil
}

// removeChat deletes a chat with its subchats; their worktrees stay.
func (server *headlessServer) removeChat(id string) error {
	server.mu.Lock()
	chat := server.chatLocked(id)
	if chat == nil {
		server.mu.Unlock()
		return errors.New("it is gone already")
	}
	_, err := server.deleteChatsLocked(append([]*serverChat{chat}, server.subtreeLocked(chat)...))
	return err
}

// deleteChat deletes a chat with its subchats at every level: those that
// run stop first. The worktrees they were given go too when asked, unless
// they have uncommitted changes or another chat works in them.
func (server *headlessServer) deleteChat(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Worktree bool `json:"worktree"` // a subchat's: remove its worktree and branch too
	}
	_ = core.ReadJSON(r, &args)
	server.mu.Lock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		server.mu.Unlock()
		core.Fail(w, 404, "Chat not found")
		return
	}
	gone := append([]*serverChat{chat}, server.subtreeLocked(chat)...)
	var worktrees []string
	projects := map[string]string{}
	if args.Worktree {
		for _, member := range gone {
			if folder := server.ownWorktreeLocked(member, gone); folder != "" && !slices.Contains(worktrees, folder) {
				worktrees = append(worktrees, folder)
				projects[folder] = server.worktrees[folder]
			}
		}
	}
	deleted, err := server.deleteChatsLocked(gone)
	if err != nil {
		core.Fail(w, 500, err.Error())
		return
	}
	reply := map[string]any{"ok": true, "deleted": deleted}
	var notes []string
	for _, worktree := range worktrees {
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		kept, err := agent.RemoveSubchatWorktree(ctx, gitrepo.Local, worktree, false)
		cancel()
		if err != nil {
			kept = "The worktree " + worktree + " was kept: " + err.Error()
		} else {
			gitTarget{server}.Removed(projects[worktree], worktree)
		}
		if kept != "" {
			notes = append(notes, kept)
		}
	}
	if len(notes) > 0 {
		reply["note"] = strings.Join(notes, "\n")
	}
	core.WriteJSON(w, 200, reply)
}

// clearBrowser erases what the agent's browser keeps: cookies and logins,
// cache, site data, history. On the phone the browser is Android's
// WebView: the app clears it, over its bridge.
func (server *headlessServer) clearBrowser(w http.ResponseWriter, r *http.Request) {
	if server.bridge != nil { // the phone's WebView, for a device paired with it
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		var reply map[string]any
		if err := server.bridge.call(ctx, "browser_clear", nil, &reply); err != nil {
			core.Fail(w, 500, "Some data could not be cleared: "+err.Error())
			return
		}
		core.WriteJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if err := browser.ClearData(server.engine); err != nil {
		core.Fail(w, 500, "Some data could not be cleared: "+err.Error())
		return
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

// itemImage serves a picture of an item: what the model saw.
func (server *headlessServer) itemImage(w http.ResponseWriter, r *http.Request) {
	remoteapi.ItemImage(w, r, func(index int) ([]core.ImagePart, bool) {
		server.mu.Lock()
		chat := server.chatLocked(r.PathValue("id"))
		if chat == nil || index < 0 || index >= len(chat.Items) {
			server.mu.Unlock()
			return nil, false
		}
		item := chat.Items[index]
		server.mu.Unlock()
		return agent.ToolImages(item), true // may read a file: not under the lock
	})
}

// stopTask is a background task's own Stop.
func (server *headlessServer) stopTask(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	chat := server.chatLocked(r.PathValue("id"))
	server.mu.Unlock()
	if chat == nil || !chat.tasks.Stop(r.PathValue("task")) {
		core.Fail(w, 404, "This task is not running")
		return
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) send(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Chat, Text, Mode, Workspace string
		NoFolder                    bool // a new chat in a folder 1loop makes for it
		Attachments                 []agent.FileAttachment
		Images                      []core.ImagePart
		Handoff                     *agent.HandoffChoice // the answer to a handoff the server asked for
		Folder                      string               // the chat folder a new chat goes in
	}
	if core.ReadJSON(r, &args) != nil || strings.TrimSpace(args.Text) == "" && len(args.Attachments) == 0 && len(args.Images) == 0 {
		core.Fail(w, 400, "Nothing to send")
		return
	}
	server.mu.Lock()
	chat := server.chatLocked(args.Chat)
	if text := strings.TrimSpace(args.Text); text == "/subchat" || strings.HasPrefix(text, "/subchat ") {
		err := server.subchatCommandLocked(chat, strings.TrimPrefix(text, "/subchat"))
		server.mu.Unlock()
		if err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		core.WriteJSON(w, 200, map[string]string{"chat": args.Chat})
		return
	}
	// /goal is 1loop's, never the model's (agent/goal.go).
	goal, isGoal := agent.ParseGoalCommand(args.Text)
	isGoal = isGoal && len(args.Attachments) == 0 && len(args.Images) == 0
	if isGoal && chat != nil {
		err := server.goalCommandLocked(chat, goal)
		server.mu.Unlock()
		if err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		core.WriteJSON(w, 200, map[string]string{"chat": chat.ID})
		return
	}
	if isGoal && goal.Action != "set" {
		server.mu.Unlock()
		core.Fail(w, 400, "This chat has no goal yet: /goal <objective> sets one and starts working on it")
		return
	}
	workspace := args.Workspace
	if chat != nil {
		if workspace != "" && workspace != chat.Config.Workspace {
			server.mu.Unlock()
			core.Fail(w, 400, "This chat belongs to another project")
			return
		}
		workspace = chat.Config.Workspace
	}
	if args.Chat != "" && chat == nil {
		server.mu.Unlock()
		core.Fail(w, 404, "Chat not found")
		return
	}
	var err error
	var machine agent.Machine
	machineID := ""
	scratch := args.NoFolder && chat == nil
	if !scratch {
		if chat != nil {
			machineID = chat.Config.MachineID
		} else {
			machineID = server.projectMachines[workspace]
		}
		if found := server.machineLocked(machineID); found != nil {
			machine = found
			workspace, err = server.workspaceLocked(workspace)
		} else if machineID != "" {
			err = fmt.Errorf("This project's SSH machine is no longer on the server: ssh on its console lists them")
		} else {
			workspace, err = server.workspaceLocked(workspace)
		}
	}
	server.mu.Unlock()
	if scratch {
		workspace, err = agent.NewScratchWorkspace(server.scratchBase())
	}
	if err != nil {
		core.Fail(w, 403, err.Error())
		return
	}
	var m agent.Message
	if machine != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		m, err = machineAttachedMessage(ctx, machine, workspace, args.Text, args.Attachments)
		cancel()
	} else {
		m, err = remoteapi.AttachedMessage(workspace, args.Text, args.Attachments)
	}
	if err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	m.Images = append(m.Images, args.Images...)
	var newGoal *agent.GoalState // a new chat started by /goal
	if isGoal {
		newGoal = &agent.GoalState{}
		outcome, err := newGoal.Command(goal, false, server.cfg.Provider)
		if err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		m = *outcome.Start
		args.Text = goal.Objective // the chat's title
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if chat != nil && chat.Away.Holds() {
		core.Fail(w, 409, chat.awayRefusal())
		return
	}
	if chat == nil {
		if server.cfg.Model == "" {
			core.Fail(w, 409, "Configure a provider and model on the server first")
			return
		}
		titleText := args.Text
		if strings.TrimSpace(titleText) == "" {
			if len(args.Attachments) > 0 {
				titleText = args.Attachments[0].Name
			} else {
				titleText = "Image"
			}
		}
		title := []rune(strings.Join(strings.Fields(titleText), " "))
		if len(title) > 50 {
			title = title[:50]
		}
		cfg := server.cfg
		cfg.Workspace, cfg.Scratch, cfg.MachineID = workspace, "", machineID
		if scratch {
			cfg.Scratch = workspace
		}
		cfg.ClearSessions()
		cfg.RanWith = nil
		if !scratch {
			cfg = server.withProjectModelLocked(cfg) // the project's default model, if it has one
		}
		chat = server.panelHomes["home:"+workspace]
		if chat == nil {
			chat = &serverChat{Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}}
		}
		delete(server.panelHomes, "home:"+workspace)
		chat.ID, chat.Title, chat.Config = core.Identifier()[:16], string(title), cfg
		if newGoal != nil {
			chat.Goal = newGoal
		}
		server.chats = append([]*serverChat{chat}, server.chats...)
		server.nameNewChatLocked(chat, m)
	}

	if chat.handoff == nil && chat.run == nil {
		// Another provider, account or model than the chat's last turn: the
		// client first asks the user how the new one receives the chat.
		if cfg := server.runConfigLocked(chat, nil); agent.HandoffNeeded(cfg, chat.History) {
			plan, previous := server.handoffPlanLocked(chat, cfg, chat.History)
			if args.Handoff == nil || args.Handoff.Target != nil && *args.Handoff.Target != agent.IdentityOf(cfg) {
				core.WriteJSON(w, 409, map[string]any{"error": "Choose how " + plan.To + " receives this conversation", "handoff": plan})
				return
			}
			if problem := plan.Problem(*args.Handoff); problem != "" {
				core.Fail(w, 400, problem)
				return
			}
			chat.handoff = &pendingHandoff{choice: *args.Handoff, plan: plan, previous: previous}
		}
	}

	// The sidebar lists the chat and its project first (#699).
	keys := []string{remoteapi.ChatKey(chat.ID)}
	if !chat.Config.InScratch() {
		project := chat.Config.Workspace
		if owner := server.worktrees[project]; owner != "" {
			project = owner
		}
		keys = append(keys, remoteapi.ProjectKey(project))
		if args.Chat == "" {
			server.sidebar.FileNew(remoteapi.ChatKey(chat.ID), remoteapi.ProjectKey(project), args.Folder)
		}
	}
	server.sidebar.Touch(time.Now().UnixNano(), keys...)
	if err := server.saveSettingsLocked(); err != nil {
		log.Printf("Unable to save the sidebar's order: %v", err)
	}

	if chat.run != nil {
		// A message sent while the agent works is queued for the next turn
		// ("send", "queue"); "steer" joins the task at its next step (#433).
		if args.Mode == "steer" {
			chat.steer = append(chat.steer, m)
		} else {
			chat.queue = append(chat.queue, m)
		}
		server.changedLocked(chat, -1)
	} else {
		server.runLocked(chat, m)
	}
	core.WriteJSON(w, 200, map[string]string{"chat": chat.ID})
}

// changeSidebar is POST /api/sidebar: a client pins or moves a project or
// chat (#699); every client gets the new order with the chats.
func (server *headlessServer) changeSidebar(w http.ResponseWriter, r *http.Request) {
	var change remoteapi.SidebarChange
	if core.ReadJSON(r, &change) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	previous := server.sidebarLocked()
	if err := server.sidebar.Apply(change, time.Now().UnixNano()); err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	if err := server.saveSettingsLocked(); err != nil {
		server.sidebar = previous
		core.Fail(w, 500, "Unable to save the order")
		return
	}
	server.broadcastLocked("chats", server.chatsEventLocked())
	core.WriteJSON(w, 200, map[string]any{"sidebar": server.sidebarLocked()})
}

func (server *headlessServer) stop(w http.ResponseWriter, r *http.Request) {
	var args struct{ Chat string }
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if chat := server.chatLocked(args.Chat); chat != nil && chat.Subchat != nil { // a subchat stops with the subchats under it
		server.stopTreeLocked(chat, 0)
		chat.queue, chat.steer = nil, nil
	} else if chat != nil && chat.run != nil {
		chat.run.cancel()
		chat.queue = nil
		chat.steer = nil
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

// dismissNextStep is POST /api/next-step/dismiss {chat, index}: the user
// closed the chat's next-step card without a reply (#869). The model hears
// nothing; the clients see the card go and the chat stop waiting.
func (server *headlessServer) dismissNextStep(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Chat  string
		Index int
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	chat := server.chatLocked(args.Chat)
	if chat == nil {
		core.Fail(w, 404, "Chat not found")
		return
	}
	if agent.DismissWrapUp(chat.Items, args.Index) {
		server.changedLocked(chat, args.Index)
		server.broadcastLocked("chats", server.chatsEventLocked())
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) editQueue(w http.ResponseWriter, r *http.Request) {
	var args remoteapi.QueueAction
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	chat := server.chatLocked(r.PathValue("id"))
	if chat == nil {
		core.Fail(w, 404, "Chat not found")
		return
	}
	lane := &chat.queue
	if args.Steer {
		lane = &chat.steer
	}
	switch args.Action {
	case "move":
		to := args.Index + args.Delta
		if args.Index >= 0 && to >= 0 && args.Index < len(chat.queue) && to < len(chat.queue) {
			chat.queue[args.Index], chat.queue[to] = chat.queue[to], chat.queue[args.Index]
		}
	case "remove":
		if args.Index >= 0 && args.Index < len(*lane) {
			*lane = append((*lane)[:args.Index], (*lane)[args.Index+1:]...)
		}
	case "send_now":
		if args.Index >= 0 && args.Index < len(chat.queue) {
			msg := chat.queue[args.Index]
			chat.queue = append(chat.queue[:args.Index], chat.queue[args.Index+1:]...)
			if chat.run != nil {
				chat.steer = append(chat.steer, msg)
			} else {
				server.runLocked(chat, msg)
			}
		}
	case "edit":
		if args.Index >= 0 && args.Index < len(*lane) {
			text := strings.TrimSpace(args.Text)
			msg := (*lane)[args.Index]
			if text == "" && len(msg.Images) == 0 && len(msg.Files) == 0 {
				*lane = append((*lane)[:args.Index], (*lane)[args.Index+1:]...)
			} else {
				msg.Content = agent.AttachmentText(text, msg.Files)
				(*lane)[args.Index] = msg
			}
		}
	case "clear":
		chat.queue, chat.steer = nil, nil
	default:
		core.Fail(w, 400, "Unknown queue action")
		return
	}
	server.changedLocked(chat, -1)
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) answer(w http.ResponseWriter, r *http.Request) {
	var args struct {
		ID      string
		Answers map[string]string
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	if !server.backend.Answer(args.ID, args.Answers) {
		core.Fail(w, 404, "These questions were already answered")
		return
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) approve(w http.ResponseWriter, r *http.Request) {
	var args struct {
		ID string
		agent.ApprovalAnswer
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	if !server.backend.AnswerApproval(args.ID, args.ApprovalAnswer) {
		core.Fail(w, 404, "This approval is no longer waiting")
		return
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

// searchChats is GET /api/search?q= (#700): the server's chats by their
// title or their messages.
func (server *headlessServer) searchChats(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	entries := make([]remoteapi.SearchEntry, 0, len(server.chats))
	for _, chat := range server.chats {
		entries = append(entries, remoteapi.NewSearchEntry(chat.ID, chat.Title, remoteapi.ChatTexts(chat.Items)))
	}
	server.mu.Unlock()
	remoteapi.SearchChats(w, r, entries)
}

// review is the files of an edit waiting for approval (#242).
func (server *headlessServer) review(w http.ResponseWriter, r *http.Request) {
	files := server.backend.Review(r.URL.Query().Get("id"))
	if files == nil {
		core.Fail(w, 404, "This approval is no longer waiting")
		return
	}
	core.WriteJSON(w, 200, map[string]any{"files": files})
}

func (server *headlessServer) setAutoResume(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Policy agent.AutoResume `json:"policy"`
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	if err := args.Policy.Validate(); err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	for _, step := range args.Policy.Steps {
		if step.Action != "switch" {
			continue
		}
		found := false
		for _, choice := range server.choices {
			if choice.Connection.ID == step.ConnectionID && choice.ID == step.Model && choice.Connection.Enabled {
				found = true
				break
			}
		}
		if !found {
			core.Fail(w, 400, "Resume model is unavailable")
			return
		}
	}
	server.autoResume = &args.Policy
	if err := server.saveSettingsLocked(); err != nil {
		core.Fail(w, 500, "Unable to save resume settings")
		return
	}
	server.broadcastLocked("settings", server.settingsLocked())
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) setModelCompaction(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Label string `json:"label"`
		Limit int    `json:"limit"`
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	choice, ok := server.choices[args.Label]
	if !ok {
		core.Fail(w, 400, "Unknown model")
		return
	}
	for i := range server.connections {
		connection := &server.connections[i]
		if connection.ID != choice.Connection.ID {
			continue
		}
		if err := connection.SetCompactLimit(choice.ID, args.Limit); err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		if err := server.saveSettingsLocked(); err != nil {
			core.Fail(w, 500, "Unable to save context settings")
			return
		}
		server.broadcastLocked("settings", server.settingsLocked())
		core.WriteJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	core.Fail(w, 404, "Connection not found")
}

func (server *headlessServer) setModel(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Chat, Label, Effort string
		Tier                *string
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	target := &server.cfg
	chat := server.chatLocked(args.Chat)
	if args.Chat != "" {
		if chat == nil {
			core.Fail(w, 404, "Chat not found")
			return
		}
		if chat.run != nil {
			core.Fail(w, 409, "Stop this chat before changing its model")
			return
		}
		target = &chat.Config
	}
	next := *target
	if args.Label != "" {
		choice, ok := server.choices[args.Label]
		if !ok {
			core.Fail(w, 400, "Unknown model")
			return
		}
		next = server.configFor(choice, next)
	}
	if args.Effort != "" {
		choice, ok := server.choices[server.labelLocked(next)]
		if !ok || !agent.Contains(choice.Efforts, args.Effort) {
			core.Fail(w, 400, "Unsupported reasoning level")
			return
		}
		next.Effort = args.Effort
	}
	if args.Tier != nil {
		choice, ok := server.choices[server.labelLocked(next)]
		if !ok || *args.Tier != "" && agent.TierFor(choice, *args.Tier) != *args.Tier {
			core.Fail(w, 400, "Unsupported speed")
			return
		}
		next.ServiceTier = *args.Tier
	}
	*target = next
	if args.Chat == "" {
		if err := server.saveSettingsLocked(); err != nil {
			core.Fail(w, 500, "Unable to save model selection")
			return
		}
	}
	if chat != nil {
		server.changedLocked(chat, -1)
	}
	server.broadcastLocked("settings", server.settingsLocked())
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) setApprovalMode(w http.ResponseWriter, r *http.Request) {
	var args struct{ Mode string }
	if core.ReadJSON(r, &args) != nil || !agent.Contains([]string{"approval", "yolo", "auto"}, args.Mode) {
		core.Fail(w, 400, "Unknown approval mode")
		return
	}
	server.mu.Lock()
	var closed []*serverTab
	if args.Mode != server.approvalMode {
		server.terminalRevision++
	}
	if server.bridge != nil && (server.approvalMode == "yolo") != (args.Mode == "yolo") {
		for _, chat := range server.panelContextsLocked() {
			if chat.run != nil {
				chat.run.cancel()
			}
			for i := len(chat.tabs) - 1; i >= 0; i-- {
				if chat.tabs[i].terminal != nil {
					closed = append(closed, server.detachTabLocked(chat, i))
				}
			}
		}
		server.scheduleSaveLocked()
	}
	server.approvalMode = args.Mode
	err := server.saveSettingsLocked()
	if err == nil {
		server.broadcastLocked("settings", server.settingsLocked())
	}
	server.mu.Unlock()
	for _, tab := range closed {
		tab.close()
	}
	if err != nil {
		core.Fail(w, 500, "Unable to save permissions")
		return
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (server *headlessServer) editPanel(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Action, Kind, Key, URL string
		Root                   bool // the phone's Debian terminal (Settings → Linux)
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	chat := server.panelChatLocked(r.PathValue("id"))
	server.mu.Unlock()
	if chat == nil {
		core.Fail(w, 404, "Chat not found")
		return
	}
	var result agent.PanelToolResult
	var err error
	switch {
	case args.Action == "open" && args.Kind == "browser":
		if server.bridge != nil && !server.bridge.available(r.Context(), "browser") {
			core.Fail(w, 409, "Local browser is unavailable")
			return
		}
		raw, _ := json.Marshal(map[string]string{"action": "open", "tab_id": "", "url": args.URL})
		result, err = server.browserTools(chat)(r.Context(), "browser_tabs", raw)
	case args.Action == "open" && args.Kind == "terminal" && args.Root:
		var key string
		key, err = server.openDebianTerminal(r, chat)
		if err == nil {
			core.WriteJSON(w, 200, map[string]string{"key": key})
			return
		}
	case args.Action == "open" && args.Kind == "terminal":
		raw, _ := json.Marshal(map[string]string{"action": "open", "session_id": "", "cwd": ""})
		result, err = server.terminalTools(chat)(r.Context(), "terminal_tabs", raw)
	case args.Action == "close":
		var closed *serverTab
		server.mu.Lock()
		for index, tab := range chat.tabs {
			if tab.key() == args.Key {
				closed = server.detachTabLocked(chat, index)
				break
			}
		}
		server.scheduleSaveLocked()
		server.mu.Unlock()
		if closed != nil {
			closed.close()
		}
	default:
		core.Fail(w, 400, "Choose browser or terminal")
		return
	}
	if err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	core.WriteJSON(w, 200, map[string]string{"result": result.Text})
}

// projectFiles serves the file browser in a registered project.
func (server *headlessServer) projectFiles(handler func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		server.mu.Lock()
		workspace, err := server.workspaceLocked(r.URL.Query().Get("workspace"))
		label := server.machineLabelLocked(server.projectMachines[workspace])
		server.mu.Unlock()
		if err != nil {
			core.Fail(w, 403, err.Error())
			return
		}
		if label != "" {
			noMachineFiles(w, label)
			return
		}
		handler(w, r, workspace)
	}
}

func (server *headlessServer) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	server.mu.Lock()
	workspace, err := server.workspaceLocked(r.URL.Query().Get("workspace"))
	machine := server.projectMachineLocked(workspace)
	server.mu.Unlock()
	if err != nil {
		core.Fail(w, 403, err.Error())
		return
	}
	if machine != nil {
		uploadMachineAttachment(w, r, machine, workspace)
		return
	}
	remoteapi.UploadAttachment(w, r, workspace)
}

func (server *headlessServer) setDefaultModels(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Account string            `json:"account"`
		Models  map[string]string `json:"models"`
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	catalog := []agent.ModelChoice{}
	for _, choice := range server.choices {
		catalog = append(catalog, choice)
		catalog = append(catalog, choice.DefaultTargets...)
	}
	for i, original := range server.connections {
		if original.ID != args.Account {
			continue
		}
		updated := original
		if err := updated.SetDefaultModels(args.Models, catalog); err != nil {
			core.Fail(w, 400, err.Error())
			return
		}
		server.connections[i] = updated
		if err := server.saveSettingsLocked(); err != nil {
			server.connections[i] = original
			core.Fail(w, 500, "Unable to save Default preset")
			return
		}
		server.modelRevision++
		go server.loadModels()
		core.WriteJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	core.Fail(w, 404, "Connection not found")
}

// restoredChats puts back the chats a failed delete removed, in their
// order, keeping those created while the state was being saved.
func restoredChats(previous, current, gone []*serverChat) []*serverChat {
	var chats []*serverChat
	for _, chat := range current {
		if !slices.Contains(previous, chat) {
			chats = append(chats, chat)
		}
	}
	for _, chat := range previous {
		if slices.Contains(gone, chat) || slices.Contains(current, chat) {
			chats = append(chats, chat)
		}
	}
	return chats
}
