// SPDX-License-Identifier: MPL-2.0

package ui

// Loopy's settings: a group of their own in the settings' sidebar, beside
// 1loop's (settings_spaces.go): General (where it lives, its model, its
// summary and night, its memory, its accounts, what the user always
// allows), AutoLinks and Vault (loopy_view.go).

import (
	"context"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/loopy"
	registry "1loop/internal/settings"
)

// Loopy's pages in the settings' sidebar: one for each of what were the
// page's tabs. "Loopy" stays its General page's name (links, search).
const (
	loopySettingsPage = "Loopy"
	loopyLinksPage    = "Loopy AutoLinks"
	loopyVaultPage    = "Loopy Vault"
)

// loopyPageInfo is one of Loopy's settings pages: the tab it shows, and the
// name and icon of its row under the group's "Loopy", the name and note of
// its title.
type loopyPageInfo struct {
	page, tab, label string
	icon             fyne.Resource
	about            string
}

var loopyPages = []loopyPageInfo{
	{loopySettingsPage, loopyTabGeneral, registry.SectionTitle(registry.Loopy), iconSliders, "Loopy is your personal agent, apart from your projects. Open it from the logo at the top left."},
	{loopyLinksPage, loopyTabLinks, registry.SectionTitle(registry.LoopyLinks), iconBolt, "Small scripts Loopy writes and runs for you, only on the sites you allowed. Ask it for one: “make an AutoLink that reads my grades”."},
	{loopyVaultPage, loopyTabVault, registry.SectionTitle(registry.LoopyVault), iconShield, "Your sign-ins and keys, kept encrypted. 1loop types them for you; Loopy never sees them."},
}

// loopyPage tells whether a settings page is one of Loopy's.
func loopyPage(page string) bool {
	return slices.ContainsFunc(loopyPages, func(p loopyPageInfo) bool { return p.page == page })
}

// loopyPageOf is the settings page of one of Loopy's tabs.
func loopyPageOf(tab string) string {
	for _, p := range loopyPages {
		if p.tab == tab {
			return p.page
		}
	}
	return loopySettingsPage
}

func (ui *desktopUI) loopySettings(page string) fyne.CanvasObject {
	view := ui.prefs
	if ui.loopy == nil {
		ui.loopy = newLoopyMode(ui)
	}
	mode := ui.loopy
	info := loopyPages[0]
	for _, p := range loopyPages {
		if p.page == page {
			info = p
		}
	}
	ui.loopyTab = info.tab
	rows := container.NewVBox()
	draw := func() {
		rows.Objects = ui.loopySettingsRows(mode)
		rows.Refresh()
	}
	ui.loopySettingsShown = draw
	draw()
	mode.reload()
	return container.NewVBox(view.pageTitle(info.label, "", nil), padded(0, 10, 2, 0, plainFlow(info.about, 13, colMuted)), rows)
}

// choice is a row whose control picks one of the values.
func (mode *loopyMode) choice(title, detail, label string, values []string, name func(string) string, set func(string)) fyne.CanvasObject {
	pick := newPicker(mode.ui.window, label, styleField, nil)
	of := map[string]string{}
	for _, value := range values {
		if _, twice := of[name(value)]; !twice {
			of[name(value)] = value
			pick.Options = append(pick.Options, name(value))
		}
	}
	pick.SetSelected(label)
	pick.onChanged = func(chosen string) { set(of[chosen]) }
	return settingRow(title, detail, sized(220, pick.row))
}

func (ui *desktopUI) loopySettingsRows(mode *loopyMode) []fyne.CanvasObject {
	view := ui.prefs
	if view == nil {
		return nil
	}
	if !slices.Contains(loopyTabs, ui.loopyTab) {
		ui.loopyTab = loopyTabGeneral
	}
	// Each tab is a page of the settings' sidebar (Loopy's group).
	switch ui.loopyTab {
	case loopyTabLinks:
		return ui.loopyLinkRows(mode, ui.loopySettingsShown)
	case loopyTabVault:
		return ui.loopyVaultRows(mode)
	}
	settings := mode.view.Settings
	change := func(edit func(*loopy.Settings)) {
		s := mode.view.Settings
		edit(&s)
		mode.set(s)
	}

	// Where it lives.
	places := []string{""}
	if ui.home != "" { // the browser client has no Loopy of its own
		places = nil
	}
	for _, address := range loadServerAddresses() {
		if address.Token != "" {
			places = append(places, address.URL)
		}
	}
	placeName := func(at string) string {
		if at == "" {
			return "This computer"
		}
		return strings.TrimPrefix(strings.TrimPrefix(at, "https://"), "http://")
	}
	home := mode.choice("Where Loopy lives", registryText("loopy.home")+" Its chat and memory do not move with it.",
		placeName(ui.loopyServer()), places, placeName, func(at string) { ui.setLoopyAt(at) })

	// The models.
	modelName := func(connection, id, none string) string {
		for _, model := range mode.view.Models {
			if model.ID == id && model.Connection == connection {
				return model.Label
			}
		}
		if id != "" {
			return id
		}
		return none
	}
	modelRow := func(title, detail, none, connection, id string, set func(connection, id string)) fyne.CanvasObject {
		values := []string{none}
		of := map[string]loopy.Model{none: {}}
		for _, model := range mode.view.Models {
			values = append(values, model.Label)
			of[model.Label] = model
		}
		return mode.choice(title, detail, modelName(connection, id, none), values, func(label string) string { return label }, func(label string) {
			set(of[label].Connection, of[label].ID)
		})
	}
	var efforts []string
	for _, model := range mode.view.Models {
		if model.ID == settings.Model && model.Connection == settings.Connection {
			efforts = model.Efforts
		}
	}
	effortName := func(value string) string {
		if value == "" {
			return "The model's default"
		}
		return strings.ToUpper(value[:1]) + value[1:]
	}
	models := []fyne.CanvasObject{view.mark("loopy.model", modelRow("Model", "", "Same as your projects", settings.Connection, settings.Model, func(connection, id string) {
		change(func(s *loopy.Settings) { s.Connection, s.Model, s.Effort = connection, id, "" })
	}))}
	if len(efforts) > 0 {
		models = append(models, mode.choice("Reasoning effort", "", effortName(settings.Effort), append([]string{""}, efforts...), effortName, func(value string) {
			change(func(s *loopy.Settings) { s.Effort = value })
		}))
	}
	models = append(models, modelRow("Model for its memory", "Picks out what is worth remembering. A small, cheap model is enough.", "Same as above", settings.LearnerConnection, settings.Learner, func(connection, id string) {
		change(func(s *loopy.Settings) { s.LearnerConnection, s.Learner = connection, id })
	}))

	// Every day.
	summaryName := func(value string) string {
		switch value {
		case "", "08:00":
			return "At 08:00"
		case "off":
			return "Never"
		}
		return "At " + value
	}
	nightName := func(value string) string {
		if value == "-" {
			return "None"
		}
		from, to, _ := strings.Cut(value, "-")
		return from + " to " + to
	}
	night := "23:00-07:00"
	if settings.QuietFrom != "" || settings.QuietTo != "" {
		night = settings.QuietFrom + "-" + settings.QuietTo
		if settings.QuietFrom == settings.QuietTo {
			night = "-"
		}
	}
	wants := widget.NewMultiLineEntry()
	wants.Wrapping = fyne.TextWrapWord
	wants.SetMinRowsVisible(2)
	wants.SetText(settings.Wants)
	wants.SetPlaceHolder("Only what needs me today, and CI on dev…")
	saveWants := newRow("Save", nil, styleChip, func() { change(func(s *loopy.Settings) { s.Wants = strings.TrimSpace(wants.Text) }) })
	day := []fyne.CanvasObject{
		view.mark("loopy.summary", mode.choice("Morning summary", registryText("loopy.summary"), summaryName(settings.Summary), []string{"06:30", "07:00", "07:30", "08:00", "08:30", "09:00", "10:00", "off"}, summaryName, func(value string) {
			change(func(s *loopy.Settings) { s.Summary = value })
		})),
		mode.choice("Quiet hours", "Loopy notifies you only when something breaks or needs your answer.", nightName(night), []string{"22:00-07:00", "23:00-07:00", "23:00-08:00", "00:00-09:00", "-"}, nightName, func(value string) {
			from, to, _ := strings.Cut(value, "-")
			if value == "-" {
				from, to = "00:00", "00:00"
			}
			change(func(s *loopy.Settings) { s.QuietFrom, s.QuietTo = from, to })
		}),
		padded(12, 12, 16, 16, container.NewVBox(textLine("What you want to hear about", 14, colText), wants, container.NewHBox(saveWants))),
	}

	// Memory.
	memory := []fyne.CanvasObject{
		view.mark("loopy.memory", settingRow("What Loopy remembers", registryText("loopy.memory"), openRow(func() {
			ui.openLoopy()
			mode.openMemory()
		}))),
		settingRow("Learn on its own", "Off, it remembers only what you ask it to.",
			newToggle(!settings.AskToRemember, func(on bool) { change(func(s *loopy.Settings) { s.AskToRemember = !on }) })),
		settingRow("Journal", "Loopy writes down what it did each day.",
			newToggle(!settings.JournalOff, func(on bool) { change(func(s *loopy.Settings) { s.JournalOff = !on }) })),
		settingRow("Its folder", "Its notes and the files you gave it.", openRow(func() {
			ui.openLoopy()
			mode.openFiles("/")
		})),
	}

	// Accounts.
	var accounts []fyne.CanvasObject
	for _, account := range mode.view.Accounts {
		what := "Mail"
		if account.Kind == "calendar" {
			what = "Calendar"
		}
		accounts = append(accounts, settingRow(account.Address, what, newRow("Remove", nil, styleChip, func() {
			ui.confirm("Remove "+account.Address+"?", "Loopy no longer reaches this account. Its password is forgotten.", "Remove", func() {
				mode.action(loopy.Action{Do: "account.remove", ID: account.ID}, nil)
			})
		})))
	}
	accounts = append(accounts, settingRow("Connect an account", registryText("loopy.accounts"), container.NewHBox(
		newRow("Mail", iconPlus, styleChip, func() { mode.addAccount("mail") }), newRow("Calendar", iconPlus, styleChip, func() { mode.addAccount("calendar") }))))

	out := []fyne.CanvasObject{
		card(append([]fyne.CanvasObject{view.mark("loopy.home", home)}, models...)...),
		sectionTitle(registry.GroupDay), card(day...),
		sectionTitle(registry.GroupMemory), card(memory...),
		sectionTitle(registry.GroupAccounts), card(view.mark("loopy.accounts", container.NewVBox(accounts...))),
	}
	if len(mode.view.Rules) > 0 {
		var rules []fyne.CanvasObject
		for _, rule := range mode.view.Rules {
			what := "Sign in to " + rule.Site + " with the vault"
			if rule.Kind == "script" {
				what = "Scripts that act on " + rule.Site
			}
			if kind, ok := strings.CutPrefix(rule.Kind, "browser:"); ok {
				what = strings.ToUpper(kind[:1]) + kind[1:] + " on " + rule.Site
			}
			rules = append(rules, settingRow(what, "Since "+rule.Time.Local().Format("2 Jan 2006"), newRow("Ask again", nil, styleChip, func() {
				mode.action(loopy.Action{Do: "rule.remove", ID: rule.ID}, nil)
			})))
		}
		out = append(out, sectionTitle("Allowed without asking"), card(rules...))
	}
	return out
}

// addAccount connects a mail or calendar account.
func (mode *loopyMode) addAccount(kind string) {
	address, password := widget.NewEntry(), widget.NewPasswordEntry()
	address.SetPlaceHolder("you@example.com")
	password.SetPlaceHolder("App password")
	imap, smtp, caldav := widget.NewEntry(), widget.NewEntry(), widget.NewEntry()
	imap.SetPlaceHolder("IMAP server (known for the common providers)")
	smtp.SetPlaceHolder("SMTP server (known for the common providers)")
	caldav.SetPlaceHolder("https://… (known for the common providers)")
	fields := []fyne.CanvasObject{address, password}
	title := "Connect a mail account"
	if kind == "mail" {
		fields = append(fields, imap, smtp)
	} else {
		title = "Connect a calendar"
		fields = append(fields, caldav)
	}
	problem := plainFlow("", 12.5, colDanger)
	fields = append(fields, plainFlow("Most providers want a password made for apps, in their security settings. It is kept encrypted in Loopy's vault.", 12.5, colMuted), problem)
	var dialog *sheet
	var connect *tapRow
	connect = newRow("Connect", nil, stylePrimary, func() {
		account := loopy.Account{Kind: kind, Address: address.Text, Password: password.Text, IMAP: imap.Text, SMTP: smtp.Text, CalDAV: caldav.Text}
		connect.Disable()
		mode.do(func(ctx context.Context, client loopy.Client) error {
			return client.Do(ctx, loopy.Action{Do: "account.save", Account: &account})
		}, func(err error) {
			connect.Enable()
			mode.say("")
			if err != nil {
				problem.setSpans([]span{{text: err.Error()}})
				return
			}
			dialog.dismiss()
			mode.reload()
		})
	})
	dialog = mode.ui.modal(title, container.NewVBox(fields...), 480, nil, newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() }), connect)
}
