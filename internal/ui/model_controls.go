// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	"1loop/assets"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/platform"
)

func (ui *desktopUI) selectedChoice() (agent.ModelChoice, bool) {
	for _, choice := range ui.choices {
		if choice.ID == ui.cfg.Model && choice.Connection.ID == ui.cfg.ConnectionID {
			return choice, true
		}
	}
	return agent.ModelChoice{}, false
}

// modelMenu follows the HTML's “1 · Colonnes”; selecting an account
// updates its models while all three columns stay available.
func (ui *desktopUI) modelMenu() {
	if ui.modelsLoading {
		return
	}
	if ui.model.open != nil {
		ui.model.open.dismiss()
		return
	}
	var accounts []agent.Connection
	catalog := map[string][]string{}
	fillCatalog := func() {
		clear(catalog)
		for _, label := range ui.model.Options {
			choice := ui.choices[label]
			catalog[choice.Connection.ID] = append(catalog[choice.Connection.ID], label)
		}
	}
	fillCatalog()
	for _, account := range ui.connectionsList {
		if account.Enabled {
			accounts = append(accounts, account)
		}
	}
	if len(accounts) == 0 {
		ui.settings()
		return
	}
	lists := [3]*fyne.Container{}
	scrolls := [3]*kineticScroll{}
	columns := make([]fyne.CanvasObject, 3)
	// The speed button sits on the REASONING caption's line: below the
	// effort track, the column has no room left and it would spill out.
	speed := container.NewStack()
	for i, title := range []string{"ACCOUNT", "MODEL", "REASONING"} {
		lists[i] = container.New(layout.NewCustomPaddedVBoxLayout(0))
		var body fyne.CanvasObject = lists[i]
		if i < 2 {
			scrolls[i] = newKineticVScroll(clearOfBar(lists[i]))
			scrolls[i].SetMinSize(fyne.NewSize(0, 276-modelLimitsStripHeight))
			body = scrolls[i]
		}
		caption := textLine(title, 11, colFaint)
		caption.TextStyle = fyne.TextStyle{Bold: true}
		var header fyne.CanvasObject = caption
		if i == 2 {
			header = container.New(captionActionLayout{}, caption, speed)
		}
		column := padded(7, 5, 3, 3, container.NewBorder(padded(0, 8, 9, 9, header), nil, nil, nil, body))
		if i > 0 {
			line := canvas.NewRectangle(colBorderSoft)
			line.SetMinSize(fyne.NewSize(1, 0))
			columns[i] = container.NewBorder(nil, nil, line, nil, column)
		} else {
			columns[i] = column
		}
	}
	strip := container.NewStack()
	menu := newSheet(ui.window.Canvas(), container.New(modelColumnsLayout{}, append(columns, strip)...), 674)
	ctx, cancel := context.WithCancel(ui.ctx)
	menu.menu, menu.columns, menu.anchor = true, true, ui.model.row
	shown := ""
	groups := [3][]*tapRow{}
	values := map[string]agent.AccountLimits{}
	refreshStrip := func() {
		for _, account := range accounts {
			if account.ID == shown {
				strip.Objects = []fyne.CanvasObject{modelLimitsStrip(account, values[account.ID], ui.modelUnavailable[account.ID])}
			}
		}
		strip.Refresh()
	}
	column, cursor := 0, 0
	var update, retry func(string)
	var reasoning *stepSlider
	row := func(title, detail string, icon fyne.Resource, run func()) *tapRow {
		tapRowValue := newRow(title, icon, styleModel, run)
		tapRowValue.detail, tapRowValue.truncate, tapRowValue.badge = detail, true, blankIcon
		return tapRowValue
	}
	mark := func(r *tapRow, selected bool) {
		r.selected = selected
		r.badge = blankIcon
		if selected {
			r.badge = iconCheck
		}
		r.Refresh()
	}
	choose := func(label string) {
		if menu.closing {
			return
		}
		ui.model.SetSelected(label)
		update(ui.cfg.ConnectionID)
	}
	// noLimits: there is nothing to ask for the account's limits now.
	noLimits := func(account agent.Connection) bool {
		problem := ui.modelUnavailable[account.ID]
		return problem == keyNeeded || problem != "" && account.Provider == "vllm"
	}
	// canRetry: the models could not be read, for another reason than the
	// key, which lists them again once it is there.
	canRetry := func(id string) bool { return ui.modelUnavailable[id] != "" && !ui.keyMissing(id) }
	for _, account := range accounts {
		account := account
		r := row(account.Name, agent.ProviderName(account.Provider), modelAccountBadge(account.Provider), func() {
			labels := catalog[account.ID]
			if len(labels) == 0 {
				update(account.ID)
				return
			}
			selected := labels[0]
			for _, label := range labels {
				if ui.choices[label].ID == ui.cfg.Model {
					selected = label
					break
				}
			}
			choose(selected)
		})
		if problem := ui.modelUnavailable[account.ID]; problem != "" {
			r.detail = problem
		}
		values[account.ID] = ui.accountLimits[account.ID]
		if values[account.ID].Checked.IsZero() {
			values[account.ID] = agent.AccountLimits{Note: "Loading limits…"}
		}
		if noLimits(account) {
			values[account.ID] = agent.AccountLimits{Note: r.detail}
		}
		groups[0] = append(groups[0], r)
		lists[0].Add(container.New(modelAccountLayout{}, r))
	}
	update = func(accountID string) {
		if shown != accountID {
			shown = accountID
			groups[1] = nil
			lists[1].RemoveAll()
			// Models come sorted by family, newest first; each family gets a
			// caption once the account has more than one.
			labels := catalog[shown]
			grouped := slices.ContainsFunc(labels, func(label string) bool {
				return agent.FamilyOf(ui.choices[label]).Name != agent.FamilyOf(ui.choices[labels[0]]).Name
			})
			family := ""
			for _, label := range labels {
				label := label
				choice := ui.choices[label]
				if name := agent.FamilyOf(choice).Name; grouped && name != family {
					family = name
					lists[1].Add(modelFamilyCaption(name, len(groups[1]) == 0))
				}
				r := row(choice.Name, choice.ID, nil, func() { choose(label) })
				groups[1] = append(groups[1], r)
				lists[1].Add(r)
			}
			scrolls[1].ScrollToTop()
			if len(groups[1]) == 0 {
				problem := ui.modelUnavailable[shown]
				if problem == keyNeeded {
					lists[1].Add(padded(7, 7, 9, 9, ui.keyNeededNote(shown, menu.dismiss)))
				} else if canRetry(shown) {
					lists[1].Add(padded(7, 7, 9, 9, ui.modelsFailedNote(problem, ui.modelRetries[shown], func() { retry(accountID) })))
				} else if problem != "" {
					lists[1].Add(padded(7, 7, 9, 9, note(problem)))
				} else {
					lists[1].Add(padded(7, 7, 9, 9, note("No models selected in settings.")))
				}
			}
		}
		refreshStrip()
		for i, r := range groups[0] {
			mark(r, accounts[i].ID == shown)
		}
		for i, r := range groups[1] {
			mark(r, ui.choices[catalog[shown][i]].ID == ui.cfg.Model)
		}
		groups[2] = nil
		lists[2].RemoveAll()
		choice, ok := ui.selectedChoice()
		disabled := !ok || shown != ui.cfg.ConnectionID || len(choice.Efforts) == 0
		efforts := choice.Efforts
		if len(efforts) == 0 {
			efforts = agent.EffortOrder[2:]
		}
		index := slices.Index(efforts, ui.cfg.Effort)
		if disabled || index < 0 {
			index = 0
		}
		title := textLine(agent.EffortLabel(efforts[index]), 18, colAmber)
		title.Alignment, title.TextStyle = fyne.TextAlignCenter, fyne.TextStyle{Bold: true}
		about := textLine(fitText(choiceEffortAbout(choice, efforts[index]), 12, fyne.TextStyle{}, 180), 12, colMuted)
		about.Alignment = fyne.TextAlignCenter
		if disabled {
			title.Text, about.Text = "None", "No reasoning"
			title.Color, about.Color = colFaint, colFaint
		}
		reasoning = newStepSlider(len(efforts), index, func(index int) {
			if menu.closing {
				return
			}
			ui.cfg.Effort = efforts[index]
			ui.selectModel(choice)
			title.Text, about.Text = agent.EffortLabel(ui.cfg.Effort), fitText(choiceEffortAbout(choice, ui.cfg.Effort), 12, fyne.TextStyle{}, 180)
			title.Refresh()
			about.Refresh()
			for i, label := range groups[2] {
				label.accent = i == index
				label.Refresh()
			}
		})
		reasoning.disabled = disabled
		controls := []fyne.CanvasObject{reasoning}
		for i, effort := range efforts {
			i := i
			r := newRow(agent.EffortLabel(effort), nil, styleChip, func() { reasoning.set(i) })
			r.size, r.truncate, r.accent = 12, true, !disabled && i == index
			if disabled {
				r.Disable()
			}
			groups[2] = append(groups[2], r)
			controls = append(controls, r)
		}
		lists[2].Add(padded(10, 3, 6, 6, container.New(layout.NewCustomPaddedVBoxLayout(3), title, about)))
		lists[2].Add(padded(14, 9, 5, 5, container.New(modelReasoningLayout{}, controls...)))
		speed.Objects = nil
		if ok && shown == ui.cfg.ConnectionID && len(choice.ServiceTiers) > 0 {
			speed.Objects = []fyne.CanvasObject{ui.speedToggle(choice)}
		}
		speed.Refresh()
		menu.items = groups[column]
		menu.active = -1
	}
	retry = func(accountID string) {
		for _, account := range accounts {
			if account.ID == accountID {
				ui.retryModels(account)
			}
		}
		shown = "" // its models' column again, with the retry
		update(accountID)
	}
	ui.modelMenuListed = func(accountID string) {
		if menu.closing {
			return
		}
		fillCatalog()
		for i, account := range accounts {
			if account.ID != accountID {
				continue
			}
			groups[0][i].detail = agent.ProviderName(account.Provider)
			if problem := ui.modelUnavailable[accountID]; problem != "" {
				groups[0][i].detail = problem
			} else {
				ui.loadAccountLimits(ctx, menu, account, func(limits agent.AccountLimits) {
					values[accountID] = limits
					refreshStrip()
				})
			}
		}
		at := shown
		shown = "" // the lists changed under it
		update(at)
	}
	menu.onKey = func(e *fyne.KeyEvent) bool {
		if column == 2 && reasoning.key(e) {
			return true
		}
		switch e.Name {
		case fyne.KeyLeft:
			column, cursor = (column+2)%3, 0
		case fyne.KeyRight, fyne.KeyTab:
			column, cursor = (column+1)%3, 0
		case fyne.KeyDown:
			cursor++
		case fyne.KeyUp:
			cursor--
		case fyne.KeyReturn, fyne.KeyEnter, fyne.KeySpace:
			if column == 2 {
				return true
			}
			if n := len(groups[column]); n > 0 {
				groups[column][(cursor%n+n)%n].Tapped(nil)
			} else if column == 1 && canRetry(shown) {
				retry(shown)
			}
			return true
		default:
			return false
		}
		if column == 2 {
			menu.items, menu.active = groups[2], -1
			return true
		}
		if n := len(groups[column]); n > 0 {
			cursor = (cursor%n + n) % n
			menu.items = groups[column]
			menu.highlight(cursor)
			item, scroll := groups[column][cursor], scrolls[column]
			y := item.Position().Y
			if column == 0 {
				y = lists[0].Objects[cursor].Position().Y
			}
			if y < scroll.Offset.Y {
				scroll.ScrollToOffset(fyne.NewPos(0, y))
			} else if bottom := y + item.Size().Height; bottom > scroll.Offset.Y+scroll.Size().Height {
				scroll.ScrollToOffset(fyne.NewPos(0, bottom-scroll.Size().Height))
			}
		}
		return true
	}
	menu.onClosed = func() {
		cancel()
		if ui.tips != nil {
			ui.tips.hide()
		}
		if ui.model.open == menu {
			ui.model.open, ui.modelMenuListed = nil, nil
			ui.model.setOpen(false)
		}
	}
	initial := ui.cfg.ConnectionID
	if conn, ok := ui.keyNeededConnection(); ok && ui.cfg.Model == "" {
		initial = conn.ID // what stands between the user and a model
	}
	if !slices.ContainsFunc(accounts, func(conn agent.Connection) bool { return conn.ID == initial }) {
		initial = accounts[0].ID
	}
	update(initial)
	ui.model.open = menu
	ui.model.setOpen(true)
	menu.Show()
	ui.window.Canvas().Focus(menu)
	for _, account := range accounts {
		account := account
		if noLimits(account) {
			continue
		}
		ui.loadAccountLimits(ctx, menu, account, func(limits agent.AccountLimits) {
			values[account.ID] = limits
			refreshStrip()
		})
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fyne.Do(func() {
					if ctx.Err() != nil || ui.model.open != menu || menu.closing {
						return
					}
					for _, account := range accounts {
						// Do not blindly poll Antigravity while the menu stays open;
						// opening the menu already refreshes it (with anti-spam).
						if noLimits(account) || account.Provider == "antigravity" {
							continue
						}
						ui.loadAccountLimits(ctx, menu, account, func(limits agent.AccountLimits) {
							values[account.ID] = limits
							refreshStrip()
						})
					}
				})
			}
		}
	}()

}

// modelsFailedNote is the model picker's line for a connection whose models
// could not be read, with a button to ask for them again.
func (ui *desktopUI) modelsFailedNote(problem string, retrying bool, retry func()) fyne.CanvasObject {
	again := newRow("Retry", iconReload, styleOutline, retry)
	if retrying {
		again.text = "Retrying…"
		again.Disable()
	}
	return container.New(noteActionLayout{}, note(problem), again)
}

// noteActionLayout puts a button under a text of any length: the text takes
// the width first, which gives how many lines it has.
type noteActionLayout struct{}

func (noteActionLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	text, action := objects[0].MinSize(), objects[1].MinSize()
	return fyne.NewSize(fyne.Max(text.Width, action.Width), text.Height+4+action.Height)
}

func (noteActionLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	objects[0].Move(fyne.NewPos(0, 0))
	objects[0].Resize(fyne.NewSize(size.Width, objects[0].MinSize().Height))
	height := objects[0].MinSize().Height // wrapped at this width
	objects[0].Resize(fyne.NewSize(size.Width, height))
	objects[1].Move(fyne.NewPos(8, height+4))
	objects[1].Resize(objects[1].MinSize())
}

// speedToggle is the speed the ChatGPT plan offers for the model, as one
// bolt button: each tap moves to the next speed, Standard then its tiers
// (Fast, Ultrafast…), then Standard again. Absent when the plan offers none.
func (ui *desktopUI) speedToggle(choice agent.ModelChoice) fyne.CanvasObject {
	standard := ""
	if choice.DefaultServiceTier != "" {
		standard = agent.StandardTier
	}
	ids, names := []string{standard}, []string{"Standard"}
	for _, tier := range choice.ServiceTiers {
		ids, names = append(ids, tier.ID), append(names, tier.Name)
	}
	current := agent.TierFor(choice, ui.cfg.ServiceTier)
	if current == "" {
		current = choice.DefaultServiceTier
	}
	index := max(0, slices.Index(ids, current))
	var row *tapRow
	row = newRow(names[index], iconBolt, styleChip, func() {
		index = (index + 1) % len(ids)
		ui.cfg.ServiceTier = ids[index]
		if ui.current != nil {
			ui.current.Config.ServiceTier = ids[index]
		}
		row.text, row.accent = names[index], index > 0
		row.Refresh()
		ui.showModelTrailing(choice, ui.cfg)
		ui.save()
		ui.remote.metaChanged(ui.current)
	})
	row.size, row.accent = 12, index > 0
	return row
}

// captionActionLayout puts a column's action at the end of its caption's
// line, centered on it, without making the line taller.
type captionActionLayout struct{}

func (captionActionLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return objects[0].MinSize()
}

func (captionActionLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	objects[0].Resize(size)
	action := objects[1].MinSize()
	objects[1].Move(fyne.NewPos(size.Width-action.Width, (size.Height-action.Height)/2))
	objects[1].Resize(action)
}

// modelTrailing is what follows the model's name in the composer: its
// effort and, when not the standard, its speed.
func modelTrailing(choice agent.ModelChoice, cfg agent.Config) string {
	var parts []string
	if len(choice.Efforts) > 0 {
		parts = append(parts, agent.EffortLabel(cfg.Effort))
	}
	if name := agent.TierName(choice, cfg.ServiceTier); name != "" && cfg.ServiceTier != agent.StandardTier {
		parts = append(parts, name)
	}
	return strings.Join(parts, " · ")
}

// showModelTrailing shows this computer's effort and speed after the model's
// name on the composer's chip, except while the window shows a server's
// chat: that chip is the server's (remoteDesktop.showModel), and a change
// made here, or from the phone, must not write over it (#581).
func (ui *desktopUI) showModelTrailing(choice agent.ModelChoice, cfg agent.Config) {
	if ui.server != nil {
		return
	}
	ui.model.row.SetTrailing(modelTrailing(choice, cfg))
}

type modelColumnsLayout struct{}

func (modelColumnsLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(420, 320) }
func (modelColumnsLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	x := float32(0)
	for i, weight := range []float32{240, 220, 214} {
		width := size.Width * weight / 674
		objects[i].Move(fyne.NewPos(x, 0))
		height := size.Height
		if i < 2 {
			height -= modelLimitsStripHeight
		}
		objects[i].Resize(fyne.NewSize(width, height))
		x += width
	}
	objects[3].Move(fyne.NewPos(0, size.Height-modelLimitsStripHeight))
	objects[3].Resize(fyne.NewSize(size.Width*460/674, modelLimitsStripHeight))
}

type modelReasoningLayout struct{}

func (modelReasoningLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(130, 202)
}

func (modelReasoningLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	slider := objects[0].(*stepSlider)
	width := fyne.Min(90, fyne.Max(0, size.Width-sliderWidth-18))
	x := (size.Width - sliderWidth - 18 - width) / 2
	y := (size.Height - 202) / 2
	slider.Move(fyne.NewPos(x, y))
	slider.Resize(fyne.NewSize(sliderWidth, 202))
	height := fyne.Min(26, slider.span()/fyne.Max(1, float32(slider.steps-1)))
	for i, label := range objects[1:] {
		label.Move(fyne.NewPos(x+sliderWidth+18, y+slider.stopY(float32(i))-height/2))
		label.Resize(fyne.NewSize(width, height))
	}
}

// modelFamilyCaption heads a family's models in the picker (GPT, Claude Opus…).
func modelFamilyCaption(name string, first bool) fyne.CanvasObject {
	caption := textLine(name, 11, colMuted)
	caption.TextStyle = fyne.TextStyle{Bold: true}
	top := float32(8)
	if first {
		top = 0
	}
	return padded(top, 0, 9, 9, caption)
}

func modelAccountBadge(provider string) fyne.Resource {
	switch provider {
	case "openai", "claudecode", "antigravity", "openrouter", "vllm":
		data, _ := assets.Artwork.ReadFile("provider-" + provider + ".svg")
		return fyne.NewStaticResource("1loop-account-"+provider+".svg", data)
	default:
		return iconPlug
	}
}

func modelEffortAbout(effort string) string {
	return map[string]string{
		"none":    "No reasoning",
		"enabled": "Reasoning enabled",
		"minimal": "Answers at once",
		"low":     "Quick, light checks",
		"medium":  "Balanced",
		"high":    "Thinks it through",
		"xhigh":   "Slow and thorough",
		"max":     "As deep as it goes",
	}[effort]
}

func nearestModelEffort(choice agent.ModelChoice, wanted string) string {
	if len(choice.Efforts) == 0 {
		return ""
	}
	if wanted == "" {
		wanted = choice.DefaultEffort
		if wanted == "" {
			wanted = "medium"
		}
	}
	at := slices.Index(agent.EffortOrder, wanted)
	best, distance := choice.DefaultEffort, len(agent.EffortOrder)+1
	for _, effort := range choice.Efforts {
		delta := slices.Index(agent.EffortOrder, effort) - at
		if delta < 0 {
			delta = -delta
		}
		if delta < distance {
			best, distance = effort, delta
		}
	}
	return best
}

// updateApprovalControl shows the approval mode on the composer's button.
func (ui *desktopUI) updateApprovalControl() {
	if ui.approvalControl == nil {
		return
	}
	mode := agent.ApprovalFor(ui.approvalMode, ui.cfg)
	if ui.server != nil {
		mode = ui.server.approvalMode
	}
	ui.approvalControl.icon = iconShield
	ui.approvalControl.danger = mode == "yolo"
	ui.approvalControl.SetText("Approval required")
	switch mode {
	case "yolo":
		ui.approvalControl.icon = iconBolt
		ui.approvalControl.SetText("YOLO mode")
	case "auto":
		ui.approvalControl.icon = iconShieldCheck
		ui.approvalControl.SetText("Auto mode")
	}
	if ui.controls != nil {
		ui.controls.Refresh()
	}
	ui.remote.settingsChanged()
}

func (ui *desktopUI) approvalMenu() {
	set := func(mode string) func() {
		return func() {
			platform.Devf("ui", "approval mode %s", mode)
			ui.approvalMode = mode
			ui.updateApprovalControl()
			ui.save()
		}
	}
	mode := agent.ApprovalFor(ui.approvalMode, ui.cfg)
	actions := []menuAction{{label: "Approval required", detail: "Ask before each command and edit", icon: iconShield,
		checked: mode == "approval", run: set("approval")}}
	autoDetail := "Codex's review approves safe actions, asks you for risky ones"
	if ui.cfg.Provider == "claudecode" {
		autoDetail = "Claude Code runs what it judges safe"
	}
	if agent.AutoModeOffered(ui.cfg) {
		actions = append(actions, menuAction{label: "Auto mode", detail: autoDetail, icon: iconShieldCheck,
			checked: mode == "auto", run: set("auto")})
	}
	actions = append(actions, menuAction{label: "YOLO mode", detail: "Run commands and edits automatically", icon: iconBolt,
		checked: mode == "yolo", run: set("yolo")})
	showMenu(ui.window, ui.approvalControl, actions)
}

func choiceEffortAbout(choice agent.ModelChoice, effort string) string {
	if about := choice.DefaultAbout(effort); about != "" {
		return about
	}
	return modelEffortAbout(effort)
}
