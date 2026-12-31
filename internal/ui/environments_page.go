// SPDX-License-Identifier: MPL-2.0

package ui

// Settings → Tools & extensions → Test environments: the machines the
// agents test on, who uses each, the editor of one; and the sheet of a
// project's menu that chooses which its agents may use. This computer's and
// a paired server's are drawn the same.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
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

	"1loop/internal/testenv"
)

const environmentsPage = "Test environments"

var iconContainer = lineIcon("container", `<path d="M8 2 13.5 5v6L8 14 2.5 11V5z"/><path d="M2.5 5 8 8l5.5-3M8 8v6"/>`)

func environmentIcon(kind, system string) fyne.Resource {
	switch {
	case kind == testenv.Android || system == "Android":
		return iconPhone
	case kind == testenv.Docker:
		return iconContainer
	case kind == testenv.Command:
		return iconTerminal
	}
	return theme.ComputerIcon()
}

// environmentSource is where environments are kept: this computer, or a
// paired server.
type environmentSource struct {
	page  string // its settings page
	where string
	local bool
	// call asks one of the manager's routes (testenv.Handlers), off the
	// window's thread.
	call func(ctx context.Context, method, path string, body, reply any) error
	// project names a project from its access key.
	project func(key string) string
}

func (ui *desktopUI) localEnvironments() environmentSource {
	return environmentSource{page: environmentsPage, where: "this computer", local: true, call: ui.callLocalEnvironments, project: func(key string) string {
		target, folder, _ := strings.Cut(key, " ")
		name := filepath.Base(folder)
		if target != localTarget.key() {
			name += " (SSH)"
		}
		return name
	}}
}

func serverEnvironments(remote *remoteDesktop, page string) environmentSource {
	return environmentSource{page: page, where: "the server " + remote.label(), call: remote.client.json, project: func(key string) string { return key[strings.LastIndexAny(key, `/\`)+1:] }}
}

// callLocalEnvironments answers this computer's routes without a server.
func (ui *desktopUI) callLocalEnvironments(ctx context.Context, method, path string, body, reply any) (err error) {
	var input testenv.Input
	if given, ok := body.(testenv.Input); ok {
		input = given
	}
	words, _ := body.(map[string]string)
	overview := true
	switch method + " " + path {
	case "GET /api/environments":
	case "GET /api/environments/devices":
		var devices []string
		if devices, err = testenv.Devices(ctx); err == nil {
			*reply.(*environmentDevices) = environmentDevices{devices}
		}
		overview = false
	case "POST /api/environments/save":
		_, err = ui.environments.Save(input.Environment, input.Secrets, input.Keep)
	case "POST /api/environments/test":
		var result testenv.TestResult
		if result, err = ui.environments.Test(ctx, input.Environment, input.Secrets, input.Keep); err == nil {
			*reply.(*testenv.TestResult) = result
		}
		overview = false
	case "POST /api/environments/delete":
		err = ui.environments.Delete(words["id"])
	case "POST /api/environments/end":
		err = ui.environments.End(words["ticket"])
	default:
		err = fmt.Errorf("Unknown request")
	}
	if out, ok := reply.(*testenv.Overview); ok && overview && err == nil {
		*out = ui.environments.Overview()
	}
	return err
}

type environmentDevices struct {
	Devices []string `json:"devices"`
}

func environmentsText(overview testenv.Overview) string {
	switch count := len(overview.Environments); count {
	case 0:
		return "None yet."
	case 1:
		return "1 added."
	default:
		return fmt.Sprintf("%d added.", count)
	}
}

// environmentsView is the page while it shows: it follows the line.
type environmentsView struct {
	source environmentSource
	rows   *fyne.Container
	drawn  string
	kick   chan struct{}
	times  []func(time.Time)
}

// environmentsChanged redraws the page, if it shows.
func (ui *desktopUI) environmentsChanged() {
	if ui.environmentsView == nil {
		return
	}
	select {
	case ui.environmentsView.kick <- struct{}{}:
	default:
	}
}

// environmentsSettings is the page: it reads the environments, then again
// every few seconds, as their line moves.
func (ui *desktopUI) environmentsSettings(source environmentSource, header fyne.CanvasObject) fyne.CanvasObject {
	view := &environmentsView{source: source, rows: container.NewVBox(note("Loading…")), kick: make(chan struct{}, 1)}
	ui.environmentsView = view
	add := newRow("Add environment", iconPlus, stylePrimary, func() { ui.environmentEditor(source, nil) })
	body := container.NewVBox(header,
		padded(0, 4, 2, 0, plainFlow("Machines your agents can test on: a PC or VM over SSH, an Android device, a container… They take turns, and 1loop cleans up in between. No project uses one until you choose it in the project's menu → Test environments…", 13, colMuted)),
		padded(10, 8, 2, 0, container.NewBorder(nil, nil, nil, add, textLine("On "+source.where, 14, colText))), view.rows)
	go func() {
		for {
			ctx, cancel := context.WithTimeout(ui.ctx, 20*time.Second)
			var overview testenv.Overview
			err := source.call(ctx, "GET", "/api/environments", nil, &overview)
			cancel()
			shown := make(chan bool, 1)
			fyne.Do(func() {
				alive := ui.ctx.Err() == nil && ui.environmentsView == view && ui.prefs.on(source.page)
				if alive && ui.prefs.at(source.page) {
					ui.drawEnvironments(view, overview, err)
				}
				shown <- alive
			})
			if !<-shown {
				return
			}
			select {
			case <-ui.ctx.Done():
				return
			case <-view.kick:
			case <-time.After(3 * time.Second):
			}
		}
	}()
	return body
}

func (ui *desktopUI) drawEnvironments(view *environmentsView, overview testenv.Overview, err error) {
	defer func() {
		for _, tick := range view.times {
			tick(time.Now())
		}
	}()
	drawn, _ := json.Marshal(overview)
	text := string(drawn)
	if err != nil {
		text = err.Error()
	}
	if text == view.drawn {
		return
	}
	view.drawn, view.times = text, nil
	view.rows.RemoveAll()
	defer view.rows.Refresh()
	switch {
	case err != nil:
		view.rows.Add(card(settingRow("Could not read the test environments", err.Error(), nil)))
		return
	case overview.Problem != "":
		view.rows.Add(card(settingRow("The saved environments are unreadable", overview.Problem, nil)))
		return
	case len(overview.Environments) == 0:
		view.rows.Add(card(settingRow("No test environment yet", "Add one, then choose the projects that may use it.", nil)))
		return
	}
	for _, env := range overview.Environments {
		view.rows.Add(padded(0, 10, 0, 0, ui.environmentCard(view, env)))
	}
}

// environmentCard is one environment: what it is, its buttons, and its line.
func (ui *desktopUI) environmentCard(view *environmentsView, env testenv.View) fyne.CanvasObject {
	source := view.source
	icon := canvas.NewImageFromResource(tinted(environmentIcon(env.Kind, env.System), colMuted))
	icon.SetMinSize(fyne.NewSquareSize(16))
	parts := []string{testenv.KindLabel(env.Kind), env.Address}
	if env.System != "" && env.Kind != testenv.Android {
		parts = append(parts, env.System)
	}
	if names := environmentProjects(source, env.Projects); len(names) > 0 {
		parts = append(parts, "for "+strings.Join(names, ", "))
	} else {
		parts = append(parts, "no project uses it yet")
	}
	detail := strings.Join(parts, " · ")
	if env.Kind == testenv.SSH && env.HostKey == "" && env.System == "" {
		detail += ". Press Test to check it and trust its host key"
	}
	test := newRow("Test", nil, styleOutline, nil)
	test.onTap = func() {
		test.Disable()
		ui.testEnvironment(source, testenv.Input{Environment: env.Environment, Keep: true}, func(string) {}, func(input testenv.Input, result testenv.TestResult, err error) {
			test.Enable()
			if err != nil {
				ui.notice(env.Name, err.Error())
				return
			}
			ui.notice(env.Name, result.Detail)
			if input.Environment.HostKey != env.HostKey || input.Environment.System != env.System {
				ui.changeEnvironments(source, "/api/environments/save", input)
			}
		})
	}
	edit := newRow("Edit", nil, styleOutline, func() { ui.environmentEditor(source, &env) })
	remove := newRow("Remove", nil, styleOutline, func() { ui.removeEnvironment(source, env) })
	title := container.New(layout.NewCustomPaddedHBoxLayout(8), container.NewCenter(icon), textLine(env.Name, 14, colText))
	rows := []fyne.CanvasObject{settingRowTitled(title, detail, controls(test, edit, remove))}
	if env.Trouble != "" {
		rows = append(rows, padded(8, 8, 16, 16, plainFlow("Not fully cleaned: "+env.Trouble+". 1loop tries again before the next turn.", 12.5, colDanger)))
	}
	if env.Busy != "" {
		rows = append(rows, padded(8, 8, 16, 16, plainFlow("Used now by "+env.Busy, 12.5, colMuted)))
	}
	for _, status := range env.Line {
		rows = append(rows, ui.environmentLineRow(view, status))
	}
	return card(rows...)
}

func environmentProjects(source environmentSource, keys []string) []string {
	var names []string
	for _, key := range keys {
		names = append(names, source.project(key))
	}
	return names
}

// environmentLineRow is a chat that uses an environment, or waits for it.
func (ui *desktopUI) environmentLineRow(view *environmentsView, status testenv.Status) fyne.CanvasObject {
	ink, action := colMuted, "Take back"
	switch status.State {
	case testenv.Active:
		ink = colAdded
	case testenv.Waiting:
		ink, action = colAmber, "Remove from line"
	}
	title := status.Title
	if title == "" {
		title = "A chat"
	}
	status.Ahead = "" // the row above says it
	detail := newFitLabel("", 12.5, colMuted)
	view.times = append(view.times, func(now time.Time) {
		text := title
		if more := environmentDetail(status, now); more != "" {
			text += " · " + more
		}
		detail.SetText(text)
	})
	var end fyne.CanvasObject = layout.NewSpacer()
	if status.State != testenv.Cleaning {
		end = newRow(action, nil, styleChip, func() {
			ui.changeEnvironments(view.source, "/api/environments/end", map[string]string{"ticket": status.Ticket})
		})
	}
	return padded(4, 4, 16, 10, container.NewBorder(nil, nil, container.NewCenter(tag(environmentState(status), toNRGBA(ink), toNRGBA(withAlpha(ink, 0.16)))), end, padded(0, 0, 6, 6, detail)))
}

// changeEnvironments sends a change, says what went wrong, and reads the
// page again.
func (ui *desktopUI) changeEnvironments(source environmentSource, path string, body any) {
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
		defer cancel()
		err := source.call(ctx, "POST", path, body, nil)
		fyne.Do(func() {
			if err != nil {
				ui.notice(environmentsPage, err.Error())
			}
			ui.environmentsChanged()
		})
	}()
}

func (ui *desktopUI) removeEnvironment(source environmentSource, env testenv.View) {
	text := "1loop forgets how to reach it. The machine itself is not touched."
	if len(env.Line) > 0 {
		text += " The chats that use it or wait for it lose their turn; what they left there is cleaned first."
	}
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	var dialog *sheet
	dialog = ui.modal("Remove “"+env.Name+"”?", label, 420, nil,
		newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }),
		newRow("Remove", nil, stylePrimary, func() {
			dialog.dismiss()
			ui.changeEnvironments(source, "/api/environments/delete", map[string]string{"id": env.ID})
		}))
}

// testEnvironment reaches an environment; a machine never met shows its
// host key first, for the user to trust. done runs on the window's thread,
// with the input as it was tested.
func (ui *desktopUI) testEnvironment(source environmentSource, input testenv.Input, say func(string), done func(testenv.Input, testenv.TestResult, error)) {
	say("Connecting…")
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 70*time.Second)
		defer cancel()
		var result testenv.TestResult
		err := source.call(ctx, "POST", "/api/environments/test", input, &result)
		fyne.Do(func() {
			if ui.ctx.Err() != nil {
				return
			}
			if err != nil || result.HostKey == "" {
				if err == nil && result.System != "" {
					input.Environment.System = result.System
				}
				done(input, result, err)
				return
			}
			keyType, fingerprint, _ := strings.Cut(result.HostKey, " ")
			trusted := false
			label := widget.NewLabel("1loop never connected to " + input.Environment.Address() + ". Its host key is:\n\n" + keyType + "\n" + fingerprint + "\n\nTrust it if it is the machine's, as ssh asks. 1loop refuses the machine if its key changes.")
			label.Wrapping = fyne.TextWrapWord
			var dialog *sheet
			dialog = ui.modal("Trust this machine?", label, 480, func() {
				if !trusted {
					done(input, testenv.TestResult{}, fmt.Errorf("Its host key was not trusted"))
				}
			}, newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }),
				newRow("Trust", nil, stylePrimary, func() {
					trusted = true
					dialog.dismiss()
					input.Environment.HostKey = result.HostKey
					ui.testEnvironment(source, input, say, done)
				}))
		})
	}()
}

// environmentEditor adds an environment, or changes existing.
func (ui *desktopUI) environmentEditor(source environmentSource, existing *testenv.View) {
	original := testenv.View{Environment: testenv.Environment{Kind: testenv.SSH, Auth: "password"}}
	title := "Add test environment"
	if existing != nil {
		original, title = *existing, "Edit “"+existing.Name+"”"
	}
	entry := func(text, hint string) *widget.Entry {
		field := widget.NewEntry()
		field.SetPlaceHolder(hint)
		field.SetText(text)
		return field
	}
	secret := func(saved bool, hint string) *widget.Entry {
		field := widget.NewPasswordEntry()
		field.SetPlaceHolder(hint)
		if saved {
			field.SetPlaceHolder("Saved · leave empty to keep it")
		}
		return field
	}
	number := func(value int) string {
		if value == 0 {
			return ""
		}
		return strconv.Itoa(value)
	}
	name := entry(original.Name, "Windows 11, Pixel, Debian…")
	host := entry(original.Host, "Host name or IP address")
	port := entry(number(original.Port), "22")
	user := entry(original.User, "")
	password := secret(original.HasPassword, "")
	keyPath := entry(original.KeyPath, "~/.ssh/id_ed25519")
	passphrase := secret(original.HasPassphrase, "Only for a protected key")
	serial := entry(original.Serial, "192.168.1.20:5555 or a serial number")
	image := entry(original.Image, "debian:stable")
	box := entry(original.Container, "Its name")
	memory := entry(original.Memory, "2g")
	cpus := entry(original.CPUs, "2")
	options := entry(original.Options, "-e NAME=value -v /data:/data:ro")
	slots := entry(number(original.Slots), "1")
	command := entry(original.Command, "podman exec -i box")
	notes := widget.NewMultiLineEntry()
	notes.Wrapping = fyne.TextWrapWord
	notes.SetMinRowsVisible(3)
	notes.SetPlaceHolder("Installed tools, quirks, what not to touch")
	notes.SetText(original.Notes)
	minutes := entry(number(original.Minutes), "30")
	limit := entry(number(original.MaxMinutes), "120")
	before := entry(original.Before, "virsh snapshot-revert win11 clean --running")
	after := entry(original.After, "virsh shutdown win11")
	noApproval := original.NoApproval
	hostKey := original.HostKey
	// What happened is said beside the buttons, on screen wherever the form
	// is scrolled to.
	const sayWidth, barHeight = 500, 36
	status := plainFlow("", 13, colMuted)
	statusBox := container.New(layout.NewGridWrapLayout(fyne.NewSize(sayWidth, barHeight)), status)
	say := func(text string) {
		setFlow(status, text)
		status.flow(sayWidth)
		height := status.MinSize().Height
		above := max(0, (barHeight-height)/2)
		statusBox.Objects = []fyne.CanvasObject{padded(above, 0, 0, 0, status)}
		statusBox.Layout = layout.NewGridWrapLayout(fyne.NewSize(sayWidth, max(barHeight, height)))
		ui.prefs.view.Refresh()
	}

	// Sign-in, for SSH.
	authLabels := []string{"Password", "Private key", "SSH agent"}
	authIDs := []string{"password", "key", "agent"}
	auth := original.Auth
	passwordRow := settingRow("Password", "Kept on "+source.where+", readable by your user only. The model never gets it.", sized(300, password))
	var keyField fyne.CanvasObject = sized(300, keyPath)
	if source.local {
		browse := newRow("Choose…", nil, styleOutline, func() {
			home, _ := os.UserHomeDir()
			ui.pick(pickRequest{title: "Choose the private key", start: filepath.Join(home, ".ssh")}, func(paths []string) { keyPath.SetText(paths[0]) })
		})
		keyField = container.NewBorder(nil, nil, nil, browse, sized(230, keyPath))
	}
	keyRows := container.New(layout.NewCustomPaddedVBoxLayout(0), settingRow("Private key", "A key file of "+source.where+".", keyField), settingRow("Key passphrase", "", sized(300, passphrase)))
	access := container.New(layout.NewCustomPaddedVBoxLayout(0), passwordRow, keyRows)
	showAuth := func() {
		passwordRow.Hide()
		keyRows.Hide()
		if auth == "password" {
			passwordRow.Show()
		} else if auth == "key" {
			keyRows.Show()
		}
	}
	authPick := newPicker(ui.window, "Sign in with", styleField, nil)
	authPick.Options = authLabels
	authPick.SetSelected(authLabels[max(0, slices.Index(authIDs, auth))])
	authPick.onChanged = func(chosen string) {
		auth = authIDs[max(0, slices.Index(authLabels, chosen))]
		showAuth()
	}
	showAuth()

	// Where a container comes from.
	const freshLabel, thereLabel = "A new one for each turn", "One that already runs"
	fresh := original.Container == ""
	freshRows := container.New(layout.NewCustomPaddedVBoxLayout(0),
		settingRow("Image", "Pulled when it is not there yet.", sized(300, image)),
		settingRow("Memory and CPUs", "The most a container can take; empty for no limit.", container.NewHBox(sized(147, memory), sized(147, cpus))),
		settingRow("At once", "How many chats can have their own container together.", sized(120, slots)),
		settingRow("More options", "Added to docker run.", sized(300, options)))
	thereRow := settingRow("Container", "Shared in turns; each has its own folder in it.", sized(300, box))
	showBox := func() {
		freshRows.Hide()
		thereRow.Hide()
		if fresh {
			freshRows.Show()
		} else {
			thereRow.Show()
		}
	}
	boxPick := newPicker(ui.window, "Container", styleField, nil)
	boxPick.Options = []string{freshLabel, thereLabel}
	boxPick.SetSelected(map[bool]string{true: freshLabel, false: thereLabel}[fresh])
	boxPick.onChanged = func(chosen string) { fresh = chosen == freshLabel; showBox() }
	showBox()

	find := newRow("Find…", nil, styleOutline, nil)
	find.onTap = func() { ui.findDevices(source, find, serial, say) }
	groups := map[string]fyne.CanvasObject{
		testenv.SSH: card(settingRow("Address", "", sized(300, host)), settingRow("Port", "", sized(120, port)), settingRow("User", "", sized(300, user)),
			settingRow("Sign in with", "", sized(300, authPick.row)), access),
		testenv.Android: card(settingRow("Device", "Its address on the network, or the serial number adb shows for USB. Turn on USB or wireless debugging on it first.",
			container.NewBorder(nil, nil, nil, find, sized(230, serial)))),
		testenv.Docker: card(settingRow("Container", "", sized(300, boxPick.row)), freshRows, thereRow),
		testenv.Command: card(settingRow("Command", "What to put before a program to run it there. It needs a POSIX shell.",
			sized(300, command))),
	}
	kind := original.Kind
	kindIDs, kindLabels := []string{}, []string{}
	for _, info := range testenv.Kinds() {
		kindIDs, kindLabels = append(kindIDs, info.ID), append(kindLabels, info.Label)
	}
	fields := container.NewStack()
	showKind := func() {
		fields.RemoveAll()
		fields.Add(groups[kind])
		fields.Refresh()
	}
	showKind()
	kindPick := newPicker(ui.window, "Kind", styleField, nil)
	kindPick.Options = kindLabels
	kindPick.SetSelected(testenv.KindLabel(kind))
	kindPick.onChanged = func(chosen string) {
		kind = kindIDs[max(0, slices.Index(kindLabels, chosen))]
		say("")
		showKind()
	}

	draft := func() (testenv.Input, error) {
		env := original.Environment
		env.Name, env.Kind = name.Text, kind
		env.Host, env.User, env.Auth, env.KeyPath, env.HostKey = host.Text, user.Text, auth, strings.TrimSpace(keyPath.Text), hostKey
		env.Serial, env.Image, env.Container, env.Memory, env.CPUs, env.Options, env.Command = serial.Text, image.Text, "", memory.Text, cpus.Text, options.Text, command.Text
		if !fresh {
			env.Container = strings.TrimSpace(box.Text)
			if kind == testenv.Docker && env.Container == "" {
				return testenv.Input{}, fmt.Errorf("Enter the container's name")
			}
		}
		if source.local && strings.HasPrefix(env.KeyPath, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				env.KeyPath = filepath.Join(home, env.KeyPath[2:])
			}
		}
		env.Notes, env.Before, env.After, env.NoApproval = notes.Text, before.Text, after.Text, noApproval
		env.Port = 22
		for _, field := range []struct {
			entry *widget.Entry
			into  *int
			what  string
		}{{port, &env.Port, "The port"}, {slots, &env.Slots, "“At once”"}, {minutes, &env.Minutes, "A turn"}, {limit, &env.MaxMinutes, "The limit"}} {
			text := strings.TrimSpace(field.entry.Text)
			if text == "" {
				if field.entry != port {
					*field.into = 0
				}
				continue
			}
			value, err := strconv.Atoi(text)
			if err != nil || value < 1 {
				return testenv.Input{}, fmt.Errorf("%s must be a whole number, 1 or more", field.what)
			}
			*field.into = value
		}
		return testenv.Input{Environment: env, Secrets: testenv.Secrets{Password: password.Text, Passphrase: passphrase.Text},
			Keep: existing != nil && password.Text == "" && passphrase.Text == ""}, env.Check()
	}

	test := newRow("Test", nil, styleOutline, nil)
	test.onTap = func() {
		input, err := draft()
		if err != nil {
			say(err.Error())
			return
		}
		test.Disable()
		ui.testEnvironment(source, input, say, func(tested testenv.Input, result testenv.TestResult, err error) {
			test.Enable()
			if err != nil {
				say(err.Error())
				return
			}
			hostKey, original.System = tested.Environment.HostKey, tested.Environment.System
			say(result.Detail)
		})
	}
	save := newRow("Save", nil, stylePrimary, nil)
	save.onTap = func() {
		input, err := draft()
		if err != nil {
			say(err.Error())
			return
		}
		save.Disable()
		go func() {
			ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
			defer cancel()
			err := source.call(ctx, "POST", "/api/environments/save", input, nil)
			fyne.Do(func() {
				save.Enable()
				if err != nil {
					say(err.Error())
					return
				}
				ui.prefs.back()
				ui.environmentsChanged()
			})
		}()
	}
	ui.prefs.push(settingsFrame{
		content: container.NewVBox(ui.prefs.pageTitle(title, environmentsPage, nil),
			card(settingRow("Name", "How you and the agents call it.", sized(300, name)), settingRow("Kind", "", sized(300, kindPick.row))),
			sectionTitle("How to reach it"), fields,
			sectionTitle("Turns"),
			card(settingRow("Minutes", "How long a turn lasts, and the most an agent can ask for.", container.NewHBox(sized(147, minutes), sized(147, limit))),
				settingStack("Notes for the agent", "It reads them when its turn starts.", notes),
				settingRow("Run without asking", "The agent's commands there skip the chat's approval mode. For a machine you can lose.", newToggle(noApproval, func(on bool) { noApproval = on }))),
			sectionTitle("Around each turn"),
			card(settingRow("Before", "A command run on "+source.where+", such as starting a VM or going back to a snapshot.", sized(300, before)),
				settingRow("After", "", sized(300, after)))),
		actions: []fyne.CanvasObject{statusBox, newRow("Cancel", nil, styleOutline, func() { ui.prefs.back() }), test, save},
	})
}

// findDevices fills the Android field with a device adb sees.
func (ui *desktopUI) findDevices(source environmentSource, anchor *tapRow, serial *widget.Entry, say func(string)) {
	anchor.Disable()
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 20*time.Second)
		defer cancel()
		var found environmentDevices
		err := source.call(ctx, "GET", "/api/environments/devices", nil, &found)
		fyne.Do(func() {
			anchor.Enable()
			switch {
			case err != nil:
				say(err.Error())
			case len(found.Devices) == 0:
				say("adb sees no device on " + source.where + ". Plug one in, or enter its network address.")
			case len(found.Devices) == 1:
				serial.SetText(found.Devices[0])
			default:
				var actions []menuAction
				for _, device := range found.Devices {
					actions = append(actions, menuAction{label: device, icon: iconPhone, run: func() { serial.SetText(device) }})
				}
				showMenu(ui.window, anchor, actions)
			}
		})
	}()
}

// projectEnvironmentsAction is the project menu's "Test environments…".
func (ui *desktopUI) projectEnvironmentsAction(target projectTarget, project string) menuAction {
	return menuAction{label: "Test environments…", icon: iconContainer, run: func() { ui.editProjectEnvironments(target, project) }}
}

// editProjectEnvironments chooses which test environments a project's
// agents may use, among those of the 1loop that runs them.
func (ui *desktopUI) editProjectEnvironments(target projectTarget, project string) {
	title := "Test environments · " + targetProjectName(target, project)
	if target.kind != targetServer {
		key := projectEnvKey(target, project)
		ui.projectEnvironmentsEditor(title, ui.environments.Overview(), ui.environments.Access(key), func() { ui.settings(); ui.prefs.show(environmentsPage) }, func(ids []string) error {
			return ui.environments.SetAccess(key, ids)
		})
		return
	}
	client, err := ui.serverClient(target)
	if err != nil {
		ui.notice(environmentsPage, err.Error())
		return
	}
	path := "/api/projects/environments?path=" + url.QueryEscape(project)
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
		defer cancel()
		var access testenv.ProjectAccess
		var overview testenv.Overview
		err := client.json(ctx, "GET", path, nil, &access)
		if err == nil {
			err = client.json(ctx, "GET", "/api/environments", nil, &overview)
		}
		fyne.Do(func() {
			if err != nil {
				ui.notice(environmentsPage, "This server has no test environments (update it): "+err.Error())
				return
			}
			ui.projectEnvironmentsEditor(title, overview, access.Environments, func() { ui.settings(); ui.prefs.show(serverPageID(client.address.URL, environmentsPage)) }, func(ids []string) error {
				ctx, cancel := context.WithTimeout(ui.ctx, 30*time.Second)
				defer cancel()
				return client.json(ctx, "POST", path, testenv.ProjectAccess{Environments: ids}, nil)
			})
		})
	}()
}

func (ui *desktopUI) projectEnvironmentsEditor(title string, overview testenv.Overview, chosen []string, manage func(), save func([]string) error) *sheet {
	chosen = slices.Clone(chosen)
	var rows []fyne.CanvasObject
	for _, env := range overview.Environments {
		detail := testenv.KindLabel(env.Kind)
		if env.System != "" && env.Kind != testenv.Android {
			detail += " · " + env.System
		}
		if env.NoApproval {
			detail += " · runs commands without asking"
		}
		rows = append(rows, settingRow(env.Name, detail, newToggle(slices.Contains(chosen, env.ID), func(on bool) {
			chosen = slices.DeleteFunc(chosen, func(id string) bool { return id == env.ID })
			if on {
				chosen = append(chosen, env.ID)
			}
		})))
	}
	if len(rows) == 0 {
		rows = append(rows, settingRow("No test environment yet", "Add a PC, a phone or a container in Settings first.", nil))
	}
	problem := plainFlow("", 12.5, colDanger)
	var dialog *sheet
	body := container.New(layout.NewCustomPaddedVBoxLayout(8), note("What this project's agents may test on. They do not hear of the others."), card(rows...), problem,
		container.NewHBox(newRow("Manage environments…", iconSliders, styleChip, func() { dialog.dismiss(); manage() })))
	apply := newRow("Save", nil, stylePrimary, nil)
	apply.onTap = func() {
		apply.Disable()
		go func() {
			err := save(chosen)
			fyne.Do(func() {
				apply.Enable()
				if err != nil {
					setFlow(problem, err.Error())
					return
				}
				dialog.dismiss()
				ui.environmentsChanged()
			})
		}()
	}
	buttons := []*tapRow{newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }), apply}
	if len(overview.Environments) == 0 {
		buttons = buttons[:1]
	}
	dialog = ui.modal(title, body, 520, nil, buttons...)
	return dialog
}
