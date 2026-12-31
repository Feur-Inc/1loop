// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"cmp"
	"context"
	"errors"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

var (
	iconClock = lineIcon("clock", `<circle cx="8" cy="8" r="5.5"/><path d="M8 5v3.2l2.2 1.4"/>`)
	iconGrip  = lineIcon("grip", `<path d="M6 4h.01M10 4h.01M6 8h.01M10 8h.01M6 12h.01M10 12h.01" stroke-width="2.4"/>`)
)

// resumeSource is where Automatic resumption is read and saved: this
// computer (resumeHere), or a server (resumeSettings of remoteDesktop).
type resumeSource struct {
	policy   func() *agent.AutoResume // nil until it is first saved
	models   func() []resumeModel     // the ones a chat may go on with, in the picker's order
	accounts func() []resumeAccount   // the enabled connections
	// watch reads what is left on the accounts, and calls show on the
	// interface's thread each time it knows more, until ctx ends.
	watch func(ctx context.Context, show func())
	// old says a server does not know the accounts and waits of a plan.
	old  func() bool
	save func(policy agent.AutoResume, done func(error))
}

// resumeModel is a model a chat may go on with.
type resumeModel struct {
	label, name string // in the picker, and on its row
	account, id string
	efforts     []string
}

// resumeAccount is a connection that may take over from another.
type resumeAccount struct {
	id, name, provider string
	limits             agent.AccountLimits
}

func (source resumeSource) account(id string) string {
	for _, account := range source.accounts() {
		if account.id == id {
			return account.name
		}
	}
	return ""
}

// interchangeable are the accounts that can take over from another one: the
// same provider offers the same model on both.
func (source resumeSource) interchangeable() []resumeAccount {
	providers := map[string]string{}
	accounts := source.accounts()
	for _, account := range accounts {
		providers[account.id] = account.provider
	}
	offered := map[string]map[string]bool{} // provider and model, to its accounts
	for _, model := range source.models() {
		if provider := providers[model.account]; provider != "" && model.id != "default" {
			key := provider + "\x00" + model.id
			if offered[key] == nil {
				offered[key] = map[string]bool{}
			}
			offered[key][model.account] = true
		}
	}
	shared := map[string]bool{}
	for _, ids := range offered {
		if len(ids) > 1 {
			for id := range ids {
				shared[id] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(accounts), func(account resumeAccount) bool { return !shared[account.id] })
}

// resumeHere is this computer's Automatic resumption.
func (ui *desktopUI) resumeHere() resumeSource {
	return resumeSource{
		policy: func() *agent.AutoResume { return ui.autoResume },
		models: func() []resumeModel {
			var models []resumeModel
			for _, label := range ui.model.Options {
				if choice, ok := ui.choices[label]; ok {
					models = append(models, resumeModel{label: label, name: choice.Display(), account: choice.Connection.ID, id: choice.ID, efforts: choice.Efforts})
				}
			}
			return models
		},
		accounts: func() []resumeAccount {
			var accounts []resumeAccount
			for _, conn := range ui.connectionsList {
				if conn.Enabled {
					accounts = append(accounts, resumeAccount{conn.ID, conn.Name, conn.Provider, ui.accountLimits[conn.ID]})
				}
			}
			return accounts
		},
		watch: func(ctx context.Context, show func()) {
			for _, conn := range ui.connectionsList {
				if conn.Enabled && agent.SubscriptionLimits(conn.Provider) {
					go func() {
						if _, err := ui.resumeLimits(ctx, conn.ID); err == nil {
							fyne.Do(show)
						}
					}()
				}
			}
		},
		old: func() bool { return false },
		save: func(policy agent.AutoResume, done func(error)) {
			ui.autoResume = &policy
			ui.save()
			ui.remote.settingsChanged()
			done(nil)
		},
	}
}

// resumeSettings is the server's Automatic resumption: its own models and
// accounts, saved on it.
func (remote *remoteDesktop) resumeSettings() resumeSource {
	return resumeSource{
		policy: func() *agent.AutoResume { return remote.autoResume },
		models: func() []resumeModel {
			var models []resumeModel
			for _, model := range remote.models {
				item := resumeModel{label: model.Label, name: model.Name, account: model.Account, id: model.ID}
				for _, effort := range model.Efforts {
					item.efforts = append(item.efforts, effort.Value)
				}
				models = append(models, item)
			}
			return models
		},
		accounts: func() []resumeAccount {
			var accounts []resumeAccount
			for _, account := range remote.accounts {
				accounts = append(accounts, resumeAccount{account.ID, account.Name, account.Provider, remote.limits.of(account.ID)})
			}
			return accounts
		},
		watch: remote.watchLimits,
		old:   func() bool { return !remote.resumePlan },
		save: func(policy agent.AutoResume, done func(error)) {
			sent := remote.act("/api/auto-resume", map[string]any{"policy": policy}, remoteAction{key: "auto-resume", done: func(err error) {
				if err == nil {
					remote.autoResume = &policy
				}
				done(err)
			}})
			if !sent {
				done(errors.New("The server is still saving the last change."))
			}
		},
	}
}

// resumeRow is the Automatic resumption row of source's settings.
func (ui *desktopUI) resumeRow(source resumeSource) fyne.CanvasObject {
	enabled := func() bool { policy := source.policy(); return policy != nil && policy.Enabled }
	toggle := newToggle(enabled(), nil)
	configure := func() { ui.configureAutoResume(source, func() { toggle.set(enabled()) }) }
	toggle.onChange = func(on bool) {
		source.save(source.policy().Turned(on), func(err error) {
			toggle.set(enabled())
			if err != nil {
				ui.notice("Automatic resumption", err.Error())
			}
		})
	}
	return settingRow("Automatic resumption", "Goes on after a usage limit: another account, another model, or a wait.",
		container.New(layout.NewCustomPaddedHBoxLayout(14), container.NewCenter(toggle), newRow("Configure…", nil, styleOutline, configure)))
}

// The choices of the plan's pickers. A value set elsewhere gets an entry of
// its own (numberPicker).
const (
	accountsOff   = "Off"
	accountsOrder = "In order"
	accountsShare = "Share the work"
	waitAlways    = "Always"
	waitNever     = "Never"
)

// numberPicker chooses a number: first is what the zero reads as, name
// how another reads, last an optional entry of its own.
func (ui *desktopUI) numberPicker(first, last string, values []int, name func(int) string, value int, changed func(value int, last bool)) *picker {
	control := newPicker(ui.window, first, styleField, nil)
	if value != 0 && !slices.Contains(values, value) {
		values = append(slices.Clone(values), value)
		slices.Sort(values)
	}
	control.Options = []string{first}
	byName := map[string]int{first: 0}
	for _, n := range values {
		control.Options = append(control.Options, name(n))
		byName[name(n)] = n
	}
	if last != "" {
		control.Options = append(control.Options, last)
	}
	control.SetSelected(first)
	if value != 0 {
		control.SetSelected(name(value))
	}
	control.onChanged = func(selected string) { changed(byName[selected], last != "" && selected == last) }
	return control
}

// spanText is a number of minutes as people say it.
func spanText(minutes int) string {
	switch {
	case minutes%1440 == 0 && minutes > 1440:
		return strconv.Itoa(minutes/1440) + " days"
	case minutes%1440 == 0:
		return "1 day"
	case minutes%60 == 0:
		return strconv.Itoa(minutes/60) + " h"
	}
	return strconv.Itoa(minutes) + " min"
}

// configureAutoResume edits what a usage limit does to a run, for every
// conversation of source. The window reads as the run does, from the top at
// each limit: the user's other accounts, then other models, then the wait.
// saved runs once it is saved.
func (ui *desktopUI) configureAutoResume(source resumeSource, saved func()) {
	policy := agent.DefaultAutoResume()
	waitFirst := false // an older server follows the steps in their order
	if current := source.policy(); current != nil {
		waitFirst = current.Plan == nil && len(current.Steps) > 0 && current.Steps[0].Action == "wait"
		policy = current.Upgrade(nil)
	}
	plan, models, waits := *policy.Plan, policy.Models(), policy.Waits()
	old := source.old()

	// Every account that can take over, the ones in use first, in their order.
	accounts := source.interchangeable()
	used := map[string]bool{}
	for _, id := range plan.Accounts {
		used[id] = true
	}
	rank := func(account resumeAccount) int {
		if at := slices.Index(plan.Accounts, account.id); at >= 0 {
			return at
		}
		return len(plan.Accounts)
	}
	slices.SortStableFunc(accounts, func(a, b resumeAccount) int { return rank(a) - rank(b) })
	mode := accountsOff
	switch {
	case len(plan.Accounts) > 1 && plan.Share:
		mode = accountsShare
	case len(plan.Accounts) > 1:
		mode = accountsOrder
	}

	result := func() agent.AutoResume {
		next := agent.AutoResume{Enabled: policy.Enabled, Steps: append([]agent.ResumeStep{}, models...)}
		if waits && waitFirst {
			next.Steps = slices.Insert(next.Steps, 0, agent.ResumeStep{Action: "wait"})
		} else if waits {
			next.Steps = append(next.Steps, agent.ResumeStep{Action: "wait"})
		}
		kept := plan
		if len(accounts) < 2 { // nothing to choose from (render): as it was
			next.Plan = &kept
			return next
		}
		kept.Accounts, kept.Share = nil, mode == accountsShare
		if mode != accountsOff {
			for _, account := range accounts {
				if used[account.id] {
					kept.Accounts = append(kept.Accounts, account.id)
				}
			}
		}
		next.Plan = &kept
		return next
	}

	problem := note("")
	problem.Hide()
	say := func(text string) { problem.SetText(text); problem.Hidden = text == ""; problem.Refresh() }
	summary := plainFlow("", 12.5, colMuted)
	accountsBox, modelsBox, waitBox := container.NewVBox(), container.NewVBox(), container.NewVBox()
	var render func()
	accountList := newStepList(func(from, to int) { accounts = moved(accounts, from, to); render() })
	modelList := newStepList(func(from, to int) { models = moved(models, from, to); render() })
	body := container.New(layout.NewCustomPaddedVBoxLayout(0))
	scroll := newKineticVScroll(clearOfBar(body))
	var dialog *sheet

	modePicker := newPicker(ui.window, accountsOff, styleField, nil)
	modePicker.Options = []string{accountsOff, accountsOrder, accountsShare}
	modePicker.Details = map[string]string{
		accountsOff:   "A chat stays on its account",
		accountsOrder: "The next one takes over, then the first again",
		accountsShare: "The one with the most left, chat by chat",
	}
	modePicker.SetSelected(mode)
	modePicker.onChanged = func(selected string) {
		if mode = selected; mode != accountsOff && len(result().Plan.Accounts) < 2 {
			for _, account := range accounts {
				used[account.id] = true
			}
		}
		render()
	}
	early := ui.numberPicker("When it is empty", "", []int{5, 10, 20, 30}, func(n int) string { return "At " + strconv.Itoa(n) + " % left" }, plan.Early,
		func(value int, _ bool) { plan.Early = value; render() })
	patience := ui.numberPicker("At once", "", []int{15, 60, 180, 300, 1440}, func(n int) string { return "Over " + spanText(n) + " to wait" }, plan.Patience,
		func(value int, _ bool) { plan.Patience = value; render() })
	back := newToggle(!plan.Stay, func(on bool) { plan.Stay = !on; render() })
	wait := ui.numberPicker(waitAlways, waitNever, []int{60, 300, 1440}, func(n int) string { return "Up to " + spanText(n) }, plan.MaxWait,
		func(value int, never bool) { waits, plan.MaxWait = !never, value; render() })
	if !waits {
		wait.Selected = waitNever
		wait.refresh()
	}
	add := newRow("Add a model", iconPlus, styleOutline, func() {
		offered := source.models()
		switch {
		case len(models) >= 16:
			say("Use at most 16 other models.")
		case len(offered) == 0:
			say("No model is available.")
		default:
			ui.addResumeModel(offered, func(step agent.ResumeStep) {
				if slices.Contains(models, step) {
					say("This model is already in the list.")
					return
				}
				models = append(models, step)
				say("")
				render()
			})
		}
	})

	field := func(control *picker) fyne.CanvasObject { return sized(200, control.row) }
	render = func() {
		// 1. The accounts.
		accountList.clear()
		var rows []fyne.CanvasObject
		switch {
		case old:
			rows = append(rows, settingRow("Use my other accounts", "Update this server to choose its accounts and waits here.", nil))
		case len(accounts) < 2:
			rows = append(rows, settingRow("Use my other accounts", "Connect a second account of the same provider, such as two Claude accounts, to use this.", nil))
		default:
			rows = append(rows, settingRow("Use my other accounts", "Same model and same reasoning, on another account.", field(modePicker)))
			if mode != accountsOff {
				rows = append(rows, settingRow("Change account", "Between two messages, before a limit cuts one off.", field(early)))
			}
		}
		accountsBox.Objects = []fyne.CanvasObject{card(rows...)}
		if mode != accountsOff && len(accounts) > 1 && !old {
			for i, account := range accounts {
				accountList.add(newAccountRow(accountList, i, account, used[account.id], func(on bool) { used[account.id] = on; render() }))
			}
			accountsBox.Add(padded(8, 0, 0, 0, accountList.box))
			if len(accounts) > 1 && mode == accountsOrder {
				accountsBox.Add(padded(4, 0, 2, 0, textLine("Drag to change the order.", 12, colFaint)))
			}
		}

		// 2. The other models.
		modelList.clear()
		rows = nil
		if len(models) > 0 && !old {
			rows = append(rows, settingRow("Change model", "A short wait may be better than another model.", field(patience)),
				settingRow("Go back to my model", "As soon as it has usage again, between two steps.", back))
		}
		for i, step := range models {
			modelList.add(newStepRow(modelList, i, iconArrowTurn, &colAmber, source.stepTitle(step), source.stepDetail(step),
				newIconButton(iconTrash, color.NRGBA{}, colMuted, func() {
					models = slices.Delete(slices.Clone(models), i, i+1)
					render()
				}), false))
		}
		modelsBox.Objects = nil
		if len(models) == 0 {
			modelsBox.Add(card(settingRow("Go on with another model", "When none of your accounts has usage left for yours.", add)))
		} else {
			modelsBox.Add(modelList.box)
			modelsBox.Add(padded(8, 8, 0, 0, container.NewHBox(add)))
			if len(rows) > 0 {
				modelsBox.Add(card(rows...))
			}
		}

		// 3. The wait.
		if old {
			waitBox.Objects = []fyne.CanvasObject{card(settingRow("Wait for the reset", "Until the usage comes back.",
				newToggle(waits, func(on bool) { waits = on; render() })))}
		} else {
			waitBox.Objects = []fyne.CanvasObject{card(settingRow("Wait for the reset", "Every time, even the hundredth: the first account back goes on.", field(wait)))}
		}

		summary.setSpans([]span{{text: source.summary(result())}})
		for _, box := range []*fyne.Container{accountsBox, modelsBox, waitBox} {
			box.Refresh()
		}
		// As tall as it needs, while the window has the room: then it scrolls.
		room := ui.window.Canvas().Size().Height - 230
		scroll.SetMinSize(fyne.NewSize(0, max(200, min(body.MinSize().Height, room))))
		if dialog != nil {
			dialog.Refresh()
		}
	}

	enabled := card(settingRowTitled(plainFlow("Continue on its own", 14, colText), "",
		newToggle(policy.Enabled, func(on bool) { policy.Enabled = on; render() })))
	step := func(number, title string) fyne.CanvasObject {
		badge := canvas.NewRectangle(colRaised)
		badge.CornerRadius = rounded(11)
		badge.SetMinSize(fyne.NewSquareSize(22))
		digit := textLine(number, 12, colText)
		digit.TextStyle = fyne.TextStyle{Bold: true}
		heading := textLine(title, 13.5, colText)
		heading.TextStyle = fyne.TextStyle{Bold: true}
		return padded(18, 8, 2, 0, container.New(layout.NewCustomPaddedHBoxLayout(9), container.NewCenter(container.NewStack(badge, container.NewCenter(digit))), container.NewCenter(heading)))
	}
	body.Objects = []fyne.CanvasObject{enabled, padded(10, 0, 4, 4, summary),
		step("1", "Another account"), accountsBox,
		step("2", "Another model"), modelsBox,
		step("3", "Wait"), waitBox}
	render()

	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	save := newRow("Save", nil, stylePrimary, nil)
	save.onTap = func() {
		next := result()
		if mode != accountsOff && len(accounts) > 1 && len(next.Plan.Accounts) < 2 {
			say("Turn on at least two accounts, or choose Off.")
			return
		}
		err := next.Validate()
		if err == nil && next.Enabled && source.summary(next) == nothingChosen { // its other account is gone
			err = errors.New(nothingChosen)
		}
		if err != nil {
			say(err.Error())
			return
		}
		save.Disable() // a server takes a moment to answer
		source.save(next, func(err error) {
			save.Enable()
			if err != nil {
				say(err.Error())
				return
			}
			dialog.dismiss()
			saved()
		})
	}
	ctx, stop := context.WithCancel(ui.ctx)
	dialog = ui.modal("Continue after a usage limit", container.NewBorder(nil, problem, nil, nil, scroll), 660, stop, cancel, save)
	source.watch(ctx, func() {
		if ctx.Err() != nil || accountList.dragging >= 0 {
			return
		}
		for i := range accounts {
			for _, account := range source.accounts() {
				if account.id == accounts[i].id {
					accounts[i].limits = account.limits
				}
			}
		}
		render()
	})
}

// moved is list with the item at from put at to.
func moved[T any](list []T, from, to int) []T {
	item := list[from]
	return slices.Insert(slices.Delete(slices.Clone(list), from, from+1), to, item)
}

// newAccountRow is an account's card: its place, its provider, what is left on
// it, and whether it takes part.
func newAccountRow(list *stepList, index int, account resumeAccount, on bool, changed func(bool)) *stepRow {
	return newStepRow(list, index, modelAccountBadge(account.provider), nil, account.name, accountLeft(account, time.Now()), newToggle(on, changed), !on)
}

// accountLeft says what is left on an account: its two tightest windows, or
// when it comes back.
func accountLeft(account resumeAccount, now time.Time) string {
	text := agent.ProviderName(account.provider)
	// The two with the least left, in the order the provider gives them, so
	// that every account reads the same way.
	tight := slices.Clone(account.limits.Windows)
	slices.SortStableFunc(tight, func(a, b agent.AccountLimitWindow) int { return cmp.Compare(a.Remaining(), b.Remaining()) })
	tight = tight[:min(2, len(tight))]
	for _, window := range account.limits.Windows {
		if !slices.ContainsFunc(tight, func(other agent.AccountLimitWindow) bool { return other.Label == window.Label }) {
			continue
		}
		label := strings.ReplaceAll(window.Label, " · ", " ")
		if window.Remaining() == 0 && window.ResetAt.After(now) {
			layout := "15:04"
			if window.ResetAt.Sub(now) > 20*time.Hour {
				layout = "2 Jan 15:04"
			}
			text += " · " + label + " used up until " + window.ResetAt.Local().Format(layout)
			continue
		}
		text += " · " + label + " " + strconv.Itoa(int(window.Remaining()+.5)) + " % left"
	}
	return text
}

const nothingChosen = "Choose at least one thing to do below."

// summary says what a setting does, in a sentence or two.
func (source resumeSource) summary(policy agent.AutoResume) string {
	if !policy.Enabled {
		return "Off: a chat stops when it meets a usage limit."
	}
	var steps []string
	var names []string
	for _, id := range policy.Plan.Accounts {
		if name := source.account(id); name != "" { // else gone or off
			names = append(names, name)
		}
	}
	switch {
	case len(names) < 2:
	case policy.Plan.Share:
		steps = append(steps, "shares the work between "+listed(names, "and"))
	default:
		steps = append(steps, "goes on with the same model on "+listed(names, "then"))
	}
	if models := policy.Models(); len(models) > 0 {
		names = nil
		for _, step := range models {
			name := source.modelName(step)
			if slices.ContainsFunc(source.interchangeable(), func(account resumeAccount) bool { return account.id == step.ConnectionID }) {
				name, _, _ = strings.Cut(name, " · ") // the account says more than its provider
				name += " on " + source.account(step.ConnectionID)
			}
			names = append(names, name)
		}
		text := "changes to " + listed(names, "then")
		if policy.Plan.Patience > 0 && policy.Waits() {
			text += " if the wait is over " + spanText(policy.Plan.Patience)
		}
		steps = append(steps, text)
	}
	switch {
	case policy.Waits() && policy.Plan.MaxWait > 0:
		steps = append(steps, "waits for the reset if that is within "+spanText(policy.Plan.MaxWait))
	case policy.Waits():
		steps = append(steps, "waits for the reset, however long and as often as it takes")
	}
	if len(steps) == 0 {
		return nothingChosen
	}
	return "At a usage limit, 1loop " + strings.Join(steps, ", then ") + "."
}

// listed joins names: "A", "A and B", "A, B and C".
func listed(names []string, word string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " " + word + " " + names[last]
}

func (source resumeSource) modelName(step agent.ResumeStep) string {
	for _, model := range source.models() {
		if model.account == step.ConnectionID && model.id == step.Model {
			return model.name
		}
	}
	return step.Model
}

// stepTitle and stepDetail describe another model on its card.
func (source resumeSource) stepTitle(step agent.ResumeStep) string { return source.modelName(step) }

func (source resumeSource) stepDetail(step agent.ResumeStep) string {
	detail := source.account(step.ConnectionID)
	if detail == "" {
		detail = "Account not available"
	}
	if step.Effort != "" {
		detail += " · " + step.Effort + " reasoning"
	}
	if step.Handoff == "summary" {
		return detail + " · conversation summarized"
	}
	return detail + " · conversation sent as is"
}

const (
	stepHeight = 58
	stepGap    = 8
)

// stepList lays the steps out one under the other; the step being dragged
// follows the pointer and the others open the place it would drop into.
type stepList struct {
	box      *fyne.Container
	rows     []*stepRow
	dragging int     // the dragged step, -1 when none
	offset   float32 // how far it moved from its place
	onDrop   func(from, to int)
}

func newStepList(onDrop func(from, to int)) *stepList {
	list := &stepList{box: container.NewWithoutLayout(), dragging: -1, onDrop: onDrop}
	list.box.Layout = stepLayout{list}
	return list
}

func (list *stepList) clear() { list.rows, list.box.Objects = nil, nil }

func (list *stepList) add(row *stepRow) {
	list.rows = append(list.rows, row)
	list.box.Objects = append(list.box.Objects, row)
}

// target is where the dragged step would land.
func (list *stepList) target() int {
	to := list.dragging + int((list.offset+sign(list.offset)*(stepHeight+stepGap)/2)/(stepHeight+stepGap))
	return max(0, min(len(list.rows)-1, to))
}

func sign(value float32) float32 {
	if value < 0 {
		return -1
	}
	return 1
}

func (list *stepList) drag(index int, dy float32) {
	if list.dragging != index {
		list.dragging, list.offset = index, 0
		list.rows[index].setLifted(true)
		// Drawn last: above the steps it passes over.
		list.box.Objects = append(append(append([]fyne.CanvasObject(nil), list.box.Objects[:index]...), list.box.Objects[index+1:]...), list.rows[index])
	}
	list.offset += dy
	relayout(list.box)
}

func (list *stepList) drop() {
	if list.dragging < 0 {
		return
	}
	from, to := list.dragging, list.target()
	list.rows[from].setLifted(false)
	list.dragging, list.offset = -1, 0
	if from != to {
		list.onDrop(from, to)
		return
	}
	relayout(list.box)
}

type stepLayout struct{ list *stepList }

func (layout stepLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(layout.list.rows) == 0 {
		if len(objects) == 0 {
			return fyne.Size{}
		}
		return objects[0].MinSize()
	}
	n := float32(len(layout.list.rows))
	return fyne.NewSize(200, n*stepHeight+(n-1)*stepGap)
}

func (layout stepLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	list := layout.list
	if len(list.rows) == 0 {
		for _, object := range objects {
			object.Move(fyne.NewPos(0, 0))
			object.Resize(size)
		}
		return
	}
	slot := func(i int) float32 { return float32(i) * (stepHeight + stepGap) }
	to := -1
	if list.dragging >= 0 {
		to = list.target()
	}
	for i, row := range list.rows {
		row.Resize(fyne.NewSize(size.Width, stepHeight))
		place := i
		switch {
		case i == list.dragging:
			top := slot(i) + list.offset
			row.Move(fyne.NewPos(0, max(0, min(slot(len(list.rows)-1), top))))
			continue
		case list.dragging >= 0 && i > list.dragging && i <= to:
			place = i - 1
		case list.dragging >= 0 && i < list.dragging && i >= to:
			place = i + 1
		}
		row.Move(fyne.NewPos(0, slot(place)))
	}
}

// stepRow is a card of the list: a grip, its place, what it is, and a control.
// Dragging it anywhere but on the control moves it.
type stepRow struct {
	widget.BaseWidget
	list    *stepList
	index   int
	lifted  bool
	hovered bool
	back    *canvas.Rectangle
	grip    *canvas.Image
	content fyne.CanvasObject
}

// newStepRow makes one; tint colours the icon and its tile, nil keeps a
// logo's own colours. faint greys one that takes no part.
func newStepRow(list *stepList, index int, icon fyne.Resource, tint *color.NRGBA, title, detail string, control fyne.CanvasObject, faint bool) *stepRow {
	row := &stepRow{list: list, index: index, back: canvas.NewRectangle(colSurface)}
	row.back.CornerRadius = rounded(10)
	row.back.StrokeWidth = 1
	row.grip = canvas.NewImageFromResource(tinted(iconGrip, colFaint))
	row.grip.SetMinSize(fyne.NewSquareSize(16))
	number := textLine(strconv.Itoa(index+1), 12, colText)
	number.TextStyle = fyne.TextStyle{Bold: true}
	badge := canvas.NewRectangle(colRaised)
	badge.CornerRadius = rounded(11)
	badge.SetMinSize(fyne.NewSquareSize(22))
	fill := colRaised
	if tint != nil {
		icon, fill = tinted(icon, *tint), withAlpha(*tint, 0.14)
	}
	glyph := canvas.NewImageFromResource(icon)
	glyph.FillMode = canvas.ImageFillContain
	glyph.SetMinSize(fyne.NewSquareSize(16))
	ink := colText
	if faint {
		ink = colMuted
		glyph.Translucency = .5
	}
	tile := canvas.NewRectangle(fill)
	tile.CornerRadius = rounded(8)
	tile.SetMinSize(fyne.NewSquareSize(32))
	text := container.New(layout.NewCustomPaddedVBoxLayout(2), newFitLabel(title, 13.5, ink), newFitLabel(detail, 12, colMuted))
	lead := container.New(layout.NewCustomPaddedHBoxLayout(10), container.NewCenter(row.grip),
		container.NewCenter(container.NewStack(badge, container.NewCenter(number))),
		container.NewCenter(container.NewStack(tile, container.NewCenter(glyph))))
	row.content = padded(0, 0, 10, 14, container.NewBorder(nil, nil, lead, container.NewCenter(control),
		padded(0, 0, 12, 8, container.NewVBox(layout.NewSpacer(), text, layout.NewSpacer()))))
	row.ExtendBaseWidget(row)
	row.paint()
	return row
}

func (row *stepRow) paint() {
	switch {
	case row.lifted:
		row.back.FillColor, row.back.StrokeColor = colRaised, colAmber
	case row.hovered:
		row.back.FillColor, row.back.StrokeColor = colRaised, colBorderHot
	default:
		row.back.FillColor, row.back.StrokeColor = colSurface, colBorder
	}
	ink := colFaint
	if row.hovered || row.lifted {
		ink = colMuted
	}
	row.grip.Resource = tinted(iconGrip, ink)
	row.back.Refresh()
	row.grip.Refresh()
}

func (row *stepRow) setLifted(lifted bool) { row.lifted = lifted; row.paint() }

func (row *stepRow) Dragged(e *fyne.DragEvent) { row.list.drag(row.index, e.Dragged.DY) }
func (row *stepRow) DragEnd()                  { row.list.drop() }

func (row *stepRow) MouseIn(*desktop.MouseEvent)    { row.hovered = true; row.paint() }
func (row *stepRow) MouseMoved(*desktop.MouseEvent) {}
func (row *stepRow) MouseOut()                      { row.hovered = false; row.paint() }
func (row *stepRow) Cursor() desktop.Cursor         { return desktop.VResizeCursor }

func (row *stepRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewStack(row.back, row.content))
}

// addResumeModel asks which of the models a step switches to, and how it
// receives the conversation.
func (ui *desktopUI) addResumeModel(offered []resumeModel, added func(agent.ResumeStep)) {
	models := newPicker(ui.window, "Model", styleField, nil)
	choices := map[string]resumeModel{}
	for _, model := range offered {
		models.Options = append(models.Options, model.label)
		choices[model.label] = model
	}
	models.SetSelected(models.Options[0])
	transfer := newPicker(ui.window, "Context", styleField, nil)
	transfer.Options = []string{"Send conversation as is", "Summarize with the new model"}
	transfer.SetSelected(transfer.Options[0])
	levels := newPicker(ui.window, "Summary", styleField, nil)
	levels.Options = []string{"Everything", "Without tool outputs", "Messages only", "Recent exchanges"}
	levels.SetSelected(levels.Options[0])
	levels.row.Hide()
	transfer.onChanged = func(value string) {
		if value == transfer.Options[1] {
			levels.row.Show()
		} else {
			levels.row.Hide()
		}
	}
	effort := newPicker(ui.window, "Reasoning", styleField, nil)
	updateEffort := func(label string) {
		effort.Options = append([]string{"Default"}, choices[label].efforts...)
		effort.SetSelected("Default")
	}
	models.onChanged = updateEffort
	updateEffort(models.Selected)
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	accept := newRow("Add", nil, stylePrimary, func() {
		choice, ok := choices[models.Selected]
		if !ok {
			return
		}
		step := agent.ResumeStep{Action: "switch", ConnectionID: choice.account, Model: choice.id, Handoff: "as_is"}
		if effort.Selected != "Default" {
			step.Effort = effort.Selected
		}
		if transfer.Selected == transfer.Options[1] {
			step.Handoff = "summary"
			ids := []string{agent.LevelEverything, agent.LevelNoOutputs, agent.LevelMessages, agent.LevelRecent}
			for i, name := range levels.Options {
				if name == levels.Selected {
					step.Level = ids[i]
				}
			}
		}
		dialog.dismiss()
		added(step)
	})
	label := func(text string) fyne.CanvasObject { return padded(6, 2, 2, 0, textLine(text, 12.5, colMuted)) }
	summary := container.NewVBox(label("Summary includes"), levels.row)
	summary.Hide()
	transfer.onChanged = func(value string) { summary.Hidden = value != transfer.Options[1]; summary.Refresh() }
	levels.row.Show()
	dialog = ui.modal("Add a resume model", container.NewVBox(note("The new model gets the chat as chosen below, on its own quota."),
		label("Model"), models.row, label("Reasoning"), effort.row, label("Conversation sent to it"), transfer.row, summary), 550, nil, cancel, accept)
}
