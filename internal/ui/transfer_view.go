// SPDX-License-Identifier: MPL-2.0

package ui

// What the user sees of transfers (projectsync.Transfer): where they are
// asked for, the dialog that says what goes and asks what stays, their
// progress, and the bar over a chat that is on another device.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
)

// transferOffer is what a transfer dialog is opened on.
type transferOffer struct {
	title string
	work  []projectsync.Work
	whole bool                       // a project, with all its chats
	from  *serverAddress             // the server it comes from, nil: it goes from this computer
	to    *serverAddress             // where it goes, nil: the user chooses
	all   bool                       // every agent at work here
	stays []string                   // of them, those that cannot go
	open  func(server serverAddress) // shows it once it is there; nil: its project
}

func pairedPeer(address serverAddress) projectsync.Peer {
	return projectsync.Peer{URL: address.URL, Token: address.Token, Fingerprint: address.Fingerprint}
}

// transferPeers are the devices this computer is paired with.
func transferPeers() []serverAddress {
	return slices.DeleteFunc(slices.Clone(loadServerAddresses()), func(address serverAddress) bool { return address.Token == "" })
}

// peerNames names each device, by its address when two have the same name.
func peerNames(addresses []serverAddress) map[string]serverAddress {
	named := map[string]serverAddress{}
	for _, address := range addresses {
		name := serverName(address.URL)
		if _, taken := named[name]; taken {
			name = address.URL
		}
		named[name] = address
	}
	return named
}

// transferChat offers to send a chat of this computer.
func (ui *desktopUI) transferChat(chat *conversation) {
	work := projectsync.Work{Project: chat.Config.Workspace, Title: chat.Title, Chats: []string{chat.ID}}
	ui.offerTransfer(transferOffer{title: "“" + chat.Title + "”", work: []projectsync.Work{work}, open: func(server serverAddress) { ui.openServerChat(server, chat.ID) }})
}

// transferProject offers to send a project of this computer with its chats.
func (ui *desktopUI) transferProject(project string) {
	name := filepath.Base(project)
	ui.offerTransfer(transferOffer{title: "“" + name + "” with all its chats", whole: true, work: []projectsync.Work{{Project: project, Title: name}}})
}

// bringProjectBack offers to take a whole project back from the device its
// chats are on; nil when they are here.
func (ui *desktopUI) bringProjectBack(project string) *menuAction {
	for _, chat := range ui.chats {
		if chat.Away == nil || chat.Away.Folder == "" || projectsync.MainFolder(chat.Config.Workspace) != project {
			continue
		}
		if server, ok := ui.awayAt(chat); ok {
			folder, name := chat.Away.Folder, filepath.Base(project)
			return &menuAction{label: "Bring back from " + chat.Away.Device + "…", icon: theme.ComputerIcon(), run: func() {
				ui.offerTransfer(transferOffer{title: "“" + name + "” with all its chats", whole: true, from: &server, work: []projectsync.Work{{Project: folder, Title: name}}})
			}}
		}
	}
	return nil
}

// renderWork shows how many chats at work here could go on elsewhere.
func (ui *desktopUI) renderWork() {
	n := 0
	if ui.home == "" {
		n = len(ui.workingChats())
	}
	for _, view := range ui.allWindows() {
		if view.workRow == nil {
			continue
		}
		if n == 0 {
			view.workRow.Hide()
			continue
		}
		text := "Transfer the chat at work…"
		if n > 1 {
			text = fmt.Sprintf("Transfer %d chats at work…", n)
		}
		if view.workRow.text != text {
			view.workRow.SetText(text)
		}
		view.workRow.Show()
	}
}

// transferRunning offers to send every agent at work on this computer.
func (ui *desktopUI) transferRunning() {
	working := ui.workingChats()
	work, stays := projectsync.Working(working), projectsync.Staying(working)
	if len(work) == 0 {
		ui.notice("Transfer running work", strings.Join(append([]string{"No agent at work on this computer can be transferred."}, stays...), "\n"))
		return
	}
	offer := transferOffer{title: "Every agent at work here goes on there: you can then turn this computer off.", all: true, work: work, stays: stays}
	if len(work) == 1 && len(work[0].Chats) == 1 {
		offer.open = func(server serverAddress) { ui.openServerChat(server, work[0].Chats[0]) }
	}
	ui.offerTransfer(offer)
}

// bringBack offers to take a chat back from the device it is on.
func (ui *desktopUI) bringBack(chat *conversation) {
	server, ok := ui.awayAt(chat)
	if !ok {
		return
	}
	id := chat.Away.Chat
	if id == "" {
		id = chat.ID
	}
	ui.offerTransfer(transferOffer{title: "“" + chat.Title + "”", from: &server, work: []projectsync.Work{{Project: chat.Away.Folder, Title: chat.Title, Chats: []string{id}}},
		open: func(serverAddress) {
			if chat := ui.chatByID(chat.ID); chat != nil {
				ui.openLocalChat(chat)
			}
		}})
}

// awayAt is the paired device a chat is on.
func (ui *desktopUI) awayAt(chat *conversation) (serverAddress, bool) {
	if chat == nil || chat.Away == nil || chat.Away.State != projectsync.Gone {
		return serverAddress{}, false
	}
	engine := ui.syncEngine()
	for _, address := range transferPeers() {
		if chat.Away.Is(engine, pairedPeer(address)) {
			return address, true
		}
	}
	return serverAddress{}, false
}

// transferHere offers to bring a server's chat, or project (id ""), to this
// computer.
func (ui *desktopUI) transferHere(server serverAddress, project, id, title string) {
	work := projectsync.Work{Project: project, Title: title}
	offer := transferOffer{title: "“" + title + "”", from: &server}
	if id != "" {
		work.Chats = []string{id}
		offer.open = func(serverAddress) {
			if chat := ui.chatByID(id); chat != nil {
				ui.openLocalChat(chat)
			}
		}
	} else {
		offer.title, offer.whole = offer.title+" with all its chats", true
	}
	offer.work = []projectsync.Work{work}
	ui.offerTransfer(offer)
}

// openServer makes a paired server the window's target.
func (ui *desktopUI) openServer(address serverAddress) *remoteDesktop {
	if ui.server == nil || ui.server.client.address.URL != address.URL {
		client, err := newRemoteClient(address)
		if err != nil {
			ui.notice("Open", err.Error())
			return nil
		}
		ui.useServer(client)
	}
	return ui.server
}

// openServerChat shows a chat of a paired server.
func (ui *desktopUI) openServerChat(address serverAddress, id string) {
	remote := ui.openServer(address)
	if remote == nil {
		return
	}
	go func() {
		for range 40 { // once the server's chats are read
			done := false
			fyne.DoAndWait(func() {
				if ui.server != remote {
					done = true
					return
				}
				if slices.ContainsFunc(remote.chats, func(chat remoteapi.Chat) bool { return chat.ID == id }) {
					remote.openChat(id)
					done = true
				}
			})
			if done {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}

// muted is a line of a dialog that says more, still easy to read.
func muted(text string) *flowText { return plainFlow(text, 13, colMuted) }

const (
	keepCopy   = "Keep a copy here"
	freeSpace  = "Free the space here"
	removeChat = "Remove the chat from here"
)

// offerTransfer is the dialog: where it goes, what goes, what stays. Both
// devices are compared while the user reads, so that Transfer starts at once.
func (ui *desktopUI) offerTransfer(offer transferOffer) {
	peers := peerNames(transferPeers())
	if len(peers) == 0 {
		var dialog *sheet
		connect := newRow("Connect a device", nil, stylePrimary, func() { dialog.dismiss(); ui.connectServer() })
		dialog = ui.modal("Transfer", note("Pair this computer with another one first: 1loop on another computer, a phone or a server. Then your chats and projects can go there and come back."), 480, nil,
			newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }), connect)
		return
	}
	names := slices.Sorted(maps.Keys(peers))
	peerName := names[0]
	for name, address := range peers {
		if offer.from != nil && address.URL == offer.from.URL || offer.to != nil && address.URL == offer.to.URL ||
			offer.from == nil && offer.to == nil && ui.server != nil && ui.server.client.address.URL == address.URL {
			peerName = name
		}
	}
	push := offer.from == nil
	here := "this computer"
	keep, everything := true, false

	what := container.New(layout.NewCustomPaddedVBoxLayout(4))
	about := muted("")
	mode := widget.NewRadioGroup([]string{keepCopy, freeSpace}, nil)
	if !offer.whole {
		mode.Options[1] = removeChat // the project's files stay: no space is made
	}
	if !push {
		for i, option := range mode.Options {
			mode.Options[i] = strings.Replace(option, "here", "there", 1)
		}
	}
	var secrets fyne.CanvasObject = container.NewStack()
	if offer.whole {
		secrets = settingRow("Ignored files and secrets too", "What Git ignores, and .env files, keys and variables.", newToggle(false, func(on bool) {
			everything = on
			ui.transferCompare()
		}))
	}
	var dialog *sheet
	var start *tapRow
	var transfers []*projectsync.Transfer
	var found projectsync.Preview // of them
	var stop context.CancelFunc = func() {}
	started := false

	target := func() string {
		if push {
			return peerName
		}
		return here
	}
	describe := func() {
		source, there := here, "on "+peerName
		if !push {
			source, there = peerName, "here"
		}
		text := "Everything also stays on " + source + ". Bring it back when you like: only what changed travels."
		switch {
		case !keep && offer.whole:
			text = "For good: once every file was read again " + there + ", the project and its chats are removed from " + source + ". Ignored files and secrets go too."
		case !keep:
			text = "The conversation is removed from " + source + " once it is " + there + ". The project's files stay: they may serve other chats."
		}
		setFlow(about, text)
		if offer.whole && !keep {
			secrets.Hide()
		} else {
			secrets.Show()
		}
	}
	forget := func() {
		stop()
		if old := transfers; !started && len(old) > 0 {
			go func() {
				for _, transfer := range old {
					transfer.Forget()
				}
			}()
		}
		transfers = nil
	}
	say := func(lines ...string) {
		what.RemoveAll()
		for _, line := range lines {
			what.Add(muted(line))
		}
	}
	compare := func() {
		forget()
		start.Disable()
		say("Comparing both devices…")
		describe()
		engine, peer := ui.syncEngine(), pairedPeer(peers[peerName])
		var made []*projectsync.Transfer
		for _, work := range offer.work {
			made = append(made, &projectsync.Transfer{Local: engine, Peer: peer, Name: engine.Device, PeerName: peerName, Push: push,
				Project: work.Project, Chats: work.Chats, Keep: keep, All: everything, Title: work.Title})
		}
		transfers = made
		ctx, cancel := context.WithTimeout(ui.ctx, 15*time.Minute)
		stop = cancel
		to, keeps := target(), keep
		go func() {
			ready, total, problem := projectsync.PreviewAll(ctx, made)
			if errors.Is(ctx.Err(), context.Canceled) {
				return // another comparison took its place
			}
			total.Stays = append(total.Stays, offer.stays...)
			fyne.Do(func() {
				switch {
				case ctx.Err() != nil && problem == nil: // another took its place meanwhile
				case problem != nil:
					say(problem.Error())
				case total.Problem != "":
					say(append(total.Lines(to, keeps), total.Problem+".")...)
				default:
					say(total.Lines(to, keeps)...)
					transfers, found = ready, total
					start.Enable()
				}
			})
		}()
	}
	ui.transferCompare = compare
	mode.OnChanged = func(option string) {
		if option == "" { // clicked again: one of the two is always chosen
			mode.SetSelected(mode.Options[map[bool]int{true: 0, false: 1}[keep]])
			return
		}
		if now := option == mode.Options[0]; now != keep {
			keep = now
			compare()
		}
	}
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	begin := func(recent bool) {
		started = true
		server := peers[peerName]
		for _, transfer := range transfers {
			transfer.Recent = recent
			if ui.transferOpen == nil {
				ui.transferOpen = map[string]func(string){}
			}
			ui.transferOpen[transfer.ID()] = func(folder string) {
				switch {
				case offer.open != nil:
					offer.open(server)
				case push:
					ui.openProjectThen(serverTarget(server.URL), folder, func() {})
				default:
					ui.openProjectThen(localTarget, folder, func() {})
				}
			}
		}
		ui.transferAll = offer.all
		ui.leader.Start(ui.ctx, transfers, nil)
		dialog.dismiss()
		ui.watchTransfers()
		ui.showTransfers()
	}
	start = newRow("Transfer", nil, stylePrimary, func() {
		if len(found.Large) == 0 {
			begin(false)
			return
		}
		ui.askLarge(found, target(), keep, begin)
	})

	body := container.New(layout.NewCustomPaddedVBoxLayout(8), plainFlow(offer.title, 14, colText))
	switch {
	case !push:
		body.Add(muted("From " + peerName + " to this computer."))
	case len(names) > 1:
		device := newPicker(ui.window, peerName, styleField, func(name string) { peerName = name; compare() })
		device.Options = names
		device.Selected = peerName
		body.Add(textLine("To", 13, colMuted))
		body.Add(device.row)
	default:
		body.Add(muted("To " + peerName + "."))
	}
	body.Add(what)
	if !offer.all { // to go on elsewhere is not to move out
		body.Add(mode)
	}
	body.Add(about)
	body.Add(secrets)
	title := "Transfer to another device"
	switch {
	case offer.all:
		title = "Transfer running work"
	case !push:
		title = "Transfer to this computer"
	}
	dialog = ui.modal(title, body, 540, forget, cancel, start)
	mode.Selected = mode.Options[0]
	mode.Refresh()
	compare()
}

// askLarge asks how much of the large chats goes: nothing yet, their recent
// part, or all.
func (ui *desktopUI) askLarge(preview projectsync.Preview, to string, keep bool, begin func(recent bool)) {
	text := preview.LargeText(to, keep)
	body := container.New(layout.NewCustomPaddedVBoxLayout(10))
	for _, part := range strings.Split(text, "\n\n") {
		body.Add(muted(part))
	}
	var dialog *sheet
	title := "Large chat"
	if len(preview.Large) > 1 {
		title = "Large chats"
	}
	dialog = ui.modal(title, body, 540, nil,
		newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }),
		newRow("Recent part only", nil, styleOutline, func() { dialog.dismiss(); begin(true) }),
		newRow("Transfer everything", nil, stylePrimary, func() { dialog.dismiss(); begin(false) }))
}

// transferBar is a progress bar in 1loop's colours.
type transferBar struct {
	widget.BaseWidget
	part        float64
	track, fill *canvas.Rectangle
}

func newTransferBar() *transferBar {
	bar := &transferBar{track: canvas.NewRectangle(colRaised), fill: canvas.NewRectangle(colAmber)}
	bar.track.CornerRadius, bar.fill.CornerRadius = 3, 3
	bar.ExtendBaseWidget(bar)
	return bar
}

func (bar *transferBar) set(part float64) {
	if part == bar.part {
		return
	}
	bar.part = part
	bar.Refresh()
}

func (bar *transferBar) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.New(transferBarLayout{bar}, bar.track, bar.fill))
}

func (bar *transferBar) Refresh() {
	bar.track.FillColor, bar.fill.FillColor = colRaised, colAmber
	transferBarLayout{bar}.Layout([]fyne.CanvasObject{bar.track, bar.fill}, bar.Size())
	bar.BaseWidget.Refresh()
}

type transferBarLayout struct{ bar *transferBar }

func (transferBarLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(60, 6) }
func (l transferBarLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	objects[0].Resize(size)
	objects[1].Resize(fyne.NewSize(size.Width*float32(min(1, max(0, l.bar.part))), size.Height))
}

// transferTexts are the transfers of this computer in a few words: a title
// and what goes on.
func transferTexts(states []projectsync.Progress) (title, text string, part float64) {
	part, current, _ := projectsync.Overall(states)
	done, failed := 0, 0
	for _, state := range states {
		if state.Finished() {
			done++
			if state.Phase == projectsync.PhaseFailed {
				failed++
			}
		}
	}
	last := states[len(states)-1]
	if host, _ := os.Hostname(); host == last.To {
		last.To, current.To = "this computer", "this computer"
	}
	switch {
	case done < len(states):
		title, text = fmt.Sprintf("Transferring to %s · %d %%", current.To, int(100*part)), current.Text()
		if current.ID == "" { // between two
			title, text = "Transferring to "+last.To, "Waiting for its turn"
		}
	case failed == len(states):
		title, text = "Not transferred", last.Text()
	case failed > 0:
		title, text = fmt.Sprintf("%d of %d transferred to %s", done-failed, len(states), last.To), "Open to see what stayed"
	default:
		title, text = "Transferred to "+last.To, last.Text()
	}
	return title, text, part
}

// buildTransferStrip is the bottom of the sidebar while something is
// transferred: it stays when the dialog is closed.
func (ui *desktopUI) buildTransferStrip() fyne.CanvasObject {
	ui.transferRow = newRow("", theme.ComputerIcon(), styleNav, ui.showTransfers)
	ui.transferRow.truncate = true
	ui.transferLine = newTransferBar()
	ui.transferStrip = padded(6, 2, 0, 0, container.NewVBox(ui.transferRow, padded(0, 4, 10, 10, ui.transferLine)))
	ui.transferStrip.Hide()
	ui.workRow = newRow("", theme.ComputerIcon(), styleNav, ui.transferRunning)
	ui.workRow.Hide()
	return container.NewVBox(ui.transferStrip, ui.workRow)
}

// watchTransfers draws the progress of the transfers while there is one.
func (ui *desktopUI) watchTransfers() {
	if ui.transfersShown {
		ui.drawTransfers()
		return
	}
	ui.transfersShown = true
	ui.drawTransfers()
	go func() {
		for busy := true; busy && ui.ctx.Err() == nil; {
			time.Sleep(300 * time.Millisecond)
			fyne.DoAndWait(func() { // one that starts meanwhile is seen, or starts its own watch
				busy = ui.leader.Busy()
				ui.transfersShown = busy
				ui.drawTransfers()
			})
		}
	}()
}

func (ui *desktopUI) drawTransfers() {
	states := ui.leader.Progress()
	for _, view := range ui.allWindows() {
		if view.transferStrip != nil {
			if len(states) == 0 {
				view.transferStrip.Hide()
			} else {
				title, text, part := transferTexts(states)
				if view.transferRow.text != title || view.transferRow.detail != text {
					view.transferRow.detail = text
					view.transferRow.SetText(title)
				}
				view.transferLine.set(part)
				view.transferStrip.Show()
			}
		}
		if view.transferDrawn != nil {
			view.transferDrawn(states)
		}
	}
}

// showTransfers is the dialog of the transfers that go on, or just ended.
func (ui *desktopUI) showTransfers() {
	if ui.transferDrawn != nil || len(ui.leader.Progress()) == 0 {
		return
	}
	title := newFitLabel("", 14, colText)
	bar := newTransferBar()
	list := container.New(layout.NewCustomPaddedVBoxLayout(6))
	hint := muted("")
	var dialog *sheet
	hurry := newRow("Interrupt now", nil, styleOutline, func() {
		for _, state := range ui.leader.Progress() {
			if transfer := ui.leader.Transfer(state.ID); transfer != nil {
				transfer.Hurry()
			}
		}
	})
	stop := newRow("Cancel transfer", nil, styleOutline, func() {
		for _, state := range ui.leader.Progress() {
			if transfer := ui.leader.Transfer(state.ID); transfer != nil {
				transfer.Cancel()
			}
		}
	})
	open := newRow("Open it", nil, stylePrimary, nil)
	hide := newRow("Hide", nil, styleOutline, func() { dialog.dismiss() })
	var rows []*flowText
	said := map[*flowText]string{} // drawn again only when it changes
	say := func(line *flowText, text string) {
		if said[line] != text {
			said[line] = text
			setFlow(line, text)
		}
	}
	draw := func(states []projectsync.Progress) {
		if len(states) == 0 {
			return
		}
		name, _, part := transferTexts(states)
		title.SetText(name)
		bar.set(part)
		for len(rows) < len(states) {
			row := muted("")
			rows = append(rows, row)
			list.Add(row)
		}
		waiting, cancels, finished, moved, done := false, false, true, 0, 0
		var last projectsync.Progress // of those that went
		for i, state := range states {
			text := state.Title + ": " + state.Text()
			say(rows[i], text)
			waiting = waiting || state.Phase == projectsync.PhaseWaiting
			cancels = cancels || state.Cancel
			finished = finished && state.Finished()
			if state.Phase == projectsync.PhaseDone {
				done++
			}
			if state.Phase == projectsync.PhaseDone || state.Moved {
				moved++
				last = state
			}
		}
		text := "This can go on while you do something else. Leave both devices on."
		switch {
		case waiting:
			text = "Each agent ends its current step first, so nothing is cut in the middle. “Interrupt now” stops the step at once: the agent checks it again there."
		case finished && ui.transferAll && done == len(states):
			text = "No agent works on this computer any more: you can turn it off."
			if n := len(ui.workingChats()); n > 0 {
				text = "Agents that still work on this computer: " + strconv.Itoa(n) + ". They stop if you turn it off."
			}
		case finished && moved < len(states):
			text = "What was not transferred goes on where it was, as before."
		case finished:
			text = ""
		}
		moves := false
		show := func(row fyne.CanvasObject, on bool) {
			if on != row.Visible() {
				moves = true
				if on {
					row.Show()
				} else {
					row.Hide()
				}
			}
		}
		say(hint, text)
		show(hint, text != "")
		show(hurry, waiting)
		show(stop, cancels)
		run := ui.transferOpen[last.ID]
		show(open, finished && moved > 0 && run != nil)
		open.onTap = func() { dialog.dismiss(); run(last.Folder) }
		if finished && hide.text != "Close" {
			hide.SetText("Close")
			moves = true
		}
		if moves { // the others take the place of what is hidden
			dialog.content.Refresh()
		}
	}
	ui.transferDrawn = draw
	hurry.Hide()
	open.Hide()
	body := container.New(layout.NewCustomPaddedVBoxLayout(10), title, bar, list, hint)
	dialog = ui.modal("Transfer", body, 560, func() {
		ui.transferDrawn = nil
		if !ui.leader.Busy() { // read: the strip goes too
			ui.leader.Dismiss()
			ui.transferOpen = nil
			ui.drawTransfers()
		}
	}, stop, hurry, hide, open)
	draw(ui.leader.Progress())
}

// resumeTransfers ends the transfers the last stop interrupted, once the
// models are known: an agent may go on.
func (ui *desktopUI) resumeTransfers() {
	if ui.transfersTaken || ui.home != "" || ui.statePath == "" {
		return
	}
	ui.transfersTaken = true
	engine := ui.syncEngine()
	go engine.Resume(ui.ctx, engine.Device, func(transfer *projectsync.Transfer) {
		ui.leader.Add(transfer)
		fyne.Do(ui.watchTransfers)
	})
}

// buildAwayBar is over the composer while the open chat is on another
// device.
func (ui *desktopUI) buildAwayBar() fyne.CanvasObject {
	ui.awayText = plainFlow("", 13, colText)
	ui.awayActions = container.NewHBox()
	ui.awayBar = container.NewStack(padded(0, 8, 4, 4, surface(container.NewVBox(ui.awayText, ui.awayActions), colRaised, colBorder, 10, 10)))
	ui.awayBar.Hide()
	return ui.awayBar
}

// renderAway shows or hides that bar for the open chat.
func (ui *desktopUI) renderAway() {
	if ui.awayBar == nil {
		return
	}
	device, state := "", ""
	var actions []*tapRow
	if remote := ui.server; remote != nil {
		if away := remote.meta.Away; away != nil {
			device, state = away.Device, away.State
			id := remote.current
			actions = append(actions, newRow("Continue on "+serverName(remote.client.address.URL), nil, styleOutline, func() { remote.continueChat(id) }))
		}
	} else if chat := ui.current; chat != nil && chat.Away != nil {
		device, state = chat.Away.Device, chat.Away.State
		if server, ok := ui.awayAt(chat); ok {
			id := chat.Away.Chat
			if id == "" {
				id = chat.ID
			}
			actions = append(actions, newRow("Open it there", nil, stylePrimary, func() { ui.openServerChat(server, id) }),
				newRow("Bring it back…", nil, styleOutline, func() { ui.bringBack(chat) }))
		}
		actions = append(actions, newRow("Continue here", nil, styleOutline, func() { ui.confirmContinue(chat) }))
	}
	if state == "" {
		ui.awayBar.Hide()
		return
	}
	text := "This chat is now on " + device + "."
	ui.awayActions.RemoveAll()
	switch state {
	case projectsync.Leaving:
		text = "This chat is leaving for " + device + "…"
	case projectsync.Arriving:
		text = "This chat is arriving from " + device + "…"
	default:
		for _, action := range actions {
			ui.awayActions.Add(action)
		}
	}
	setFlow(ui.awayText, text)
	ui.awayBar.Show()
}

func (ui *desktopUI) confirmContinue(chat *conversation) {
	ui.confirm("Continue here?", "This chat goes on here from where it left. What was done on "+chat.Away.Device+" since then stays there. To have it here, bring it back instead.", "Continue here", func() {
		if problem := ui.continueHere(chat); problem != "" {
			ui.notice("Continue here", problem)
		}
	})
}

// continueChat goes on on the server with a chat that left it.
func (remote *remoteDesktop) continueChat(id string) {
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
		defer cancel()
		if err := remote.client.json(ctx, "POST", "/api/chats/"+id+"/continue", nil, nil); err != nil {
			fyne.Do(func() { remote.parent.notice("Continue", err.Error()) })
		}
	}()
}

// transferActions are a chat's entries in its menu.
func (ui *desktopUI) transferActions(chat *conversation) []menuAction {
	if ui.home != "" || chat.Config.MachineID != "" || chat.Config.Workspace == "" {
		return nil
	}
	if chat.Away == nil {
		return []menuAction{{label: "Transfer to another device…", icon: theme.ComputerIcon(), run: func() { ui.transferChat(chat) }}}
	}
	if chat.Away.State != projectsync.Gone {
		return nil
	}
	var actions []menuAction
	if _, ok := ui.awayAt(chat); ok {
		actions = append(actions, menuAction{label: "Bring back from " + chat.Away.Device + "…", icon: theme.ComputerIcon(), run: func() { ui.bringBack(chat) }})
	}
	return append(actions, menuAction{label: "Continue here", icon: iconArrowTurn, run: func() { ui.confirmContinue(chat) }})
}
