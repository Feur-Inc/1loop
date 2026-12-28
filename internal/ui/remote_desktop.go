// SPDX-License-Identifier: MPL-2.0

package ui

// The desktop as a client of a headless server (docs/SERVER.md): connecting and
// pairing, then the server as the window's execution target, as on the phone.
// Its projects and chats take the sidebar's place, and they open, run and
// show in the same conversation, composer and side panel as this computer's.

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
	"1loop/internal/update"
)

// connectServer asks first whether a server runs already, and guides its
// setup when none does (server_setup.go, #443).
func (ui *desktopUI) connectServer() {
	ui.serverSetup("Connect a server", ui.connectServerAddress)
}

// connectServerAddress connects a running server by its address.
func (ui *desktopUI) connectServerAddress() {
	saved := loadServerAddress()
	address, pin := widget.NewEntry(), widget.NewEntry()
	address.SetText(saved.URL)
	address.SetPlaceHolder("https://192.168.1.20:47101")
	pin.SetText(saved.Fingerprint)
	pin.SetPlaceHolder("SHA-256 fingerprint from the server console")
	var sheet *sheet
	connect := newRow("Connect", nil, stylePrimary, nil)
	connect.onTap = func() {
		target := serverAddress{URL: address.Text, Fingerprint: pin.Text}
		if known, ok := pairedServer(target.URL); ok && known.Fingerprint == target.Fingerprint { // any server paired, not only the last
			target.Token = known.Token
		}
		client, err := newRemoteClient(target)
		if err != nil {
			ui.notice("Remote server", err.Error())
			return
		}
		connect.Disable()
		go func() {
			ctx, cancel := context.WithTimeout(ui.ctx, 10*time.Second)
			defer cancel()
			if target.Token != "" {
				var state map[string]any
				err = client.json(ctx, "GET", "/api/state", nil, &state)
				if err == nil {
					fyne.Do(func() { sheet.dismiss(); ui.useServer(client) })
					return
				}
			}
			var reply struct {
				Pairing, Code, Command string
				Console, Phone         bool
			}
			err = client.json(ctx, "POST", "/api/pair", map[string]string{"device": "1loop desktop"}, &reply)
			fyne.Do(func() {
				connect.Enable()
				if err != nil {
					ui.notice("Remote server", err.Error())
					return
				}
				if !reply.Console {
					ui.notice("Remote server", "That is a desktop's phone remote. Use a headless HTTPS server.")
					return
				}
				sheet.dismiss()
				ui.confirmServerPair(client, reply.Pairing, reply.Code, reply.Command, reply.Phone, false, ui.useNewServer)
			})
		}()
	}
	sheet = ui.modal("Connect a server", container.NewVBox(
		note("Runs the agent and files on its own machine. Approve it next."),
		widget.NewLabel("HTTPS address"), address,
		widget.NewLabel("Certificate fingerprint (only for a self-signed certificate)"), pin,
		note("The server's console prints this SHA-256 fingerprint when it starts.")), 620, nil, connect)
}

// confirmServerPair waits for the pairing's approval, and connects as soon
// as it comes: from a paired device, the server's console or, in local mode,
// the phone. A pairing the setup link approved connects at once.
// paired keeps the server once paired: useNewServer, or the browser
// client's linkPairedServer.
func (ui *desktopUI) confirmServerPair(client *remoteClient, pairingID, code, command string, phone, approved bool, paired func(*remoteClient) error) {
	ctx, stop := context.WithCancel(ui.ctx)
	status := widget.NewLabel("Waiting for approval…")
	status.Wrapping = fyne.TextWrapWord
	var sheet *sheet
	go func() {
		defer stop()
		for {
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			var reply struct{ Token string }
			err := client.json(attempt, "POST", "/api/pair/confirm", map[string]string{"pairing": pairingID, "code": code}, &reply)
			cancel()
			if ctx.Err() != nil {
				return
			}
			var refused remoteError
			if err == nil || !errors.As(err, &refused) || refused.status != http.StatusConflict { // 409: not approved yet
				fyne.Do(func() {
					if err == nil {
						client.address.Token = reply.Token
						err = paired(client)
					}
					if err != nil {
						if sheet == nil { // the setup link: no sheet shown yet
							ui.notice("Remote server", err.Error())
						} else {
							status.SetText(err.Error())
						}
						return
					}
					if sheet != nil {
						sheet.dismiss()
					}
				})
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()
	if approved {
		return
	}
	// The server's command runs on its machine (with docker exec in a
	// container); a server older than it takes the console's only.
	where := "Or type this command in the server's console:"
	if console := "pair " + pairingID + " " + code; command == "" {
		command = console
	} else {
		where = "Or run this command on the server's machine (or type " + console + " in its console):"
	}
	copyCommand := newRow("Copy command", nil, styleChip, func() { fyne.CurrentApp().Clipboard().SetContent(command) })
	body := container.NewVBox(
		note("Approve it on a paired device with this code. Expires in 2 min."),
		codeBlock(code, 80),
		note(where),
		codeBlock(command, 80),
		copyCommand,
		status,
	)
	if phone { // a phone shared on the network: its user types the code in 1loop's request
		body = container.NewVBox(note("On the phone, type this code, then tap Allow. Expires in 2 min."), codeBlock(code, 80), status)
	}
	sheet = ui.modal("Approve this device", body, 620, stop)
}

// useNewServer saves the server just paired as the one to come back to,
// and makes it the window's target.
func (ui *desktopUI) useNewServer(client *remoteClient) error {
	if err := saveServerAddress(client.address); err != nil {
		return err
	}
	ui.useServer(client)
	return nil
}

// askPairing shows a device asking to use the server (the "pairing" event):
// this device's user types the code it shows, or refuses it.
func (remote *remoteDesktop) askPairing(data string) {
	var event struct {
		Pending []struct{ ID, Device string }
	}
	if json.Unmarshal([]byte(data), &event) != nil {
		return
	}
	fyne.Do(func() {
		if remote.ctx.Err() != nil {
			return
		}
		for _, pending := range event.Pending {
			if pending.ID == remote.pairingID {
				return // already asked
			}
		}
		if remote.pairingSheet != nil {
			remote.pairingSheet.dismiss() // answered here or elsewhere, or expired
			remote.pairingSheet, remote.pairingID = nil, ""
		}
		if len(event.Pending) == 0 {
			return
		}
		asked := event.Pending[0]
		entry := widget.NewEntry()
		entry.SetPlaceHolder("Code shown on that device")
		status := widget.NewLabel("")
		status.Wrapping = fyne.TextWrapWord
		var sheet *sheet
		answer := func(approve bool) {
			code := strings.TrimSpace(entry.Text)
			go func() {
				ctx, cancel := context.WithTimeout(remote.ctx, 10*time.Second)
				defer cancel()
				err := remote.client.json(ctx, "POST", "/api/pairings/"+asked.ID, map[string]any{"code": code, "approve": approve}, nil)
				fyne.Do(func() {
					if err != nil {
						status.SetText(err.Error())
						return
					}
					if remote.pairingSheet == sheet {
						remote.pairingSheet = nil // the next event shows the next request
					}
					sheet.dismiss()
				})
			}()
		}
		refuse := newRow("Refuse", nil, styleOutline, func() { answer(false) })
		allow := newRow("Allow", nil, stylePrimary, func() { answer(true) })
		entry.OnSubmitted = func(string) { answer(true) }
		sheet = remote.parent.modal("“"+asked.Device+"” wants to use this server", container.NewVBox(
			note("Runs the agent, commands and files on the server. Type its code."),
			entry, status), 560, nil, refuse, allow)
		remote.parent.window.Canvas().Focus(entry)
		remote.pairingSheet, remote.pairingID = sheet, asked.ID
	})
}

// remoteDesktop is a server in use: the window's execution target.
type remoteDesktop struct {
	parent           *desktopUI
	client           *remoteClient
	ctx              context.Context
	cancel           context.CancelFunc
	window           fyne.Window
	status           interface{ SetText(string) } // the line beside the target, under the conversation
	wake             chan struct{}
	name             string // as the server calls itself
	shown            bool   // its first state arrived: name, projects and chats are its own (show)
	defaultWorkspace string
	current          string // the open chat's ID on the server, "" on the start screen
	mentionsChat     string // the chat mentionList is for
	mentionList      []agent.Mention
	chats            []remoteapi.Chat
	projects         []string
	worktrees        map[string]string      // the server's worktrees: folder → project
	folders          *remoteapi.ChatFolders // its projects' chat folders, nil from a server too old (sidebar_folders.go)
	foldersChanged   bool                   // since the sidebar was last drawn from them (show)
	meta             remoteapi.Meta
	models           []remoteapi.Model
	accounts         []remoteapi.Account
	limits           remoteLimits // the accounts' usage limits (remote_limits.go)
	defaultPresets   bool
	model, effort    string // the server's defaults, for a new chat
	tier             string // and its speed
	approvalMode     string
	autoMode         bool
	namingModel      *agent.NamingModel       // the server's chat naming model
	chatGPTSignIn    bool                     // it signs a ChatGPT account in with this computer's browser (remote_chatgpt.go)
	convs            map[string]*conversation // the server's chats as this window shows them
	fileAttachments  []agent.FileAttachment
	thumbnails       map[string]image.Image // the pictures uploaded from here, by their path on the server
	update           *update.Status         // the server runs an older version (remote_desktop_update.go)
	approvalID       string
	approvalSheet    *sheet
	pairingID        string // a device asking to use the server (askPairing)
	pairingSheet     *sheet
	questionID       string
	questionSheet    *questionCard
	// The open chat's server tabs (browser, terminal, tasks, files).
	tabViews      map[string]fyne.CanvasObject
	tabCancel     map[string]context.CancelFunc
	tabActivate   map[string]func(bool)
	hiddenTabs    map[string]bool
	asked         map[string]bool // kinds the user just asked for: shown when they come
	todoTasks     *fyne.Container
	todoFooter    *fyne.Container // the context breakdown and compaction lines
	todoFooterKey string
	todoUsage     *contextUsageState
	todoTimes     map[string]*canvas.Text // each task's clock, ticking in place
	todoMarks     []*taskMark
	goalClock     *canvas.Text // the goal card's time spent (goal.go)
	todoSignature string
	bgBox         *fyne.Container // the Background tab's list
	bgSignature   string
	openCommands  map[string]bool // the background commands shown in full, by task
	connected     string          // the connection line show last wrote in status
	live          remoteSync      // what is kept between the server's events (remote_desktop_sync.go)
}

// useServer makes a server the window's target: the sidebar lists its
// projects and chats, and what is sent runs there.
func (ui *desktopUI) useServer(client *remoteClient) {
	if ui.server != nil {
		ui.handOver(ui.server)
		ui.server.close()
	} else {
		ui.localCfg = ui.cfg
		if ui.localCfg.MachineID != "" { // back from the server, the target is this computer
			ui.localCfg.MachineID, ui.localCfg.Workspace = "", ui.lastLocalWorkspace()
		}
	}
	ctx, cancel := context.WithCancel(ui.ctx)
	remote := &remoteDesktop{
		parent: ui, client: client, ctx: ctx, cancel: cancel, window: ui.window, status: ui.serverStatus,
		wake: make(chan struct{}, 1), convs: map[string]*conversation{}, openCommands: map[string]bool{},
	}
	remote.resetTabs()
	ui.server = remote
	ui.linkServers() // a server just paired is followed from now on
	if ui.home != "" || ui.loopyServer() == client.address.URL {
		ui.linkLoopy()
	}
	ui.machine.SetText(serverName(client.address.URL))
	ui.serverStatus.SetText("Connecting…")
	ui.serverStatus.Show()
	ui.cfg = agent.Config{} // what the server says replaces it (refreshLoop)
	ui.fileAttachments = nil
	ui.renderAttachments()
	ui.startNew()
	go remote.refreshLoop()
	go remote.events()
	go remote.logTraffic()
	go func() { // the tasks' clocks
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fyne.Do(func() {
					if ctx.Err() == nil {
						remote.renderTasks()
					}
				})
			}
		}
	}()
	remote.checkServerUpdate()
	remote.notify()
}

// useComputer makes this computer the target again.
func (ui *desktopUI) useComputer() {
	if ui.server == nil {
		if ui.cfg.MachineID != "" {
			ui.leaveMachine()
		}
		return
	}
	ui.handOver(ui.server)
	ui.server.close()
	ui.server = nil
	ui.cfg = ui.localCfg
	ui.machine.SetText("This computer")
	ui.serverStatus.SetText("")
	ui.serverStatus.Hide()
	ui.serverBusy.stop()
	ui.startNew()
	ui.renderAttachments()
	ui.showChatModel()
	ui.updateApprovalControl()
}

// serverName is how the target menu names a server: its host.
func serverName(address string) string {
	if parsed, err := url.Parse(address); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return address
}

func (remote *remoteDesktop) close() {
	remote.closeTabs()
	remote.cancel()
	if remote.approvalSheet != nil {
		remote.approvalSheet.dismiss()
	}
	if remote.pairingSheet != nil {
		remote.pairingSheet.dismiss()
	}
	if remote.questionSheet != nil {
		remote.questionSheet.dismiss()
	}
	for _, conv := range remote.convs {
		conv.disposePanel()
	}
}

// targetMenu chooses where the agent works, as on the phone: this
// computer, an SSH machine, a paired server, or another one.
func (ui *desktopUI) targetMenu() {
	if ui.home != "" {
		ui.browserTargetMenu()
		return
	}
	computer := menuAction{label: "This computer", icon: theme.ComputerIcon(), checked: ui.server == nil && ui.cfg.MachineID == "", run: ui.useComputer}
	actions := []menuAction{computer}
	for _, machine := range ui.sshMachines {
		id := machine.ID
		actions = append(actions, menuAction{label: machine.Label(), detail: "SSH · " + machine.User + "@" + machine.Host, icon: iconTerminal,
			checked: ui.server == nil && ui.cfg.MachineID == id, run: func() { ui.useMachine(id) }})
	}
	actions = append(actions, menuAction{label: "Add an SSH machine…", icon: iconPlus, run: func() { ui.prefs.openOn("Remote") }})
	for _, saved := range loadServerAddresses() {
		server := menuAction{label: serverName(saved.URL), detail: saved.URL, icon: iconBrowser, checked: ui.server != nil && ui.server.client.address.URL == saved.URL, run: func() {
			if ui.server != nil && ui.server.client.address.URL == saved.URL {
				return
			}
			client, err := newRemoteClient(saved)
			if err != nil {
				ui.notice("Remote server", err.Error())
				return
			}
			ui.useServer(client)
		}}
		actions = append(actions, server)
	}
	actions = append(actions, menuAction{label: "Connect a server…", icon: iconPlus, run: ui.connectServer})
	if remote := ui.server; remote != nil {
		actions = append(actions,
			menuAction{label: "Server hooks…", icon: iconTerminal, run: remote.editHooks},
			menuAction{label: "Copy a project to the server…", icon: iconFolder, run: remote.copyProject})
		if offer := remote.update; offer != nil && offer.Available {
			label, run := "Update the server to "+offer.Latest, remote.updateServer
			if !offer.CanUpdate {
				label, run = "Server "+offer.Current+" · "+offer.Latest+" is out", func() { remote.status.SetText(offer.Problem) }
			}
			actions = append(actions, menuAction{label: label, icon: iconArrowTurn, run: run})
		}
	}
	showMenu(ui.window, ui.machine, actions)
}

func (remote *remoteDesktop) draftKey(chat string) string {
	if chat == "" {
		return "server:" + remote.client.address.URL + "|" + newChatDraft
	}
	return "server:" + remote.client.address.URL + "|" + chat
}

// conv is a server chat as the window shows it.
func (remote *remoteDesktop) conv(id string) *conversation {
	conv := remote.convs[id]
	if conv == nil {
		conv = &conversation{ID: remote.draftKey(id), server: remote, serverID: id, states: map[int]string{}}
		remote.convs[id] = conv
	}
	for _, chat := range remote.chats {
		if chat.ID == id {
			conv.Title, conv.Config.Workspace = chat.Title, chat.Workspace
		}
	}
	return conv
}

// openChat shows a server chat; its items come with the next refresh.
func (remote *remoteDesktop) openChat(id string) {
	if remote.current == id && remote.parent.current != nil && remote.parent.current.server == remote {
		return
	}
	remote.selectChat(id)
	conv := remote.conv(id)
	remote.parent.openChat(conv)
	if conv.Config.Model != "" {
		remote.showModel(conv.Config.Model, conv.Config.Effort)
	}
	cache := remote.chatCache(id)
	if !cache.loaded { // not the previous chat's items, nor an empty page
		remote.showLoading(true)
		return
	}
	// Opened before in this session: as last seen at once, then the read
	// says what changed (nothing is sent back if nothing did).
	if cache.hasMeta {
		remote.applyMeta(cache.meta)
	}
	if cache.hasTabs {
		remote.syncTabs(conv, cache.tabs)
	}
}

// selectChat follows the chat the window shows: its draft, tabs and dialogs.
func (remote *remoteDesktop) selectChat(id string) {
	remote.current = id
	remote.meta = remoteapi.Meta{}
	remote.closeTabs()
	if id != "" {
		remote.want(wantChat | wantPanel) // read in full on opening, then kept by the events
	} else if remote.model != "" { // a new chat takes the server's model
		remote.showModel(remote.model, remote.effort)
	}
}

func (remote *remoteDesktop) resetTabs() {
	remote.tabViews = map[string]fyne.CanvasObject{}
	remote.tabCancel = map[string]context.CancelFunc{}
	remote.tabActivate = map[string]func(bool){}
	remote.hiddenTabs = map[string]bool{}
	remote.asked = map[string]bool{}
}

// closeTabs ends the streams of the server tabs and takes them out of the
// panel: the next refresh brings back those of the chat on screen. They stay
// open on the server.
func (remote *remoteDesktop) closeTabs() {
	for _, cancel := range remote.tabCancel {
		cancel()
	}
	panel := remote.parent.panel
	if owner := panel.owner; owner != nil && owner.server == remote {
		panel.tabs, panel.active = withoutServerTabs(panel.tabs, panel.active)
	}
	for _, conv := range remote.convs {
		if conv.panel != nil {
			conv.panel.tabs, conv.panel.active = withoutServerTabs(conv.panel.tabs, conv.panel.active)
		}
	}
	remote.resetTabs()
}

// withoutServerTabs is a panel's tabs but the server's, and its active tab.
func withoutServerTabs(tabs []panelTab, active int) ([]panelTab, int) {
	var kept []panelTab
	for i, tab := range tabs {
		if strings.HasPrefix(tab.kind, "server:") {
			if i < active {
				active--
			} else if i == active {
				active = -1
			}
			continue
		}
		kept = append(kept, tab)
	}
	if active < 0 && len(kept) > 0 {
		active = len(kept) - 1
	}
	return kept, active
}

// submit sends what the composer holds to the server: Enter, or Ctrl+Enter
// ("steer") while the chat works.
func (remote *remoteDesktop) submit(mode string) {
	ui := remote.parent
	text := ui.prompt.Text
	if strings.TrimSpace(text) == "" && len(remote.fileAttachments) == 0 {
		return
	}
	if ui.filesAttaching > 0 {
		remote.status.SetText("Files are still being uploaded. Wait before sending.")
		return
	}
	chat := remote.current
	if remote.sending(sendKey(chat)) { // the last one is on its way: the text stays
		return
	}
	pending := "sending:" + core.Identifier() + "|" + remote.draftKey(chat)
	ui.prompt.drafts.set(pending, text)
	ui.prompt.clearSent()
	files := append([]agent.FileAttachment(nil), remote.fileAttachments...)
	remote.fileAttachments = nil
	ui.renderAttachments()
	remote.post(chat, text, mode, nil, files, pending)
}

// post sends a message; a handoff the server asks for is answered first.
func (remote *remoteDesktop) post(chat, text, mode string, handoff *agent.HandoffChoice, files []agent.FileAttachment, pending string) {
	ui := remote.parent
	workspace := ui.cfg.Workspace
	ui.touchOrder(ui.activeTarget(), workspace, chat) // the sidebar lists it first (sidebar_order.go)
	draft := ui.draftKey()                            // where its files go back if it fails
	folder := ui.startFolder().ID                     // of the chat folders, a new chat's
	// With files, the server may spend up to 2 minutes copying them to an SSH
	// machine's project before it answers: a follow-up must not time out here
	// while the server takes it (#545).
	wait := 15 * time.Second
	if len(files) > 0 {
		wait = 3 * time.Minute
	}
	if remote.live.pending == nil {
		remote.live.pending = map[string]*remotePending{}
	}
	sent := &remotePending{}
	remote.live.pending[sendKey(chat)] = sent
	remote.syncSending()
	remote.busy(1)
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, wait)
		defer cancel()
		var reply struct{ Chat string }
		body := map[string]any{"chat": chat, "text": text, "mode": mode, "attachments": files}
		if chat == "" && workspace != "" {
			body["workspace"] = workspace
			if folder != "" {
				body["folder"] = folder
			}
		}
		if handoff != nil {
			body["handoff"] = handoff
		}
		err := remote.client.json(ctx, "POST", "/api/send", body, &reply)
		fyne.Do(func() {
			remote.busy(-1)
			if remote.live.pending[sendKey(chat)] == sent {
				delete(remote.live.pending, sendKey(chat))
			}
			if remote.ctx.Err() != nil {
				return
			}
			remote.syncSending()
			restore := func() {
				key := remote.draftKey(chat)
				if remote.current == chat {
					ui.prompt.restoreDraft(text)
				} else {
					current := ui.prompt.drafts.get(key)
					if current != "" && current != text {
						text = current + "\n\n" + text
					}
					ui.prompt.drafts.set(key, text)
				}
				ui.prompt.drafts.set(pending, "")
				if ui.draftKey() == draft {
					remote.fileAttachments = append(files, remote.fileAttachments...)
					ui.renderAttachments()
				} else {
					ui.parkServerFiles(draft, files)
				}
			}
			if required, ok := err.(handoffRequired); ok {
				showHandoffDialog(remote.window, required.plan, func(choice agent.HandoffChoice) {
					remote.post(chat, text, mode, &choice, files, pending)
				}, restore)
				return
			}
			if err != nil {
				remote.failed("Message not sent", err)
				restore()
				return
			}
			ui.prompt.drafts.set(pending, "")
			if chat == "" && reply.Chat != "" && remote.current == "" && ui.current == nil {
				// The server lists the chat with the next refresh: its folder is
				// the one it was sent to, not the server's default.
				remote.conv(reply.Chat).Config.Workspace = workspace
				remote.openChat(reply.Chat)
			}
			remote.want(wantState) // the chat's own changes come in its events
		})
	}()
}

func (remote *remoteDesktop) addTab(kind string) {
	if remote.current == "" {
		remote.status.SetText("Start a conversation before opening server tools.")
		return
	}
	delete(remote.hiddenTabs, kind)
	remote.asked[kind] = true
	remote.action("/api/chats/"+remote.current+"/panel", map[string]string{"action": "open", "kind": kind})
}

// panelMenu is the side panel's + for a server chat: the server's tools.
func (remote *remoteDesktop) panelMenu(anchor fyne.CanvasObject) {
	showMenu(remote.window, anchor, []menuAction{
		{label: "Tasks", icon: iconCheck, run: func() { remote.showTab("todo") }},
		{label: "Background", icon: toolGlyph("shell"), run: remote.openBackground},
		{label: "Git changes", icon: toolGlyph("edit_file"), run: func() { remote.showTab("changes") }},
		{label: "Browser", icon: iconBrowser, run: func() { remote.addTab("browser") }},
		{label: "Terminal", icon: toolGlyph("shell"), run: func() { remote.addTab("terminal") }},
		{label: "Files", icon: iconFolder, run: remote.openFiles},
	})
}

// showTab shows a tab the server always has (its tasks, its changes).
func (remote *remoteDesktop) showTab(key string) {
	panel := remote.parent.panel
	for i, tab := range panel.tabs {
		if tab.kind == "server:"+key {
			panel.choose(i)
			panel.unfold()
			return
		}
	}
	delete(remote.hiddenTabs, key)
	remote.asked[key] = true
	remote.want(wantPanel)
}

// show updates the server's name, projects and chats in the sidebar.
func (remote *remoteDesktop) show(name, workspace string, chats []remoteapi.Chat, listed []string) {
	ui := remote.parent
	remote.name, remote.defaultWorkspace = name, workspace
	first := !remote.shown
	remote.shown = true
	projects := serverProjectList(workspace, listed, chats, remote.worktrees)
	ui.rememberServerProjects(remote.client.address.URL, projects)
	if ui.cfg.Workspace == "" {
		ui.cfg.Workspace = workspace
		ui.updateHeader()
	}
	// The connection only: the agent's activity is in the transcript and the
	// sidebar (#546). Written when it changes, so that a notice or a failed
	// send's error stays readable instead of being replaced at every refresh.
	if status := "Connected to " + name; status != remote.connected {
		remote.connected = status
		remote.status.SetText(status)
	}
	if !first && !remote.foldersChanged && slices.Equal(remote.chats, chats) && slices.Equal(remote.projects, projects) {
		return
	}
	if remote.foldersChanged {
		ui.startFolderChanged()
	}
	remote.foldersChanged = false
	remote.limits.noteTurns(remote.chats, chats)
	remote.chats, remote.projects = chats, projects
	for _, chat := range chats {
		if conv := remote.convs[chat.ID]; conv != nil && conv.Title != chat.Title {
			conv.Title = chat.Title
			if conv == ui.current {
				ui.updateHeader()
			}
		}
	}
	ui.renderChats()
}

// projectMenu is the composer's folder chip for a server: its projects.
func (remote *remoteDesktop) projectMenu(anchor fyne.CanvasObject) {
	ui := remote.parent
	var actions []menuAction
	for _, p := range remote.projects {
		p := p
		actions = append(actions, menuAction{label: path.Base(filepath.ToSlash(p)), detail: p, checked: p == ui.cfg.Workspace, group: p, run: func() { remote.selectProject(p) }})
		actions = append(actions, ui.worktreeChoices(p, remote.selectProject)...)
	}
	if len(actions) == 0 {
		actions = append(actions, menuAction{label: "The server has no project yet"})
	}
	showMenu(ui.window, anchor, actions)
}

func (remote *remoteDesktop) selectProject(path string) {
	ui := remote.parent
	if path == ui.cfg.Workspace && ui.current == nil && ui.startFolder().ID == "" {
		return
	}
	ui.cfg.Workspace = path
	ui.current = nil
	ui.startNew()
}

func (remote *remoteDesktop) deleteChat(chat remoteapi.Chat) {
	ui := remote.parent
	subtree := serverSubtree(remote.chats, chat.ID)
	text := fmt.Sprintf("“%s” will be permanently deleted from the server.", chat.Title) + agent.SubtreeNote(len(subtree))
	branches := 0 // the chats given a worktree: theirs go too unless kept
	for _, member := range append([]remoteapi.Chat{chat}, subtree...) {
		if member.Branch != "" {
			branches++
		}
	}
	removeWorktree := branches > 0
	run := func() {
		for _, member := range append([]remoteapi.Chat{chat}, subtree...) {
			if remote.current == member.ID {
				ui.startNew()
			}
			if conv := remote.convs[member.ID]; conv != nil {
				conv.disposePanel()
				delete(remote.convs, member.ID)
			}
			delete(remote.live.cache, member.ID)
		}
		var reply struct {
			Note string `json:"note"`
		}
		remote.act("/api/chats/"+chat.ID+"/delete", map[string]any{"worktree": removeWorktree}, remoteAction{key: "delete:" + chat.ID, reply: &reply, wait: time.Minute, done: func(err error) {
			if err != nil {
				remote.failed("Delete chat", err)
			} else if reply.Note != "" {
				ui.notice("Worktree", reply.Note)
			}
		}})
	}
	if branches == 0 {
		ui.confirm("Delete chat?", text, "Delete", run)
		return
	}
	title, detail := "Also remove its worktree and branch "+chat.Branch,
		"The folder "+worktreeFolder(chat.Workspace)+" goes unless it has uncommitted changes; its branch only if merged."
	if chat.Branch == "" || branches > 1 {
		title = "Also remove the worktrees of its subchats"
		if chat.Branch != "" {
			title = "Also remove its worktree and those of its subchats"
		}
		detail = "Each folder goes unless changed or in use; each branch if merged."
	}
	body := container.New(layout.NewCustomPaddedVBoxLayout(10), note(text),
		card(settingRow(title, detail, newToggle(true, func(on bool) { removeWorktree = on }))))
	var dialog *sheet
	remove := newRow("Delete", nil, stylePrimary, func() { dialog.Hide(); run() })
	remove.danger = true
	dialog = ui.modal("Delete chat?", body, 500, nil, newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }), remove)
}

// serverSubtree are the chats of a server under the chat id, its
// subchats at every level, parents first.
func serverSubtree(chats []remoteapi.Chat, id string) []remoteapi.Chat {
	parents := map[string]string{}
	byID := map[string]remoteapi.Chat{}
	for _, chat := range chats {
		parents[chat.ID], byID[chat.ID] = chat.Parent, chat
	}
	var out []remoteapi.Chat
	for _, sub := range agent.SubchatSubtree(id, parents) {
		out = append(out, byID[sub])
	}
	return out
}

// chatItem is a server item as this window's conversation holds it.
func chatItem(item remoteapi.Item) agent.ChatItem {
	converted := agent.ChatItem{ID: item.ID, Kind: item.Kind, Text: item.Text, Tool: item.Tool, Args: item.Args,
		Diff: item.Diff, Millis: item.Millis, Failed: item.Failed, From: item.From, Until: item.Until, Dismissed: item.Dismissed}
	for _, name := range item.Files {
		converted.Files = append(converted.Files, agent.FileAttachment{Name: name})
	}
	return converted
}

// showItems brings the open chat's conversation to the server's: a growing
// answer or a tool call changes in place, new items are added, and anything
// else (a new version, an edit) draws the chat again.
func (remote *remoteDesktop) showItems(conv *conversation, items []remoteapi.Item) {
	ui := remote.parent
	next := make([]agent.ChatItem, len(items))
	states := map[int]string{}
	versions := map[string]remoteapi.Versions{}
	for i, item := range items {
		next[i] = chatItem(item)
		if item.Versions != nil {
			versions[item.Versions.Anchor] = *item.Versions
		}
		if item.Images > 0 && i < len(conv.Items) && len(conv.Items[i].Images) > 0 && conv.Items[i].ID == item.ID {
			next[i].Images = conv.Items[i].Images // fetched already
		}
		if item.Kind == "tool" {
			states[i] = item.State
		}
	}
	if ui.current != conv { // kept for when it opens: drawn then
		conv.Items, conv.states, conv.versions = next, states, versions
		remote.fetchImages(conv, items)
		return
	}
	remote.fetchImages(conv, items)
	changed := len(next) < len(conv.Items) || !maps.Equal(versions, conv.versions)
	for i := 0; i < len(conv.Items) && i < len(next) && !changed; i++ {
		changed = !remote.updateRow(conv, i, next[i], states[i])
	}
	if changed || len(next)-len(conv.Items) > chatLoadThreshold {
		conv.Items, conv.states, conv.versions = next, states, versions
		ui.reloadChat(conv)
		return
	}
	added := len(next) > len(conv.Items)
	bulk := len(next)-len(conv.Items) > 1
	if bulk {
		ui.building = true
	}
	for i := len(conv.Items); i < len(next); i++ {
		conv.Items = append(conv.Items, next[i])
		conv.states[i] = states[i]
		ui.appendItem(conv, i)
	}
	if bulk {
		ui.building = false
	}
	if added {
		ui.syncCopies()
	}
	ui.relayoutColumn()
}

// updateRow brings the open chat's row i to next as it stands: a growing
// answer or a tool call changes in place. It says whether it could; false
// leaves the row as it was.
func (remote *remoteDesktop) updateRow(conv *conversation, i int, next agent.ChatItem, state string) bool {
	ui := remote.parent
	old := conv.Items[i]
	switch {
	case sameItem(old, next) && conv.states[i] == state:
	case old.Kind == next.Kind && old.ID == next.ID && (old.Kind == "assistant" || old.Kind == "tool"):
		conv.Items[i], conv.states[i] = next, state
		switch view := ui.liveView(conv, i).(type) {
		case *markdownView:
			view.ParseMarkdown(next.Text)
			ui.items.changed(view.box)
		case *toolRow:
			view.update(next, state)
			if view.preview != nil {
				ui.items.changed(view)
				ui.relayoutColumn()
			}
			ui.panel.changed(conv, i)
		}
	default:
		return false
	}
	return true
}

// fetchImages loads attached and generated pictures, which the server
// lists without their data, then shows the chat again with them.
func (remote *remoteDesktop) fetchImages(conv *conversation, items []remoteapi.Item) {
	for index, item := range items {
		remote.fetchImage(conv, index, item)
	}
}

// remoteImagesWanted tells whether the server's pictures of an item are
// fetched: a user's attachments, and a tool's (a read of an image, a
// generated one). The server lists them without their data.
func remoteImagesWanted(item remoteapi.Item) bool {
	return item.Kind == "user" || item.Kind == "tool"
}

// fetchImage loads the pictures of the chat's item at index, if it has
// some not fetched yet.
func (remote *remoteDesktop) fetchImage(conv *conversation, index int, item remoteapi.Item) {
	if !remoteImagesWanted(item) || item.Images == 0 || (index < len(conv.Items) && len(conv.Items[index].Images) > 0) {
		return
	}
	if conv.fetching == nil {
		conv.fetching = map[string]bool{}
	}
	if conv.fetching[item.ID] {
		return
	}
	conv.fetching[item.ID] = true
	chat := conv.serverID
	go func() {
		var parts []core.ImagePart
		for n := 0; n < item.Images; n++ {
			ctx, cancel := context.WithTimeout(remote.ctx, 30*time.Second)
			response, err := remote.client.request(ctx, "GET", fmt.Sprintf("/api/chats/%s/items/%d/images/%d", chat, index, n), nil)
			if err == nil {
				data, readErr := io.ReadAll(io.LimitReader(response.Body, 32<<20))
				response.Body.Close()
				if readErr == nil {
					parts = append(parts, core.ImagePart{Mime: response.Header.Get("Content-Type"), Data: base64.StdEncoding.EncodeToString(data)})
				}
			}
			cancel()
		}
		fyne.Do(func() {
			if len(parts) == 0 || index >= len(conv.Items) || conv.Items[index].ID != item.ID {
				return
			}
			conv.Items[index].Images = parts
			if remote.parent.current == conv {
				remote.parent.refreshItemImages(conv, index)
			}
		})
	}()
}

// showMeta shows whether the open chat works, and what waits for the user.
func (remote *remoteDesktop) showMeta(conv *conversation) {
	ui := remote.parent
	meta := remote.meta
	ui.syncRun()
	ui.showParentLink()
	ui.setContextUsage(meta.Used, meta.Window)
	approvalID := ""
	if meta.Approval != nil {
		approvalID = meta.Approval.ID
	}
	if approvalID != remote.approvalID {
		if remote.approvalSheet != nil {
			remote.approvalSheet.dismiss()
			remote.approvalSheet = nil
		}
		remote.approvalID = approvalID
		if approval := meta.Approval; approval != nil {
			remote.approvalSheet = ui.showApproval(conv, map[string]any{"id": approval.ID, "title": approval.Title, "preview": approval.Preview, "review": approval.Review})
		}
	}
	questionID := ""
	if meta.Question != nil {
		questionID = meta.Question.ID
	}
	if questionID != remote.questionID {
		if remote.questionSheet != nil {
			remote.questionSheet.dismiss()
			remote.questionSheet = nil
		}
		remote.questionID = questionID
		if question := meta.Question; question != nil {
			request := agent.QuestionRequest{ID: question.ID}
			for _, q := range question.Questions {
				asked := agent.Question{ID: q.ID, Header: q.Header, Question: q.Question}
				for _, option := range q.Options {
					asked.Options = append(asked.Options, agent.QuestionOption{Label: option.Label, Description: option.Description})
				}
				request.Questions = append(request.Questions, asked)
			}
			remote.questionSheet = ui.showQuestions(conv, request)
		}
	}
}

// syncRun is ui.syncRun for a server chat: Stop and the activity line while
// the server's agent works.
func (remote *remoteDesktop) syncRun() {
	ui := remote.parent
	if remote.meta.Running {
		// As for this computer's chats: a message can still be sent (it
		// joins the task at its next step), and Steer and Stop show (#545).
		ui.mark.stop()
		ui.send.Show()
		ui.steer.Show()
		ui.stop.Show()
		ui.showActivityLine(true)
		ui.workMark.setState(cmp.Or(remote.meta.Mark, "wait"))
		ui.thinkLabel.SetText(remote.meta.Label)
	} else {
		ui.send.Show()
		ui.steer.Hide()
		ui.stop.Hide()
		ui.showActivityLine(false)
		ui.workMark.setState("brand")
	}
	remote.syncSending()
	ui.syncPresence()
}

// queueAction mutates the open server chat's queue or steer list, updating the
// local mirror immediately and syncing with the server.
func (remote *remoteDesktop) queueAction(action remoteapi.QueueAction) {
	chatID := remote.current
	if chatID == "" {
		return
	}
	waiting := &remote.meta.Queue
	if action.Steer {
		waiting = &remote.meta.Steer
	}
	switch action.Action {
	case "move":
		to := action.Index + action.Delta
		if action.Index >= 0 && to >= 0 && action.Index < len(remote.meta.Queue) && to < len(remote.meta.Queue) {
			remote.meta.Queue[action.Index], remote.meta.Queue[to] = remote.meta.Queue[to], remote.meta.Queue[action.Index]
		}
	case "remove":
		if action.Index >= 0 && action.Index < len(*waiting) {
			*waiting = append((*waiting)[:action.Index], (*waiting)[action.Index+1:]...)
		}
	case "send_now":
		if action.Index >= 0 && action.Index < len(remote.meta.Queue) {
			msg := remote.meta.Queue[action.Index]
			remote.meta.Queue = append(remote.meta.Queue[:action.Index], remote.meta.Queue[action.Index+1:]...)
			if remote.meta.Running {
				remote.meta.Steer = append(remote.meta.Steer, msg)
			}
		}
	case "edit":
		if action.Index >= 0 && action.Index < len(*waiting) {
			text := strings.TrimSpace(action.Text)
			if text == "" {
				*waiting = append((*waiting)[:action.Index], (*waiting)[action.Index+1:]...)
			} else {
				(*waiting)[action.Index] = text
			}
		}
	case "clear":
		remote.meta.Queue, remote.meta.Steer = nil, nil
	}
	remote.parent.renderQueue()
	if remote.client != nil {
		remote.action("/api/chats/"+chatID+"/queue", action)
	}
}

// modelChip is what the composer's chip shows for a server chat's model: its
// name, and its effort after it, as for this computer's chats (#581).
func (remote *remoteDesktop) modelChip(label, effort string) (text, trailing string) {
	text = label
	for _, model := range remote.models {
		if model.Label == label {
			text = model.Name
			for _, entry := range model.Efforts {
				if entry.Value == effort {
					trailing = entry.Label
				}
			}
		}
	}
	if text == "" {
		text = "Model"
	}
	return text, trailing
}

// showModel puts a server chat's model on the composer's chip. The effort is
// the server's: this computer's own never shows here.
func (remote *remoteDesktop) showModel(label, effort string) {
	text, trailing := remote.modelChip(label, effort)
	remote.parent.model.row.text = text
	remote.parent.model.row.SetTrailing(trailing)
}

// modelMenu chooses the chat's model and reasoning among the server's.
// approvalMenu is the approval chip for a server: its mode, for every chat.
func (remote *remoteDesktop) approvalMenu() {
	ui := remote.parent
	modes := []string{"approval", "yolo"}
	if remote.autoMode {
		modes = append(modes, "auto")
	}
	names := map[string]string{"approval": "Approval required", "yolo": "YOLO", "auto": "Auto"}
	var actions []menuAction
	for _, mode := range modes {
		mode := mode
		action := menuAction{label: names[mode], run: func() {
			remote.act("/api/approval-mode", map[string]string{"mode": mode}, remoteAction{key: "approval-mode", control: ui.approvalControl, latest: true, title: "Approval mode"})
		}}
		action.checked = mode == remote.approvalMode
		actions = append(actions, action)
	}
	showMenu(ui.window, ui.approvalControl, actions)
}

// syncTabs keeps the open chat's panel on the server's tabs: its browser
// and terminals, its task list, its changes.
func (remote *remoteDesktop) syncTabs(conv *conversation, tabs []remoteapi.Tab) {
	panel := remote.parent.panel
	if panel.owner != conv {
		return
	}
	present := map[string]bool{"files": true, "commands": true} // the Files and Background tabs are this window's own
	for _, tab := range tabs {
		present[tab.Key] = true
	}
	for key, cancel := range remote.tabCancel {
		if present[key] {
			continue
		}
		// Closed on the server: gone from the panel, without asking the
		// server to close it again.
		cancel()
		delete(remote.tabViews, key)
		delete(remote.tabCancel, key)
		delete(remote.tabActivate, key)
		for i, tab := range panel.tabs {
			if tab.kind == "server:"+key {
				panel.tabs = append(panel.tabs[:i], panel.tabs[i+1:]...)
				if panel.active >= len(panel.tabs) || panel.active > i {
					panel.active--
				}
				panel.render()
				break
			}
		}
	}
	for _, tab := range tabs {
		if strings.HasPrefix(tab.Key, "tool-") || remote.hiddenTabs[tab.Key] {
			continue
		}
		if _, exists := remote.tabViews[tab.Key]; exists {
			continue
		}
		content, cancel, activate := remote.panelContent(tab)
		show := remote.asked[tab.Kind] || remote.asked[tab.Key]
		delete(remote.asked, tab.Kind)
		delete(remote.asked, tab.Key)
		remote.addPanelTab(tab.Key, tab.Title, tab.Kind, content, cancel, activate, show)
	}
	remote.renderTasks()
}

// addPanelTab puts a server tab in the panel; closing it closes it on the
// server too (a browser or a terminal), or hides it (the others).
func (remote *remoteDesktop) addPanelTab(key, title, kind string, content fyne.CanvasObject, cancel context.CancelFunc, activate func(bool), show bool) {
	panel := remote.parent.panel
	remote.tabViews[key], remote.tabCancel[key], remote.tabActivate[key] = content, cancel, activate
	icons := map[string]fyne.Resource{"browser": iconBrowser, "terminal": toolGlyph("shell"), "todo": iconCheck, "commands": toolGlyph("shell"), "changes": toolGlyph("edit_file"), "files": iconFolder}
	chat := remote.current
	panel.tabs = append(panel.tabs, panelTab{kind: "server:" + key, title: title, icon: icons[kind], content: content, cancel: func() {
		cancel()
		delete(remote.tabViews, key)
		delete(remote.tabCancel, key)
		delete(remote.tabActivate, key)
		if remote.ctx.Err() != nil || remote.current != chat {
			return
		}
		remote.hiddenTabs[key] = true
		if strings.HasPrefix(key, "browser-") || strings.HasPrefix(key, "terminal-") {
			remote.action("/api/chats/"+chat+"/panel", map[string]string{"action": "close", "key": key})
		}
	}})
	if !show {
		panel.renderStrip()
		return
	}
	panel.choose(len(panel.tabs) - 1)
	panel.unfold()
}

// activateTabs tells the server tabs which one is in view (a browser
// streams its screen only while seen).
func (remote *remoteDesktop) activateTabs() {
	panel := remote.parent.panel
	for key, activate := range remote.tabActivate {
		activate(panel.shown > 0 && panel.active >= 0 && panel.active < len(panel.tabs) && panel.tabs[panel.active].kind == "server:"+key)
	}
}

func (remote *remoteDesktop) editHooks() {
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
		defer cancel()
		var reply struct{ Content string }
		err := remote.client.json(ctx, "GET", "/api/hooks", nil, &reply)
		fyne.Do(func() {
			if err != nil {
				remote.status.SetText("Hooks: " + err.Error())
				return
			}
			editor := widget.NewMultiLineEntry()
			editor.TextStyle = fyne.TextStyle{Monospace: true}
			editor.Wrapping = fyne.TextWrapOff
			editor.SetText(reply.Content)
			problem := note("")
			scroll := container.NewScroll(editor)
			scroll.SetMinSize(fyne.NewSize(560, 360))
			var dialog *sheet
			cancelButton := newRow("Cancel", nil, styleOutline, func() { dialog.Hide() })
			save := newRow("Save", nil, stylePrimary, nil)
			save.onTap = func() {
				save.Disable()
				content := editor.Text
				go func() {
					ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
					defer cancel()
					err := remote.client.json(ctx, "POST", "/api/hooks", map[string]string{"content": content}, nil)
					fyne.Do(func() {
						save.Enable()
						if err != nil {
							problem.SetText(err.Error())
							return
						}
						dialog.Hide()
					})
				}()
			}
			buttons := container.NewHBox(layout.NewSpacer(), cancelButton, save)
			body := container.NewBorder(note("The server's commands around its tools, prompts and stops."), container.NewVBox(problem, buttons), nil, nil, scroll)
			dialog = newSheet(remote.window.Canvas(), body, 640)
			dialog.Show()
		})
	}()
}

func (remote *remoteDesktop) openBackground() {
	panel := remote.parent.panel
	for i, tab := range panel.tabs {
		if tab.kind == "server:commands" {
			panel.choose(i)
			panel.unfold()
			remote.renderBackground()
			return
		}
	}
	remote.bgBox = container.NewVBox()
	remote.bgSignature = ""
	scroll := newKineticVScroll(padded(16, 18, 18, 18, remote.bgBox))
	remote.addPanelTab("commands", "Background", "commands", scroll, func() {
		remote.bgBox = nil
		remote.bgSignature = ""
	}, func(bool) {}, true)
	remote.renderBackground()
}

func (remote *remoteDesktop) renderBackground() {
	if remote.tabViews["commands"] == nil || remote.bgBox == nil {
		return
	}
	signature, _ := json.Marshal(remote.meta.Tasks)
	if string(signature) == remote.bgSignature {
		return
	}
	remote.bgSignature = string(signature)
	remote.bgBox.RemoveAll()
	if len(remote.meta.Tasks) == 0 {
		remote.bgBox.Add(note("No background commands in this chat. The agent runs one with run_in_background: a server, a watcher, a long build."))
		remote.bgBox.Refresh()
		return
	}
	title := textLine("Background commands", 16, colText)
	title.TextStyle = fyne.TextStyle{Bold: true}
	remote.bgBox.Add(padded(0, 10, 0, 0, title))
	for i := len(remote.meta.Tasks) - 1; i >= 0; i-- {
		task := remote.meta.Tasks[i]
		state := "Running since " + task.Started.Format("15:04")
		switch {
		case task.Running:
		case task.Stopped:
			state = "Stopped"
		case task.ExitCode == 0:
			state = "Done in " + task.Ended.Sub(task.Started).Round(time.Second).String()
		default:
			state = fmt.Sprintf("Failed with code %d", task.ExitCode)
		}
		var stop fyne.CanvasObject = layout.NewSpacer()
		if task.Running {
			path := "/api/chats/" + remote.meta.Chat + "/tasks/" + task.ID + "/stop"
			stop = newRow("Stop", iconStop, styleChip, func() { remote.action(path, map[string]any{}) })
		}
		command := backgroundCommand(task.Command, remote.openCommands, task.ID, func() {
			remote.bgSignature = ""
			remote.renderBackground()
		})
		remote.bgBox.Add(container.NewBorder(nil, nil, nil, stop, container.NewVBox(command, textLine(state, 11.5, colMuted))))
	}
	remote.bgBox.Refresh()
}

func (remote *remoteDesktop) renderTasks() {
	remote.renderBackground()
	if remote.tabViews["todo"] == nil || remote.todoTasks == nil {
		return
	}
	signature, _ := json.Marshal([]any{remote.meta.Todo, remote.meta.Tasks, remote.meta.Subchats, remote.meta.Goal})
	if string(signature) != remote.todoSignature {
		remote.todoSignature = string(signature)
		remote.todoTasks.RemoveAll()
		for _, mark := range remote.todoMarks {
			mark.stop()
		}
		remote.todoTimes = map[string]*canvas.Text{}
		tasks := remote.todoTasks
		live := func() bool { return remote.meta.Running && remote.todoTasks == tasks && remote.tabViews["todo"] != nil }
		// Drawn as this computer's chats draw theirs (#542), the goal first:
		// its controls send the /goal command they name (goal.go).
		chatID := remote.meta.Chat
		remote.goalClock = drawGoalCard(remote.todoTasks, remote.meta.Goal.AgentGoal(), func(command string) {
			remote.action("/api/send", map[string]any{"chat": chatID, "text": command})
		})
		remote.todoMarks = drawTaskList(remote.todoTasks, remote.todoItems(), live, remote.todoTimes)
		// The server's background commands, newest first, each with its own Stop.
		if len(remote.meta.Tasks) > 0 {
			remote.todoTasks.Add(sectionTitle("Background"))
		}
		for i := len(remote.meta.Tasks) - 1; i >= 0; i-- {
			task := remote.meta.Tasks[i]
			state := "Running since " + task.Started.Format("15:04")
			switch {
			case task.Running:
			case task.Stopped:
				state = "Stopped"
			case task.ExitCode == 0:
				state = "Done in " + task.Ended.Sub(task.Started).Round(time.Second).String()
			default:
				state = fmt.Sprintf("Failed with code %d", task.ExitCode)
			}
			var stop fyne.CanvasObject = layout.NewSpacer()
			if task.Running {
				path := "/api/chats/" + remote.meta.Chat + "/tasks/" + task.ID + "/stop"
				stop = newRow("Stop", iconStop, styleChip, func() { remote.action(path, map[string]any{}) })
			}
			command := backgroundCommand(task.Command, remote.openCommands, task.ID, func() {
				remote.todoSignature = "" // drawn again with the command open or closed
				remote.renderTasks()
			})
			remote.todoTasks.Add(container.NewBorder(nil, nil, nil, stop, container.NewVBox(command, textLine(state, 11.5, colMuted))))
		}
		remote.addSubchats()
	}
	now := time.Now()
	tickGoalClock(remote.goalClock, remote.meta.Goal.AgentGoal())
	for _, item := range remote.todoItems() {
		if clock := remote.todoTimes[item.ID]; clock != nil {
			if value := taskElapsed(item, now); value != clock.Text {
				clock.Text = value
				clock.Refresh()
			}
		}
	}
	remote.refreshTodoFooter()
}

// todoItems is the server's task list as this computer's chats hold theirs.
func (remote *remoteDesktop) todoItems() []agent.TodoItem {
	items := make([]agent.TodoItem, 0, len(remote.meta.Todo))
	for _, task := range remote.meta.Todo {
		item := agent.TodoItem{ID: task.ID, Text: task.Text, Status: task.Status}
		if task.Started > 0 {
			value := time.UnixMilli(task.Started)
			item.StartedAt = &value
		}
		if task.Completed > 0 {
			value := time.UnixMilli(task.Completed)
			item.CompletedAt = &value
		}
		items = append(items, item)
	}
	return items
}

// refreshTodoFooter draws the server's context breakdown above its
// compaction lines; the MCP tools' list is asked when it is opened.
func (remote *remoteDesktop) refreshTodoFooter() {
	if remote.todoFooter == nil {
		return
	}
	usage := remote.meta.ContextUsage
	spent := remote.meta.Spent.Text()
	key := remote.meta.ContextStatus + spent + fmt.Sprintf("%v", *remote.todoUsage)
	if usage != nil {
		key += fmt.Sprintf("%v", *usage)
	}
	if key == remote.todoFooterKey {
		return
	}
	remote.todoFooterKey = key
	lines := strings.Split(remote.meta.ContextStatus, "\n")
	remote.todoFooter.Objects = nil
	if usage != nil {
		chat, state := remote.current, remote.todoUsage
		tools := func() {
			go func() {
				var full agent.ContextUsage
				if remote.client.json(remote.ctx, "GET", "/api/chats/"+chat+"/context", nil, &full) == nil {
					fyne.Do(func() {
						state.tools = full.MCPTools
						remote.refreshTodoFooter()
					})
				}
			}()
		}
		remote.todoFooter.Add(contextUsageView(usage, state, tools, remote.refreshTodoFooter))
		lines = lines[1:]
	}
	for _, line := range lines {
		if line != "" {
			remote.todoFooter.Add(plainFlow(line, 12, colMuted))
		}
	}
	if spent != "" {
		remote.todoFooter.Add(plainFlow(spent, 12, colMuted))
	}
	remote.todoFooter.Refresh()
}
