// SPDX-License-Identifier: MPL-2.0

package ui

// Phone remote: 1loop serves its chats on the local network so the 1loop
// Android app can follow them and drive them. Everything a phone does goes
// through the same functions as the window, so it shows on the computer.
//
// Discovery: the phone broadcasts "1loop?" on UDP remoteDiscoveryPort and
// every 1loop on the network answers with its name, HTTPS port and
// certificate fingerprint (a hint only: anyone can answer a broadcast).
//
// Transport: HTTPS with this computer's own certificate (remote/server.crt in
// the config folder), which phones pin by its SHA-256 fingerprint.
//
// Pairing (remoteapi.PairingBook): the user opens a QR code on the computer
// (Settings → Remote), which gives the phone the address, the
// fingerprint and a secret; or a phone asks and the user types the six
// digits the computer shows, after checking the fingerprint's start shown
// on both. The phone then gets a token; only its hash is kept. Every other
// request carries the token in its Authorization header: the agent runs
// commands on this computer, so nobody on the network may drive it without
// the user's consent.
//
// API (JSON over HTTPS):
//   GET  /api/info                      name and version, no token needed
//   POST /api/pair       {device}       → {pairing}   (the code shows on screen)
//   POST /api/pair/confirm {pairing,code,device} → {token}
//   GET  /api/state                     projects, chats, settings
//   GET  /api/chats/{id}                one chat with its items
//   GET  /api/events                    server-sent events (remoteapi.Events)
//   POST /api/send       {chat,text,mode,workspace,folder}  mode: send, queue or steer; folder: the chat folder of a new chat
//   POST /api/stop       {chat}
//   POST /api/next-step/dismiss {chat,index}     closes a next-step card, nothing sent (#869)
//   POST /api/approve    {id,allow,note,files,denied}
//   GET  /api/review?id=                      the files of an edit waiting for approval
//   POST /api/answer     {id,answers}         answers to the model's questions
//   POST /api/model      {chat,label,effort}    model and reasoning effort
//   GET  /api/limits                    every account's usage windows
//   POST /api/approval-mode {mode}              "approval" or "yolo"
//   /api/chats/{id}/panel…                      the chat's side panel (phone_panel.go)
//   GET  /api/devices, POST /api/devices/{id}/revoke, /api/projects/env,
//   /api/projects/memory, POST /api/naming-model    as on a server (phone_parity.go)
//
// The HTTP layer (info, pairing, the token check, events, limits and
// headers) is remoteapi's, shared with a headless server; the routes both
// serve are remoteapi.PhoneRoutes, the server's own remoteapi.ServerOnlyRoutes.

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/skip2/go-qrcode"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/extensions"
	"1loop/internal/gitforge"
	"1loop/internal/githubconnector"
	"1loop/internal/gitrepo"
	"1loop/internal/platform"
	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
	"1loop/internal/usage"
)

const (
	remoteDiscoveryPort = 47100
	remoteHTTPPort      = 47101
	remoteProtocol      = 2 // 2: HTTPS with a pinned certificate
)

// remoteServer is the desktop's remoteapi.Engine: the shared HTTP layer
// (remoteapi.NewMux) serves its routes.
type remoteServer struct {
	ui          *desktopUI
	name        string
	port        int
	http        *http.Server
	udp         *net.UDPConn
	hub         *remoteapi.Events        // the phones' event and browser streams
	panelHomes  map[string]*conversation // project panels before the first prompt; not persisted
	fingerprint string

	book      remoteapi.PairingBook // the pending pairing, its own lock
	pairSheet *sheet                // its sheet (UI thread only)

	// Changes waiting for the next flush (UI thread only).
	dirty     map[*conversation]map[int]bool
	meta      map[*conversation]bool
	chatsDirt bool
	settings  bool
	flushing  bool
}

// ensureRemote creates the in-process API and event hub without opening a
// network port, so local IPC (#598) and the phone remote share one hub and
// one set of routes even when the LAN phone remote is off.
func (ui *desktopUI) ensureRemote() *remoteServer {
	if ui.remote != nil {
		return ui.remote
	}
	host, _ := os.Hostname()
	ui.remote = &remoteServer{
		ui:    ui,
		name:  host,
		hub:   remoteapi.NewEvents(ui.ctx),
		dirty: map[*conversation]map[int]bool{},
		meta:  map[*conversation]bool{},
	}
	return ui.remote
}

// listening reports whether the LAN phone remote HTTPS server is active.
func (server *remoteServer) listening() bool {
	return server != nil && server.http != nil
}

// startRemote opens the LAN phone remote server; when the port is taken
// (another 1loop), it picks any free port and still answers discovery when it
// can.
func (ui *desktopUI) startRemote() {
	if !ui.remoteEnabled {
		return
	}
	server := ui.ensureRemote()
	if server.listening() {
		return
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return // no private folder for the certificate: the window works without its remote
	}
	certificate, err := remoteapi.Certificate(filepath.Join(config, "1loop", "remote"), "", "")
	if err != nil {
		platform.Devf("remote", "certificate: %v", err)
		return
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", remoteHTTPPort))
	if err != nil {
		ln, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		return // no network: the window works without its remote
	}
	server.port = ln.Addr().(*net.TCPAddr).Port
	server.fingerprint = remoteapi.Fingerprint(certificate)
	ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
	mux := remoteapi.NewMux(server, true)
	if hook := server.loopyHook(); hook != nil {
		mux.HandleFunc("POST /api/loopy/hook/{token}", hook) // the token is the key
	}
	server.http = remoteapi.NewServer(remoteapi.Harden(mux)) // the limits and headers a headless server has (#518)
	go server.http.Serve(ln)
	if udp, err := net.ListenUDP("udp4", &net.UDPAddr{Port: remoteDiscoveryPort}); err == nil {
		server.udp = udp
		go server.answerDiscovery()
	}
}

// Routes are the remote's routes behind a paired phone's token
// (remoteapi.Engine); NewMux adds /api/info, pairing and /api/events.
func (server *remoteServer) Routes() map[string]http.HandlerFunc {
	ui := server.ui
	routes := map[string]http.HandlerFunc{}
	routes["GET /api/state"] = server.state
	routes["GET /api/chats/{id}"] = server.chat
	routes["GET /api/chats/{id}/context"] = server.chatContext
	routes["GET /api/chats/{id}/compactions"] = server.compactions
	routes["GET /api/mentions"] = server.mentions
	routes["POST /api/chats/{id}/delete"] = server.deleteChat
	routes["POST /api/chats/{id}/rename"] = server.renameChat
	routes["POST /api/chats/{id}/tasks/{task}/stop"] = server.stopTask
	routes["POST /api/browser/clear"] = server.clearBrowser
	for path, handler := range extensions.Handlers(func() {
		server.broadcast("extensions", map[string]bool{"changed": true})
		server.onUI(server.ui.extensionsChanged)
	}) {
		routes[path] = handler
	}
	for path, handler := range server.loopyHandlers() { // this computer's Loopy
		routes[path] = handler
	}
	for path, handler := range githubconnector.Handlers() {
		routes[path] = handler
	}
	for path, handler := range gitforge.Handlers() {
		routes[path] = handler
	}
	for path, handler := range gitrepo.Handlers(phoneGitTarget{server}, githubconnector.Default.Authorizations) {
		routes[path] = handler
	}
	// The Usage screen: this computer's ledger, as a server serves its own.
	names := func(group, key string) (name string) {
		server.onUI(func() { name = server.ui.usageNames(group, key) })
		return name
	}
	disabled := func(connection string) (off bool) {
		server.onUI(func() { off = server.ui.accountDisabled(connection) })
		return off
	}
	for path, handler := range usage.Handlers(ui.usage, ui.prices, names, disabled, func() { server.onUI(ui.usageChanged) }) {
		if path == "GET /api/usage" {
			serve := handler
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("chat") == "" {
					server.ui.noteAllLimits(r.Context())
				}
				serve(w, r)
			}
		}
		routes[path] = handler
	}
	routes["GET /api/hooks"] = remoteapi.GetHooks
	routes["POST /api/hooks"] = remoteapi.SaveHooks
	routes["GET /api/chats/{id}/items/{index}/images/{n}"] = server.itemImage
	routes["POST /api/chats/{id}/message"] = server.editMessage
	routes["POST /api/chats/{id}/version"] = server.selectVersion
	routes["POST /api/chats/{id}/queue"] = server.editQueue
	routes["POST /api/attachments"] = server.uploadAttachment
	syncEngine := server.ui.syncEngine()
	syncManifest, syncExport, syncImport := syncEngine.Routes()
	routes[projectsync.TransferRoute] = syncEngine.ServeTransfer
	routes["POST /api/chats/{id}/continue"] = server.continueChat
	routes["GET /api/sync/base"] = syncEngine.BaseRoute
	routes["POST /api/sync/base"] = syncEngine.BaseRoute
	routes["GET /api/sync/manifest"] = syncManifest
	routes["POST /api/sync/export"] = syncExport
	routes["POST /api/sync/import"] = syncImport
	routes["GET /api/projects/memory"] = server.projectFiles(remoteapi.ProjectMemory)
	routes["POST /api/projects/memory"] = server.projectFiles(remoteapi.SaveProjectMemory)
	routes["GET /api/projects/env"] = server.readProjectEnv
	routes["POST /api/projects/env"] = server.saveProjectEnv
	routes["GET /api/projects/model"] = server.readProjectModel
	routes["POST /api/projects/model"] = server.saveProjectModel
	routes["POST /api/naming-model"] = server.setNamingModel
	routes["GET /api/devices"] = server.pairedDevices
	routes["POST /api/devices/{id}/revoke"] = server.revokePairedDevice
	routes["GET /api/files"] = server.projectFiles(remoteapi.ListFiles)
	routes["GET /api/files/content"] = server.projectFiles(remoteapi.FileContent)
	routes["GET /api/files/download"] = server.projectFiles(remoteapi.DownloadFile)
	routes["POST /api/files/upload"] = server.projectFiles(remoteapi.UploadFile)
	routes["POST /api/send"] = server.send
	routes["POST /api/sidebar"] = server.changeSidebar
	routes["POST /api/stop"] = server.stop
	routes["POST /api/next-step/dismiss"] = server.dismissNextStep
	routes["POST /api/approve"] = server.approve
	routes["GET /api/review"] = server.review
	routes["GET /api/search"] = server.searchChats
	routes["POST /api/answer"] = server.answer
	routes["POST /api/preferences"] = server.setPreferences
	routes["POST /api/memory"] = server.setMemory
	routes["POST /api/wrap-up"] = server.setWrapUp
	routes["POST /api/dynamic-compaction"] = server.setDynamicCompaction
	routes["GET /api/projects"] = server.projectFolders
	routes["POST /api/projects"] = server.addProject
	routes["POST /api/projects/{action}"] = server.changeProject
	routes["POST /api/model"] = server.setModel
	routes["POST /api/auto-resume"] = server.setAutoResume
	routes["POST /api/model/compaction"] = server.setModelCompaction
	routes["POST /api/model/defaults"] = server.setDefaultModels
	routes["GET /api/limits"] = server.limits
	routes["POST /api/approval-mode"] = server.setApprovalMode
	routes["POST /api/chats/{id}/panel"] = server.editPanel
	routes["GET /api/chats/{id}/panel"] = server.panelTabs
	routes["GET /api/chats/{id}/panel/{key}"] = server.panelTab
	routes["GET /api/chats/{id}/panel/{key}/screen"] = server.panelScreen
	routes["GET /api/chats/{id}/panel/{key}/stream"] = server.panelStream
	routes["POST /api/chats/{id}/panel/{key}/input"] = server.panelInput
	return routes
}

func (server *remoteServer) stopLAN() {
	if server == nil {
		return
	}
	if server.http != nil {
		server.http.Close()
		server.http = nil
	}
	if server.udp != nil {
		server.udp.Close()
		server.udp = nil
	}
	server.port = 0
	server.fingerprint = ""
}

func (server *remoteServer) close() {
	if server == nil {
		return
	}
	for _, home := range server.panelHomes {
		home.disposePanel()
	}
	server.stopLAN()
}

// answerDiscovery replies to every "1loop?" broadcast with where to connect.
func (server *remoteServer) answerDiscovery() {
	buf := make([]byte, 512)
	for {
		n, from, err := server.udp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if strings.TrimSpace(string(buf[:n])) != "1loop?" {
			continue
		}
		reply, _ := json.Marshal(map[string]any{"service": "1loop", "name": server.name, "port": server.port, "protocol": remoteProtocol, "scheme": "https", "fingerprint": server.fingerprint})
		server.udp.WriteToUDP(reply, from)
	}
}

// ---------------------------------------------------------------------------
// HTTP helpers

// Allows tells whether a token's hash is a paired phone's
// (remoteapi.Engine), without a UI hop (#518).
func (server *remoteServer) Allows(hash string) bool {
	return server.ui.tokens.Allows(hash)
}

// Events are GET /api/events (remoteapi.Engine).
func (server *remoteServer) Events() *remoteapi.Events { return server.hub }

// onUI runs f on the window's thread, where all chat state lives.
func (server *remoteServer) onUI(f func()) {
	if server.ui.ctx.Err() == nil {
		fyne.DoAndWait(f)
	}
}

// ---------------------------------------------------------------------------
// Pairing

// Info is GET /api/info (remoteapi.Engine).
func (server *remoteServer) Info() map[string]any {
	return map[string]any{"service": "1loop", "name": server.name, "protocol": remoteProtocol}
}

// RequestPairing is POST /api/pair (remoteapi.Engine): the computer shows
// the code the phone must type.
func (server *remoteServer) RequestPairing(req *http.Request, args remoteapi.PairRequest) (map[string]any, error) {
	pending, err := server.book.Request(args.Device, remoteapi.ClientAddress(req))
	if err != nil {
		return nil, err
	}
	server.onUI(func() { server.showPairSheet(server.ui.showPairing(pending, server.fingerprint)) })
	return map[string]any{"pairing": pending.ID}, nil
}

// showPairSheet replaces the sheet of an earlier pairing.
func (server *remoteServer) showPairSheet(next *sheet) {
	if server.pairSheet != nil {
		server.pairSheet.Hide()
	}
	server.pairSheet = next
}

// ConfirmPairing is POST /api/pair/confirm (remoteapi.Engine): the right
// code gives the phone its token.
func (server *remoteServer) ConfirmPairing(_ *http.Request, body remoteapi.PairConfirm) (map[string]any, error) {
	var token string
	paired, err := server.book.Confirm(body.Pairing, body.Code, body.Device)
	server.onUI(func() {
		if server.book.Pending() == 0 {
			server.showPairSheet(nil)
		}
		if errors.Is(err, remoteapi.ErrPairingLocked) {
			server.ui.notice("Phone pairing paused", "Too many wrong codes. To pair a phone, use Settings → Remote.")
		}
		if err != nil {
			return
		}
		token = core.Identifier()
		server.ui.setDevices(append(server.ui.devices, remoteapi.PairedDevice{Name: paired.Device, TokenHash: remoteapi.TokenHash(token), Added: time.Now()}))
		server.ui.save()
		if server.ui.prefs.on("Remote") {
			server.ui.prefs.show("Remote")
		}
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": token, "name": server.name}, nil
}

// disconnectAll closes every phone's streams: a forgotten phone's requests
// fail from now on, the others reconnect with their token.
func (server *remoteServer) disconnectAll() {
	server.hub.Disconnect()
}

// fingerprintCheck is the start of the certificate fingerprint, shown on the
// computer and on the phone so the user can tell they talk to each other.
func fingerprintCheck(fingerprint string) string {
	short := strings.ToUpper(fingerprint[:min(16, len(fingerprint))])
	var groups []string
	for len(short) > 4 {
		groups, short = append(groups, short[:4]), short[4:]
	}
	return strings.Join(append(groups, short), " ")
}

// showPairing shows the code a phone must type.
func (ui *desktopUI) showPairing(pending remoteapi.Pairing, fingerprint string) *sheet {
	code := textLine(pending.Code[:3]+" "+pending.Code[3:], 40, colAmber)
	code.TextStyle = fyne.TextStyle{Monospace: true, Bold: true}
	intro := widget.NewLabel("“" + pending.Device + "” wants to control 1loop. Type its code in the app to allow it.")
	intro.Wrapping = fyne.TextWrapWord
	check := note("The phone must show the same check: " + fingerprintCheck(fingerprint))
	hint := note("A paired phone can send messages and approve. Remove it in Settings.")
	body := container.NewVBox(intro, spacer(0, 6), container.NewCenter(code), spacer(0, 6), check, hint)
	server := ui.remote
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	dialog = ui.modal("Pair a phone", body, 460, func() { server.book.Cancel(pending.ID) }, cancel)
	return dialog
}

// showPairingQR is the user pairing a phone from the computer: a QR code with
// this computer's addresses, its fingerprint and a one-time secret.
func (ui *desktopUI) showPairingQR() {
	server := ui.remote
	if !server.listening() {
		return
	}
	pending, err := server.book.Offer()
	if err != nil {
		ui.notice("Pair a phone", err.Error())
		return
	}
	link := url.URL{Scheme: "oneloop", Host: "pair", RawQuery: url.Values{
		"v": {"1"}, "n": {server.name}, "p": {fmt.Sprint(server.port)}, "f": {server.fingerprint},
		"i": {pending.ID}, "s": {pending.Code}, "h": {strings.Join(localAddresses(), ",")},
	}.Encode()}
	png, err := qrcode.Encode(link.String(), qrcode.Medium, 512)
	if err != nil {
		ui.notice("Pair a phone", err.Error())
		return
	}
	picture, _, err := image.Decode(bytes.NewReader(png))
	if err != nil {
		ui.notice("Pair a phone", err.Error())
		return
	}
	view := canvas.NewImageFromImage(picture)
	view.FillMode = canvas.ImageFillContain
	view.ScaleMode = canvas.ImageScalePixels
	view.SetMinSize(fyne.NewSize(240, 240))
	intro := widget.NewLabel("In the phone app: Remote desktop, Scan QR code. Works once.")
	intro.Wrapping = fyne.TextWrapWord
	hint := note("No camera? Pick this computer and type the six digits shown.")
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	dialog = ui.modal("Pair a phone", container.NewVBox(intro, spacer(0, 6), container.NewCenter(view), spacer(0, 6), hint), 460,
		func() { server.book.Cancel(pending.ID) }, cancel)
	server.showPairSheet(dialog)
}

// localAddresses are where a phone may reach this computer, for it to try
// in turn: first the address of the default route, then the other real
// networks; container and VM bridges are left out.
func localAddresses() []string {
	var out []string
	add := func(ip net.IP) {
		if ip4 := ip.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && !slices.Contains(out, ip4.String()) && len(out) < 4 {
			out = append(out, ip4.String())
		}
	}
	// No packet is sent: connecting a UDP socket only picks the route.
	if probe, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		add(probe.LocalAddr().(*net.UDPAddr).IP)
		probe.Close()
	}
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		virtual := false
		for _, prefix := range []string{"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "cni", "podman", "lxc", "lxd"} {
			virtual = virtual || strings.HasPrefix(iface.Name, prefix)
		}
		if virtual || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			if ip, ok := address.(*net.IPNet); ok {
				add(ip.IP)
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// State as the phone sees it

func (ui *desktopUI) chatByID(id string) *conversation {
	for _, chat := range ui.chats {
		if chat.ID == id {
			return chat
		}
	}
	return nil
}

// phoneChats are the chats the phone sees: this computer's. Those of SSH
// machines stay in the window.
// searchChats is GET /api/search?q= (#700): the chats the phone lists, by
// their title or their messages.
func (server *remoteServer) searchChats(writer http.ResponseWriter, req *http.Request) {
	var entries []remoteapi.SearchEntry
	server.onUI(func() {
		for _, chat := range server.ui.chats {
			if chat.Config.MachineID == "" {
				entries = append(entries, remoteapi.NewSearchEntry(chat.ID, chat.Title, remoteapi.ChatTexts(chat.Items)))
			}
		}
	})
	remoteapi.SearchChats(writer, req, entries)
}

func phoneChats(all []*conversation) []remoteapi.Chat {
	chats := []remoteapi.Chat{}
	for _, chat := range all {
		if chat.Config.MachineID == "" {
			chats = append(chats, chatSummary(chat))
		}
	}
	return chats
}

// phoneSidebar is the order of the desktop's own projects and chats, the
// ones the phone lists: a server's or an SSH machine's keys stay here (#699).
func (ui *desktopUI) phoneSidebar() remoteapi.SidebarOrder {
	own := func(key string) bool {
		if id, ok := strings.CutPrefix(key, "chat:"); ok {
			return !strings.Contains(id, ":")
		}
		project, ok := strings.CutPrefix(key, "project:")
		return ok && !strings.Contains(project, "|")
	}
	order := remoteapi.SidebarOrder{Pinned: []string{}, Rank: map[string]int64{}, ChatFolders: ui.chatFolders.Clone()}
	order.Folders = slices.DeleteFunc(order.Folders, func(folder remoteapi.ChatFolder) bool { return !own(folder.Project) })
	maps.DeleteFunc(order.Filed, func(_, id string) bool {
		return !slices.ContainsFunc(order.Folders, func(folder remoteapi.ChatFolder) bool { return folder.ID == id })
	})
	maps.DeleteFunc(order.Sorts, func(project, _ string) bool { return !own(project) })
	for _, key := range ui.pinned {
		if own(key) {
			order.Pinned = append(order.Pinned, key)
		}
	}
	for key, rank := range ui.sideRank {
		if own(key) {
			order.Rank[key] = rank
		}
	}
	return order
}

// changeSidebar is POST /api/sidebar: the phone pins or moves one of the
// desktop's own projects or chats, as the sidebar's menu does (#699).
func (server *remoteServer) changeSidebar(writer http.ResponseWriter, req *http.Request) {
	var change remoteapi.SidebarChange
	if core.ReadJSON(req, &change) != nil {
		core.Fail(writer, 400, "Invalid request")
		return
	}
	var err error
	var out remoteapi.SidebarOrder
	server.onUI(func() {
		ui := server.ui
		order := remoteapi.SidebarOrder{Pinned: ui.pinned, Rank: ui.sideRank, ChatFolders: ui.chatFolders}
		if err = order.Apply(change, time.Now().UnixNano()); err != nil {
			return
		}
		ui.pinned, ui.sideRank, ui.chatFolders = order.Pinned, order.Rank, order.ChatFolders
		ui.save()
		ui.startFolderChanged()
		ui.renderChats()
		server.chatsChanged()
		out = ui.phoneSidebar()
	})
	if err != nil {
		core.Fail(writer, 400, err.Error())
		return
	}
	core.WriteJSON(writer, 200, map[string]any{"sidebar": out})
}

func chatSummary(chat *conversation) remoteapi.Chat {
	status, blocked := agent.WrapUpStatus(chat.Items)
	summary := remoteapi.Chat{ID: chat.ID, Title: chat.Title, Workspace: chat.Config.Workspace, Scratch: chat.Config.InScratch(), Running: chat.run != nil, Items: len(chat.Items), Status: status, Blocked: blocked, Away: awayForPhone(chat.Away), Twin: awayForPhone(chat.Twin)}
	if chat.Subchat != nil {
		summary.Parent, summary.Ended = chat.Subchat.Parent, chat.Subchat.Ended
	}
	return summary
}

func itemForPhone(chat *conversation, index int) remoteapi.Item {
	if chat.Items[index].ID == "" { // the whole chat: per item, a page cost its square
		chat.identifyMessages()
	}
	versions := chat.branching()
	item := chat.Items[index]
	out := remoteapi.Item{ID: item.ID, Versions: remoteapi.ItemVersions(&versions, index), Kind: item.Kind, Text: agent.ToolText(item), Images: agent.ToolImageCount(item), Files: remoteapi.FileNames(item.Files), From: item.From, Until: item.Until, Dismissed: item.Dismissed}
	if item.Kind != "tool" {
		return out
	}
	state := runState(chat, index)
	verb, target, mono := agent.DescribeTool(item, state != "done")
	out.Tool, out.Verb, out.Target, out.Mono, out.State = item.Tool, verb, target, mono, state
	out.Args, out.Diff, out.Millis, out.Failed = item.Args, item.Diff, item.Millis, item.Failed
	out.Questions, _ = agent.AskedQuestions(item)
	switch {
	case state == "pending":
		out.Meta, out.Tone = "Awaiting approval", "amber"
	case state == "running":
	case item.Failed == stoppedCall:
		out.Meta, out.Tone = "Stopped", "muted"
	case item.Failed != "":
		out.Meta, out.Tone = shortError(item.Failed), "danger"
	case item.Diff != "": // edit_file and apply_patch
		added, removed := diffStat(item.Diff)
		out.Meta, out.Tone = fmt.Sprintf("+%d −%d", added, removed), "added"
	case item.Tool == "shell" && item.Millis > 0:
		out.Meta, out.Tone = elapsed(item.Millis), "muted"
	}
	return out
}

func (ui *desktopUI) metaForPhone(chat *conversation) remoteapi.Meta {
	remoteMetaValue := remoteapi.Meta{Chat: chat.ID, Title: chat.Title, Running: chat.run != nil, Items: len(chat.Items), Queue: []string{}, Steer: []string{}, Away: awayForPhone(chat.Away), Twin: awayForPhone(chat.Twin)}
	if twin := remoteMetaValue.Twin; twin != nil {
		twin.Peer = chat.Twin.Peer(ui.syncEngine())
	}
	for _, message := range chat.queue {
		remoteMetaValue.Queue = append(remoteMetaValue.Queue, message.Typed())
	}
	for _, messageValue := range chat.steer {
		remoteMetaValue.Steer = append(remoteMetaValue.Steer, messageValue.Typed())
	}
	remoteMetaValue.Model, remoteMetaValue.Effort, remoteMetaValue.Tier = ui.choiceLabel(chat.Config), chat.Config.Effort, chat.Config.ServiceTier
	remoteMetaValue.Window = agent.ModelContextWindow(ui.resolveModel(chat.Config))
	remoteMetaValue.Todo = todoForPhone(chat)
	remoteMetaValue.Goal = remoteapi.GoalOf(chat.Goal.Snapshot())
	remoteMetaValue.ContextUsage = ui.contextUsage(chat).Summary()
	remoteMetaValue.Spent = ui.usage.ChatSpend(ui.prices, chat.ID)
	remoteMetaValue.Tasks = append([]agent.BackgroundTaskInfo{}, chat.tasks.Snapshot()...)
	if parent := ui.parentOf(chat); parent != nil {
		remoteMetaValue.Parent, remoteMetaValue.ParentTitle = parent.ID, parent.Title
	}
	for _, sub := range ui.subchatsOf(chat) {
		remoteMetaValue.Subchats = append(remoteMetaValue.Subchats, ui.subchatInfo(sub))
	}
	for _, h := range chat.History {
		remoteMetaValue.Used = max(remoteMetaValue.Used, h.Usage)
	}
	if chat.Config.Provider == "claudecode" && chat.ContextUsage != nil {
		remoteMetaValue.Used = chat.ContextUsage.Used // Claude Code keeps its own history
	}
	if run := chat.run; run != nil {
		if run.turn.usage > 0 {
			remoteMetaValue.Used = run.turn.usage
		}
		remoteMetaValue.Label, remoteMetaValue.Mark = run.turn.label, run.turn.mark
		if run.approvalID != "" {
			remoteMetaValue.Approval = &remoteapi.Approval{Chat: chat.ID, ID: run.approvalID, Title: run.approvalTitle, Preview: run.approvalPreview, Review: run.approvalReview}
		}
		if run.questionID != "" {
			remoteMetaValue.Question = &remoteapi.Question{Chat: chat.ID, ID: run.questionID, Questions: run.questionList}
		}
	}
	return remoteMetaValue
}

func (server *remoteServer) state(writer http.ResponseWriter, _ *http.Request) {
	var out map[string]any
	server.onUI(func() {
		chats := phoneChats(server.ui.chats)
		current, workspace := "", server.ui.cfg.Workspace
		if server.ui.current != nil && server.ui.current.Config.MachineID == "" {
			current = server.ui.current.ID
		}
		if server.ui.cfg.MachineID != "" {
			workspace = server.ui.lastLocalWorkspace()
		}
		projects := append([]string{}, server.ui.projects...)
		worktrees := map[string]string{}
		for folder, project := range server.ui.worktrees {
			worktrees[folder] = project
		}
		out = map[string]any{"name": server.name, "projects": projects, "worktrees": worktrees, "workspace": workspace,
			"projectManagement": true, "projectActions": true, "chats": chats, "sidebar": server.ui.phoneSidebar(), "current": current, "settings": server.ui.settingsForPhone()}
	})
	core.WriteJSON(writer, http.StatusOK, out)
}

// chatContext is the chat's window by category with the MCP tools' list.
func (server *remoteServer) chatContext(writer http.ResponseWriter, req *http.Request) {
	var usage *agent.ContextUsage
	server.onUI(func() {
		if chat := server.ui.chatByID(req.PathValue("id")); chat != nil {
			usage = server.ui.contextUsage(chat)
		}
	})
	if usage == nil {
		core.Fail(writer, http.StatusNotFound, "No context usage yet")
		return
	}
	core.WriteJSON(writer, http.StatusOK, usage)
}

// compactions are the chat's last ones, before and after (#128).
func (server *remoteServer) compactions(writer http.ResponseWriter, req *http.Request) {
	var records []agent.CompactionRecord
	server.onUI(func() {
		if chat := server.ui.chatByID(req.PathValue("id")); chat != nil {
			records = chat.Compaction.List()
		}
	})
	core.WriteJSON(writer, http.StatusOK, map[string]any{"records": records})
}

// mentions are what a chat's composer offers after "@" (?chat=, a new
// chat's without it).
func (server *remoteServer) mentions(writer http.ResponseWriter, req *http.Request) {
	mentions := []agent.Mention{}
	server.onUI(func() {
		mentions = append(mentions, server.ui.mentionsFor(server.ui.chatByID(req.URL.Query().Get("chat")))...)
	})
	core.WriteJSON(writer, http.StatusOK, map[string]any{"mentions": mentions})
}

func (server *remoteServer) chat(writer http.ResponseWriter, req *http.Request) {
	var out map[string]any
	server.onUI(func() {
		chat := server.ui.chatByID(req.PathValue("id"))
		if chat == nil {
			return
		}
		first, end := remoteapi.Page(req, len(chat.Items))
		items := make([]remoteapi.Item, 0, end-first)
		for i := first; i < end; i++ {
			items = append(items, itemForPhone(chat, i))
		}
		out = map[string]any{"chat": chatSummary(chat), "items": items, "first": first, "total": len(chat.Items), "meta": server.ui.metaForPhone(chat)}
	})
	if out == nil {
		core.Fail(writer, http.StatusNotFound, "This chat no longer exists")
		return
	}
	core.WriteJSON(writer, http.StatusOK, out)
}

// renameChat gives a chat the title typed on the phone, as Rename in the sidebar does.
func (server *remoteServer) renameChat(writer http.ResponseWriter, req *http.Request) {
	var args struct {
		Title string `json:"title"`
	}
	if core.ReadJSON(req, &args) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	title := remoteapi.CleanChatTitle(args.Title)
	if title == "" {
		core.Fail(writer, http.StatusBadRequest, "A chat needs a title")
		return
	}
	found := false
	server.onUI(func() {
		chat := server.ui.chatByID(req.PathValue("id"))
		if chat == nil {
			return
		}
		found = true
		server.ui.setChatTitle(chat, title)
	})
	if !found {
		core.Fail(writer, http.StatusNotFound, "This chat no longer exists")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]any{"ok": true, "title": title})
}

func (server *remoteServer) deleteChat(writer http.ResponseWriter, req *http.Request) {
	var deleted []string // the chat and its subchats at every level
	server.onUI(func() {
		chat := server.ui.chatByID(req.PathValue("id"))
		if chat == nil {
			return
		}
		for _, gone := range server.ui.removeTree(chat) {
			deleted = append(deleted, gone.ID)
			delete(server.dirty, gone)
			delete(server.meta, gone)
		}
	})
	if len(deleted) == 0 {
		core.Fail(writer, http.StatusNotFound, "This chat no longer exists")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

// clearBrowser is Settings → Tools & extensions → Browsing data → Clear, asked from the phone.
func (server *remoteServer) clearBrowser(writer http.ResponseWriter, _ *http.Request) {
	result := make(chan error, 1)
	server.onUI(func() { server.ui.clearBrowserData(func(err error) { result <- err }) })
	var err error
	select {
	case err = <-result:
	case <-time.After(30 * time.Second): // 1loop closing, or Chrome not answering
		err = fmt.Errorf("no answer from the browser")
	}
	if err != nil {
		core.Fail(writer, http.StatusInternalServerError, "Some data could not be cleared: "+err.Error())
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// itemImage serves a picture of an item, as the window shows it.
func (server *remoteServer) itemImage(writer http.ResponseWriter, req *http.Request) {
	remoteapi.ItemImage(writer, req, func(index int) ([]core.ImagePart, bool) {
		var item agent.ChatItem
		found := false
		server.onUI(func() {
			if chat := server.ui.chatByID(req.PathValue("id")); chat != nil && index >= 0 && index < len(chat.Items) {
				item, found = chat.Items[index], true
			}
		})
		if !found {
			return nil, false
		}
		return agent.ToolImages(item), true // may read a file: not on the UI thread
	})
}

// stopTask is a background task's own Stop.
func (server *remoteServer) stopTask(writer http.ResponseWriter, req *http.Request) {
	found := false
	server.onUI(func() {
		if chat := server.ui.chatByID(req.PathValue("id")); chat != nil {
			found = chat.tasks.Stop(req.PathValue("task"))
		}
	})
	if !found {
		core.Fail(writer, http.StatusNotFound, "This task is not running")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------------------
// Live events (server-sent events)

// broadcast hands an event to every phone (remoteapi.Events).
func (server *remoteServer) broadcast(kind string, v any) {
	server.hub.Broadcast(kind, v)
}

// The window reports its changes here (UI thread); they reach the phones in
// batches, at most ten times a second, so a streamed answer stays light.

func (server *remoteServer) itemChanged(chat *conversation, index int) {
	if server == nil || chat.ID == "" {
		return
	}
	if server.dirty[chat] == nil {
		server.dirty[chat] = map[int]bool{}
	}
	server.dirty[chat][index] = true
	server.meta[chat] = true
	server.schedule()
}

func (server *remoteServer) metaChanged(chat *conversation) {
	if server == nil || chat == nil || chat.ID == "" {
		return
	}
	server.meta[chat] = true
	server.schedule()
}

func (server *remoteServer) replaceChat(chat *conversation) {
	if server == nil {
		return
	}
	delete(server.dirty, chat)
	server.broadcast("replace", map[string]string{"chat": chat.ID})
	server.chatsChanged()
	server.metaChanged(chat)
	server.settingsChanged()
}

func (server *remoteServer) settingsChanged() {
	if server == nil {
		return
	}
	server.settings = true
	server.schedule()
}

func (server *remoteServer) chatsChanged() {
	if server == nil {
		return
	}
	server.chatsDirt = true
	server.schedule()
}

func (server *remoteServer) schedule() {
	if server.flushing {
		return
	}
	server.flushing = true
	time.AfterFunc(100*time.Millisecond, func() { fyne.Do(server.flush) })
}

func (server *remoteServer) flush() {
	server.flushing = false
	if !server.hub.Listening() {
		server.dirty, server.meta, server.chatsDirt, server.settings = map[*conversation]map[int]bool{}, map[*conversation]bool{}, false, false
		return
	}
	if server.chatsDirt {
		chats := phoneChats(server.ui.chats)
		server.broadcast("chats", map[string]any{"chats": chats, "sidebar": server.ui.phoneSidebar()})
	}
	for chat, indexes := range server.dirty {
		for index := range indexes {
			if index < len(chat.Items) {
				server.broadcast("item", map[string]any{"chat": chat.ID, "index": index, "item": itemForPhone(chat, index)})
			}
		}
	}
	for chat := range server.meta {
		server.broadcast("meta", server.ui.metaForPhone(chat))
	}
	if server.settings {
		server.broadcast("settings", server.ui.settingsForPhone())
	}
	server.dirty, server.meta, server.chatsDirt, server.settings = map[*conversation]map[int]bool{}, map[*conversation]bool{}, false, false
}

// ---------------------------------------------------------------------------
// Actions

func (server *remoteServer) send(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Chat        string                 `json:"chat"`
		Text        string                 `json:"text"`
		Mode        string                 `json:"mode"`
		Workspace   string                 `json:"workspace"`
		NoFolder    bool                   `json:"noFolder"` // a new chat in a folder 1loop makes for it
		Folder      string                 `json:"folder"`   // the chat folder a new chat goes in
		Attachments []agent.FileAttachment `json:"attachments"`
	}
	if core.ReadJSON(req, &body) != nil || strings.TrimSpace(body.Text) == "" && len(body.Attachments) == 0 {
		core.Fail(writer, http.StatusBadRequest, "Nothing to send")
		return
	}
	if text := strings.TrimSpace(body.Text); text == "/subchat" || strings.HasPrefix(text, "/subchat ") {
		problem := ""
		server.onUI(func() {
			problem = server.ui.splitOff(server.ui.chatByID(body.Chat), strings.TrimPrefix(text, "/subchat"))
		})
		if problem != "" {
			core.Fail(writer, http.StatusBadRequest, problem)
			return
		}
		core.WriteJSON(writer, http.StatusOK, map[string]string{"chat": body.Chat})
		return
	}
	root := body.Workspace
	server.onUI(func() {
		if chat := server.ui.chatByID(body.Chat); chat != nil {
			root = chat.Config.Workspace
		} else if body.NoFolder {
			root = server.ui.scratchBase()
		}
		if root == "" {
			root = server.ui.cfg.Workspace
		}
	})
	// /goal is 1loop's, as typed in the window (goal.go).
	if command, ok := agent.ParseGoalCommand(body.Text); ok && len(body.Attachments) == 0 {
		var problem, chatID string
		server.onUI(func() { chatID, problem = server.ui.remoteGoal(body.Chat, root, body.Folder, command) })
		if problem != "" {
			core.Fail(writer, http.StatusBadRequest, problem)
			return
		}
		core.WriteJSON(writer, http.StatusOK, map[string]string{"chat": chatID})
		return
	}
	message, err := remoteapi.AttachedMessage(root, strings.TrimSpace(body.Text), body.Attachments)
	if err != nil {
		core.Fail(writer, 400, err.Error())
		return
	}
	var problem, chatID string
	server.onUI(func() {
		chatID, problem = server.ui.remoteSend(body.Chat, body.Mode, root, body.Folder, message)
	})
	if problem != "" {
		core.Fail(writer, http.StatusConflict, problem)
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]string{"chat": chatID})
}

// remoteSend sends a phone's message as if it had been typed in the window:
// the chat opens on the computer and the message is sent, queued or steered.
// A new chat goes in folder, one of its project's chat folders or "".
func (ui *desktopUI) remoteSend(chatID, mode, workspace, folder string, messageValue agent.Message) (string, string) {
	if ui.server == nil && ui.cfg.MachineID != "" { // the phone works on this computer's chats
		ui.leaveMachine()
	}
	var chat *conversation
	if chatID != "" {
		if chat = ui.chatByID(chatID); chat == nil {
			return "", "This chat no longer exists"
		}
		if chat.Config.Workspace != ui.cfg.Workspace {
			ui.cfg.Workspace = chat.Config.Workspace
		}
		ui.openChat(chat)
	} else {
		if workspace == ui.scratchBase() { // the phone's "No folder"
			ui.cfg.Workspace, ui.cfg.Scratch = workspace, workspace
		} else if workspace != "" && workspace != ui.cfg.Workspace {
			ui.cfg.Scratch = ""
			if root, err := agent.ResolveWorkspace(workspace); err == nil {
				ui.cfg.Workspace = root
				ui.ensureProject(root)
			}
		}
		ui.startNewIn(folder)
	}
	if chat != nil && chat.run != nil {
		// As in the window: "send" or "queue" waits for the end of the
		// task, "steer" joins it at its next step (#433).
		if mode == "steer" {
			chat.steer = append(chat.steer, messageValue)
		} else {
			chat.queue = append(chat.queue, messageValue)
		}
		ui.renderQueue()
		ui.remote.metaChanged(chat)
		return chat.ID, ""
	}
	if problem := ui.notReady(); problem != "" {
		return "", problem
	}
	ui.start(messageValue)
	return ui.current.ID, ""
}

func (server *remoteServer) stop(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Chat string `json:"chat"`
	}
	core.ReadJSON(req, &body)
	server.onUI(func() {
		if chat := server.ui.chatByID(body.Chat); chat != nil && chat.run != nil {
			chat.run.cancel()
		}
	})
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// dismissNextStep is POST /api/next-step/dismiss {chat, index}: the phone
// closed a next-step card without a reply (#869).
func (server *remoteServer) dismissNextStep(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Chat  string `json:"chat"`
		Index int    `json:"index"`
	}
	if core.ReadJSON(req, &body) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	server.onUI(func() {
		if chat := server.ui.chatByID(body.Chat); chat != nil {
			server.ui.dismissNextStep(chat, body.Index)
		}
	})
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// answer takes the phone's answers to the model's questions.
func (server *remoteServer) answer(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		ID      string            `json:"id"`
		Answers map[string]string `json:"answers"`
	}
	if core.ReadJSON(req, &body) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	found := false
	server.onUI(func() {
		for _, chat := range server.ui.chats {
			if run := chat.run; run != nil && run.questionID == body.ID && run.answerQuestions != nil {
				run.answerQuestions(body.Answers) // closes the questions on the computer too
				found = true
			}
		}
	})
	if !found {
		core.Fail(writer, http.StatusNotFound, "These questions were already answered")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (server *remoteServer) editQueue(writer http.ResponseWriter, req *http.Request) {
	var args remoteapi.QueueAction
	if core.ReadJSON(req, &args) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	status := http.StatusOK
	problem := ""
	server.onUI(func() {
		chat := server.ui.chatByID(req.PathValue("id"))
		if chat == nil {
			status, problem = http.StatusNotFound, "Chat not found"
			return
		}
		waiting := lane(chat, args.Steer)
		switch args.Action {
		case "move":
			to := args.Index + args.Delta
			if args.Index >= 0 && to >= 0 && args.Index < len(chat.queue) && to < len(chat.queue) {
				chat.queue[args.Index], chat.queue[to] = chat.queue[to], chat.queue[args.Index]
			}
		case "remove":
			if args.Index >= 0 && args.Index < len(*waiting) {
				*waiting = append((*waiting)[:args.Index], (*waiting)[args.Index+1:]...)
			}
		case "send_now":
			if args.Index >= 0 && args.Index < len(chat.queue) {
				msg := chat.queue[args.Index]
				chat.queue = append(chat.queue[:args.Index], chat.queue[args.Index+1:]...)
				if chat.run != nil {
					chat.steer = append(chat.steer, msg)
				} else {
					if server.ui.current != chat {
						server.ui.openLocalChat(chat)
					}
					server.ui.start(msg)
				}
			}
		case "edit":
			if args.Index >= 0 && args.Index < len(*waiting) {
				text := strings.TrimSpace(args.Text)
				msg := (*waiting)[args.Index]
				if text == "" && len(msg.Images) == 0 && len(msg.Files) == 0 {
					*waiting = append((*waiting)[:args.Index], (*waiting)[args.Index+1:]...)
				} else {
					msg.Content = agent.AttachmentText(text, msg.Files)
					(*waiting)[args.Index] = msg
				}
			}
		case "clear":
			chat.queue, chat.steer = nil, nil
		default:
			status, problem = http.StatusBadRequest, "Unknown queue action"
			return
		}
		if server.ui.current == chat {
			server.ui.renderQueue()
		} else {
			server.metaChanged(chat)
		}
	})
	if problem != "" {
		core.Fail(writer, status, problem)
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// review is the files of an edit waiting for approval (#242).
func (server *remoteServer) review(writer http.ResponseWriter, req *http.Request) {
	files := server.ui.backend.Review(req.URL.Query().Get("id"))
	if files == nil {
		core.Fail(writer, http.StatusNotFound, "This request was already answered")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]any{"files": files})
}

func (server *remoteServer) approve(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		ID string `json:"id"`
		agent.ApprovalAnswer
	}
	if core.ReadJSON(req, &body) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	found := false
	server.onUI(func() {
		for _, chat := range server.ui.chats {
			if run := chat.run; run != nil && run.approvalID == body.ID && run.answer != nil {
				run.answer(body.ApprovalAnswer) // closes the dialog on the computer too
				found = true
			}
		}
	})
	if !found {
		core.Fail(writer, http.StatusNotFound, "This request was already answered")
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------------------
// Models, reasoning effort and approval mode, as the composer offers them.

func (ui *desktopUI) choiceLabel(cfg agent.Config) string {
	for label, choice := range ui.choices {
		if choice.Connection.ID == cfg.ConnectionID && choice.ID == cfg.Model {
			return label
		}
	}
	return ""
}

func (ui *desktopUI) settingsForPhone() map[string]any {
	models := []remoteapi.Model{}
	for _, label := range ui.model.Options {
		choice := ui.choices[label]
		remoteModelValue := remoteapi.Model{ID: choice.ID, Label: label, Name: choice.Display(), Detail: ui.model.Details[label],
			Account: choice.Connection.ID, Family: agent.FamilyOf(choice).Name, Efforts: []remoteapi.Effort{}, DefaultEffort: choice.DefaultEffort, ServiceTiers: choice.ServiceTiers, DefaultServiceTier: choice.DefaultServiceTier}
		for _, connection := range ui.connectionsList {
			if connection.ID == choice.Connection.ID {
				remoteModelValue.CompactAt = connection.ModelOptions[choice.ID].CompactAt
				cfg := connection.Config("")
				cfg.Model = choice.ID
				remoteModelValue.CompactDefault, _ = agent.CompactDefault(cfg)
				remoteModelValue.CompactHelp = agent.CompactHelp(cfg)
				remoteModelValue.CompactSupported = !choice.IsDefaultPreset()
				break
			}
		}
		for _, e := range choice.Efforts {
			remoteModelValue.Efforts = append(remoteModelValue.Efforts, remoteapi.Effort{Value: e, Label: agent.EffortLabel(e), About: choiceEffortAbout(choice, e)})
		}
		models = append(models, remoteModelValue)
	}
	accounts := []remoteapi.Account{}
	for _, conn := range ui.connectionsList {
		if conn.Enabled {
			accounts = append(accounts, remoteapi.Account{ID: conn.ID, Name: conn.Name, Provider: conn.Provider, Kind: agent.ProviderName(conn.Provider), Problem: ui.modelUnavailable[conn.ID], DefaultModels: conn.DefaultModels})
		}
	}
	return map[string]any{"defaultPresets": true, "autoResume": ui.autoResume, "userPreferences": ui.userInstructions, "preferencesEditable": true, "memory": !ui.memoryOff, "wrapUp": !ui.wrapUpOff, "dynamicCompaction": !ui.classicCompaction, "messageVersions": true, "attachments": true, "models": models, "accounts": accounts, "model": ui.choiceLabel(ui.cfg), "effort": ui.cfg.Effort, "tier": ui.cfg.ServiceTier,
		"namingModel":  ui.namingModel,
		"approvalMode": agent.ApprovalFor(ui.approvalMode, ui.cfg), "autoMode": agent.AutoModeOffered(ui.cfg), "loading": ui.modelsLoading, "window": agent.ModelContextWindow(ui.resolveModel(ui.cfg))}
}

// limits reads every account's usage windows for the phone's model picker,
// with the desktop menu's cache (a minute).
func (server *remoteServer) limits(writer http.ResponseWriter, req *http.Request) {
	poll := req.URL.Query().Get("poll") == "1"
	var accounts []agent.Connection
	keys := map[string]string{}
	cached := map[string]agent.AccountLimits{}
	server.onUI(func() {
		for _, conn := range server.ui.connectionsList {
			if !conn.Enabled {
				continue
			}
			accounts = append(accounts, conn)
			keys[conn.ID] = server.ui.keys[conn.ID]
			if limits, ok := server.ui.accountLimits[conn.ID]; ok {
				cached[conn.ID] = limits
			}
		}
	})
	results := make([]agent.AccountLimits, len(accounts))
	var wg sync.WaitGroup
	for i, conn := range accounts {
		if limits, ok := cached[conn.ID]; ok && (time.Since(limits.Checked) < time.Minute || (poll && conn.Provider == "antigravity")) {
			results[i] = limits
			continue
		}
		if poll && conn.Provider == "antigravity" {
			results[i] = agent.AccountLimits{Note: agent.NoLimitsNote}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			limits, err := server.ui.backend.ConnectionLimits(req.Context(), conn, keys[conn.ID])
			if err != nil {
				limits = agent.LimitsAfterError(cached[conn.ID], err) // last good numbers, and why they are old
			} else if limits.Checked.IsZero() {
				limits.Checked = time.Now()
			}
			if limits.Checked.IsZero() {
				limits.Checked = time.Now()
			}
			results[i] = limits
		}()
	}
	wg.Wait()
	out := []remoteapi.Limits{}
	server.onUI(func() {
		if server.ui.accountLimits == nil {
			server.ui.accountLimits = map[string]agent.AccountLimits{}
		}
		for i, conn := range accounts {
			server.ui.accountLimits[conn.ID] = results[i]
			value := remoteapi.Limits{Account: conn.ID, Note: results[i].Note, Windows: []remoteapi.LimitWindow{}, Checked: results[i].Checked.UnixMilli()}
			for _, window := range results[i].Windows {
				reset := int64(0)
				if !window.ResetAt.IsZero() {
					reset = window.ResetAt.UnixMilli()
				}
				value.Windows = append(value.Windows, remoteapi.LimitWindow{Label: window.Label, Left: window.Remaining(), Reset: reset})
			}
			out = append(out, value)
		}
	})
	core.WriteJSON(writer, http.StatusOK, map[string]any{"accounts": out})
}

func (server *remoteServer) setAutoResume(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Policy agent.AutoResume `json:"policy"`
	}
	if core.ReadJSON(req, &body) != nil {
		core.Fail(writer, 400, "Invalid request")
		return
	}
	if err := body.Policy.Validate(); err != nil {
		core.Fail(writer, 400, err.Error())
		return
	}
	problem := ""
	server.onUI(func() {
		for _, step := range body.Policy.Steps {
			if step.Action != "switch" {
				continue
			}
			found := false
			for _, choice := range server.ui.choices {
				if choice.Connection.ID == step.ConnectionID && choice.ID == step.Model && choice.Connection.Enabled {
					found = true
					break
				}
			}
			if !found {
				problem = "Resume model is unavailable"
				return
			}
		}
		server.ui.autoResume = &body.Policy
		server.ui.save()
		server.settingsChanged()
	})
	if problem != "" {
		core.Fail(writer, 400, problem)
		return
	}
	core.WriteJSON(writer, 200, map[string]bool{"ok": true})
}

func (server *remoteServer) setModelCompaction(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Label string `json:"label"`
		Limit int    `json:"limit"`
	}
	if core.ReadJSON(req, &body) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	problem := "Connection not found"
	server.onUI(func() {
		choice, ok := server.ui.choices[body.Label]
		if !ok {
			problem = "Unknown model"
			return
		}
		for i := range server.ui.connectionsList {
			connection := &server.ui.connectionsList[i]
			if connection.ID != choice.Connection.ID {
				continue
			}
			if err := connection.SetCompactLimit(choice.ID, body.Limit); err != nil {
				problem = err.Error()
				return
			}
			problem = ""
			server.ui.save()
			server.settingsChanged()
			return
		}
	})
	if problem != "" {
		core.Fail(writer, http.StatusBadRequest, problem)
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (server *remoteServer) setModel(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Chat   string  `json:"chat"`
		Label  string  `json:"label"`
		Effort string  `json:"effort"`
		Tier   *string `json:"tier"` // a speed; "" for the plan's default
	}
	if core.ReadJSON(req, &body) != nil {
		core.Fail(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	problem := ""
	server.onUI(func() { problem = server.ui.remoteModel(body.Chat, body.Label, body.Effort, body.Tier) })
	if problem != "" {
		core.Fail(writer, http.StatusConflict, problem)
		return
	}
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// remoteModel picks a chat's model and effort from the phone, through the
// same picker as the window (the chat opens there to show it).
func (ui *desktopUI) remoteModel(chatID, label, effort string, tier *string) string {
	if ui.server == nil && ui.cfg.MachineID != "" { // the phone works on this computer's chats
		ui.leaveMachine()
	}
	if chatID != "" {
		chat := ui.chatByID(chatID)
		if chat == nil {
			return "This chat no longer exists"
		}
		if chat != ui.current {
			ui.cfg.Workspace = chat.Config.Workspace
			ui.openChat(chat)
		}
	} else if ui.current != nil {
		ui.startNew()
	}
	if label != "" && label != ui.choiceLabel(ui.cfg) {
		choice, ok := ui.choices[label]
		if !ok {
			return "This model is no longer available"
		}
		ui.model.Selected = label
		ui.selectModel(choice)
	}
	if effort != "" {
		choice, ok := ui.selectedChoice()
		if !ok || !agent.Contains(choice.Efforts, effort) {
			return "This model has no such reasoning level"
		}
		ui.cfg.Effort = effort
		if ui.current != nil {
			ui.current.Config.Effort = effort
		}
		ui.showModelTrailing(choice, ui.cfg)
		if ui.model.relayout != nil {
			ui.model.relayout()
		}
		ui.save()
		ui.remote.settingsChanged()
		ui.remote.metaChanged(ui.current)
	}
	if tier != nil {
		choice, ok := ui.selectedChoice()
		if !ok || *tier != "" && agent.TierFor(choice, *tier) != *tier {
			return "This model has no such speed"
		}
		ui.cfg.ServiceTier = *tier
		if ui.current != nil {
			ui.current.Config.ServiceTier = *tier
		}
		ui.showModelTrailing(choice, ui.cfg)
		ui.save()
		ui.remote.settingsChanged()
		ui.remote.metaChanged(ui.current)
	}
	return ""
}

func (server *remoteServer) setApprovalMode(writer http.ResponseWriter, req *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if core.ReadJSON(req, &body) != nil || (body.Mode != "approval" && body.Mode != "yolo" && body.Mode != "auto") {
		core.Fail(writer, http.StatusBadRequest, "Invalid mode")
		return
	}
	server.onUI(func() {
		server.ui.approvalMode = body.Mode
		server.ui.updateApprovalControl()
		server.ui.save()
	})
	core.WriteJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------------------
// Settings → Remote: the phone app's switch and the paired phones.

// phoneAppRows are Remote's Phone app: the switch that lets the phone app
// reach this computer, and pairing a phone while it is on.
func (ui *desktopUI) phoneAppRows() []fyne.CanvasObject {
	describe := func() string {
		switch {
		case ui.remote.listening():
			return fmt.Sprintf("Listening on port %d as “%s” (HTTPS). Pair a phone with its QR code.", ui.remote.port, ui.remote.name)
		case ui.remoteEnabled:
			return "The remote could not start: the network is unavailable."
		}
		return "Off: phones can neither find nor reach this computer."
	}
	enabled := newToggle(ui.remoteEnabled, func(on bool) {
		ui.remoteEnabled = on
		if on && !ui.remote.listening() {
			ui.startRemote()
		} else if !on && ui.remote.listening() {
			ui.remote.stopLAN()
		}
		ui.save()
		ui.prefs.show("Remote") // the state line and the pairing row follow
	})
	rows := []fyne.CanvasObject{ui.prefs.mark("phone.remote", settingRow("Allow the 1loop phone app on this network", describe(), enabled))}
	if ui.remote.listening() {
		rows = append(rows, settingRow("Pair a phone", "Shows a QR code to scan with the 1loop app; a phone without a camera types a six-digit code instead.", newRow("Pair a phone", iconPhone, styleChip, ui.showPairingQR)))
	}
	return rows
}

// pairedPhoneRows are the phones paired with this computer, each with
// Forget, which asks first.
func (ui *desktopUI) pairedPhoneRows() []fyne.CanvasObject {
	var phones []fyne.CanvasObject
	for _, pairedDevice := range ui.devices {
		pairedDevice := pairedDevice
		remove := newRow("Forget", iconTrash, styleChip, func() { ui.forgetPhone(pairedDevice) })
		phones = append(phones, settingRow(pairedDevice.Name, "Paired "+pairedDevice.Added.Format("2 Jan 2006 15:04"), remove))
	}
	if len(phones) == 0 {
		phones = append(phones, settingRow("No paired phone yet", "Turn on the phone app below, then pair a phone connected to the same network.", nil))
	}
	return phones
}

// forgetPhone asks, then unpairs a phone from this computer: its token
// stops working and its open connections end.
func (ui *desktopUI) forgetPhone(device remoteapi.PairedDevice) {
	ui.confirm("Forget "+device.Name+"?", device.Name+" is unpaired: its access stops at once. It must pair again.", "Forget", func() { // #428, #443
		i := slices.IndexFunc(ui.devices, func(have remoteapi.PairedDevice) bool { return have.TokenHash == device.TokenHash })
		if i < 0 {
			return // forgotten meanwhile
		}
		ui.setDevices(slices.Delete(slices.Clone(ui.devices), i, i+1))
		ui.save()
		if ui.remote != nil {
			ui.remote.disconnectAll()
		}
		ui.reshowRemote()
	})
}

// setDevices changes the paired phones (UI thread) and the tokens the
// remote checks every request against.
func (ui *desktopUI) setDevices(devices []remoteapi.PairedDevice) {
	ui.devices = devices
	ui.tokens.Set(devices)
}

// remoteDefaults gives conversations saved before the remote an id.
func (ui *desktopUI) remoteDefaults() {
	for _, chat := range ui.chats {
		if chat.ID == "" {
			chat.ID = core.Identifier()[:16]
		}
	}
}

func (server *remoteServer) setDefaultModels(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Account string            `json:"account"`
		Models  map[string]string `json:"models"`
	}
	if core.ReadJSON(r, &args) != nil {
		core.Fail(w, 400, "Invalid request")
		return
	}
	problem := "Connection not found"
	server.onUI(func() {
		catalog := []agent.ModelChoice{}
		for _, choice := range server.ui.choices {
			catalog = append(catalog, choice)
			catalog = append(catalog, choice.DefaultTargets...)
		}
		for i := range server.ui.connectionsList {
			conn := &server.ui.connectionsList[i]
			if conn.ID != args.Account {
				continue
			}
			if err := conn.SetDefaultModels(args.Models, catalog); err != nil {
				problem = err.Error()
				return
			}
			server.ui.save()
			server.ui.refreshModels()
			problem = ""
			return
		}
	})
	if problem != "" {
		core.Fail(w, 400, problem)
		return
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
}
