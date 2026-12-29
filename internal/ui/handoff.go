// SPDX-License-Identifier: MPL-2.0

package ui

// The handoff dialog: the first message after a change of provider, account
// or model asks how the new model receives the conversation (agent's
// handoff.go). The remote desktop shows the same dialog for its server.

import (
	"cmp"
	"fmt"
	"sort"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// pendingHandoff is the user's choice, applied when the turn starts.
type pendingHandoff struct {
	choice   agent.HandoffChoice
	plan     agent.HandoffPlan
	previous *agent.Config
}

// previousChoice is the model the chat last ran with, if still listed.
func (ui *desktopUI) previousChoice(chat *conversation) (agent.ModelChoice, bool) {
	return agent.RanChoice(chat.Config.RanWith, chat.Config.Model, ui.choices)
}

// previousConfig is how to call that model again for the summary.
func (ui *desktopUI) previousConfig(chat *conversation) *agent.Config {
	choice, ok := ui.previousChoice(chat)
	if !ok {
		return nil
	}
	cfg := ui.runConfig(chat)
	previous := choice.Connection.Config(chat.Config.Workspace)
	previous.MachineID, previous.Machine = cfg.MachineID, cfg.Machine
	previous.Model, previous.Effort, previous.ReasoningMode = choice.ID, choice.DefaultEffort, choice.ReasoningMode
	previous.InheritSession(chat.Config)
	previous.APIKey = ui.keys[previous.ConnectionID]
	previous.Cache, previous.ContextKey, previous.Todo, previous.Recall = cfg.Cache, cfg.ContextKey, cfg.Todo, cfg.Recall
	previous.UserInstructions, previous.Preferences, previous.ApprovalMode = cfg.UserInstructions, cfg.Preferences, agent.ApprovalFor(ui.approvalMode, previous)
	previous.Browser, previous.Terminal, previous.Computer, previous.Tasks = cfg.Browser, cfg.Terminal, cfg.Computer, cfg.Tasks
	previous.Phone, previous.Packages, previous.ProjectTools, previous.ToolAllowed = cfg.Phone, cfg.Packages, cfg.ProjectTools, cfg.ToolAllowed
	previous.Grants, previous.ClassicCompaction = cfg.Grants, cfg.ClassicCompaction
	return &previous
}

func (ui *desktopUI) previousName(chat *conversation) string {
	if choice, ok := ui.previousChoice(chat); ok {
		return choice.Display()
	}
	if ran := chat.Config.RanWith; ran != nil {
		if model := cmp.Or(ran.Model, ran.HarnessModel); model != "" {
			// Its account is gone: name the model as the picker does, if
			// another account still lists it.
			for _, choice := range ui.choices {
				if strings.EqualFold(choice.ID, model) {
					return choice.Display()
				}
			}
			return model
		}
		return ran.Provider
	}
	return "the previous model"
}

func (ui *desktopUI) modelName(cfg agent.Config) string {
	for _, choice := range ui.choices {
		if choice.Connection.ID == cfg.ConnectionID && choice.ID == cfg.Model {
			return choice.Display()
		}
	}
	if cfg.Model != "" {
		return cfg.Model
	}
	return cfg.Provider
}

// askHandoff shows the dialog for chat, then calls proceed with the choice.
func (ui *desktopUI) askHandoff(chat *conversation, proceed func()) {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	previous := ui.previousConfig(chat)
	next := ui.runConfig(chat)
	plan := agent.PlanHandoff(previous, next, chat.History, chat.Items, ui.previousName(chat), ui.modelName(next))
	labels := make([]string, 0, len(ui.choices))
	for label := range ui.choices {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		choice := ui.choices[label]
		if choice.IsDefaultPreset() {
			continue
		}
		candidate := choice.Connection.Config(chat.Config.Workspace)
		candidate.Model, candidate.APIKey = choice.ID, ui.keys[choice.Connection.ID]
		candidate.Effort, candidate.ReasoningMode = choice.DefaultEffort, choice.ReasoningMode
		if agent.IdentityOf(candidate) == agent.IdentityOf(next) || previous != nil && agent.IdentityOf(candidate) == agent.IdentityOf(*previous) {
			continue
		}
		plan.AddSummarizer("model:"+candidate.ConnectionID+"|"+candidate.Model, choice.Display(), candidate, agent.HandoffAvailability(ui.modelUnavailable[candidate.ConnectionID], ui.accountLimits[candidate.ConnectionID], candidate.Model))
	}
	for i := range plan.Summarizers {
		entry := &plan.Summarizers[i]
		candidate := next
		if entry.ID == "previous" && previous != nil {
			candidate = *previous
		}
		if entry.ID == "previous" || entry.ID == "next" {
			if problem := agent.HandoffAvailability(ui.modelUnavailable[candidate.ConnectionID], ui.accountLimits[candidate.ConnectionID], candidate.Model); problem != "" {
				entry.Problem = problem
			}
		}
	}
	plan.ShowLeft(ui.accountLimits)
	plan.MergeSameModels()
	plan.RecommendAvailable()
	showHandoffDialog(ui.window, plan, func(choice agent.HandoffChoice) {
		if ui.current != chat || agent.IdentityOf(ui.runConfig(chat)) != agent.IdentityOf(next) {
			return
		}
		chat.handoff = &pendingHandoff{choice: choice, plan: plan, previous: previous}
		proceed()
	}, nil) // the prompt keeps its text until the message leaves
}

// showHandoffDialog is the dialog itself, for a plan made here or on a
// server: which model and account the chat leaves and goes to, then what
// the new one gets.
func showHandoffDialog(window fyne.Window, plan agent.HandoffPlan, done func(agent.HandoffChoice), cancelled func()) {
	const width = 640
	choice := plan.Recommended
	to := agent.ModelOnAccount(plan.To, plan.ToAccount)
	who := to
	title := "Continue with " + to
	if plan.SameModel() && plan.ToAccount != "" {
		who, title = plan.ToAccount, "Continue on "+plan.ToAccount
	}
	if choice.Level == "" {
		choice.Level = agent.LevelNoOutputs
	}
	if choice.Summarizer == "" && len(plan.Summarizers) > 0 { // the previous model, unless the list shows it under another account
		choice.Summarizer = plan.Summarizers[0].ID
	}

	line := func(label, name, left, state string) fyne.CanvasObject {
		detail := label
		if left != "" {
			detail += " · " + left
		}
		return settingRow(name, detail, textLine(state, 12.5, colMuted))
	}
	has := "Not available now" // also when another account's stands for it in the list
	for _, entry := range plan.Summarizers {
		if entry.ID == "previous" && entry.Problem == "" {
			has = "Has the conversation"
		}
	}
	starts := "Has not read it yet"
	if plan.Resumes {
		starts = "Has read the start of it"
	}
	models := card(
		line("Until now", agent.ModelOnAccount(plan.From, plan.FromAccount), plan.FromLeft, has),
		line("From now on", to, plan.ToLeft, starts))
	intro := "Choose what " + who + " gets of this conversation."
	if plan.SameModel() {
		intro = "Same model, another account. " + intro
	}

	names := map[string]string{} // label → ID
	written := newPicker(window, "Written by", styleField, nil)
	written.Details = map[string]string{}
	for _, entry := range plan.Summarizers {
		label := agent.ModelOnAccount(entry.Name, entry.Account)
		for n := 2; names[label] != ""; n++ { // two accounts of the same name
			label = fmt.Sprintf("%s (%d)", agent.ModelOnAccount(entry.Name, entry.Account), n)
		}
		names[label] = entry.ID
		detail := "Has to read it first"
		switch {
		case entry.Problem != "":
			detail = "Not available: " + entry.Problem
		case entry.Cached:
			detail = "Already has the conversation"
		}
		if entry.Left != "" && entry.Problem == "" {
			detail += " · " + entry.Left
		}
		written.Details[label] = detail
		written.Options = append(written.Options, label)
		if entry.ID == choice.Summarizer {
			written.Selected = label
		}
	}
	written.refresh()
	levels := map[string]string{}
	reads := newPicker(window, "What it reads", styleField, nil)
	reads.Details = map[string]string{}
	for _, level := range plan.Levels {
		label := fmt.Sprintf("%s · ~%s tokens", level.Name, core.CompactCount(level.Tokens))
		levels[label] = level.ID
		reads.Details[label] = level.Description
		reads.Options = append(reads.Options, label)
		if level.ID == choice.Level {
			reads.Selected = label
		}
	}
	reads.refresh()

	writtenNote, readsNote, problem := note(""), note(""), note("")
	problem.Importance = widget.DangerImportance
	readsRow := container.NewVBox(widget.NewLabel("What it reads"), reads.row, readsNote)
	summaryBox := container.NewVBox(widget.NewLabel("Written by"), written.row, writtenNote, readsRow)
	// Labels, not flows: a flow takes the clicks meant for its card.
	said := func(text string, importance widget.Importance) fyne.CanvasObject {
		label := widget.NewLabel(text)
		label.Wrapping, label.Importance = fyne.TextWrapWord, importance
		return padded(-8, -8, -8, -8, label)
	}
	option := func(mode, title, detail string, pick func()) *questionOption {
		heading := said(title, widget.MediumImportance)
		if plan.Recommended.Mode == mode && plan.Reason != "" { // without a reason, nothing works now
			heading = container.NewBorder(nil, nil, nil, container.NewCenter(tag("Recommended", colAmber, withAlpha(colAmber, 0.14))), heading)
			if mode == "as_is" {
				detail = plan.Reason // it says what the note does
			} else {
				detail += "\n" + plan.Reason
			}
		}
		body := container.New(layout.NewCustomPaddedVBoxLayout(3), heading)
		for _, text := range strings.Split(detail, "\n") {
			body.Add(said(text, widget.LowImportance))
		}
		number := "1"
		if mode == "summary" {
			number = "2"
		}
		return newQuestionOption(number, nil, body, false, pick)
	}
	var whole, summary *questionOption
	var continueButton *tapRow
	var dialog *sheet
	var body *fyne.Container
	var scroll *kineticScroll
	refresh := func() {
		whole.setPicked(choice.Mode == "as_is")
		summary.setPicked(choice.Mode == "summary")
		summaryBox.Hidden = choice.Mode != "summary"
		for _, entry := range plan.Summarizers {
			if entry.ID == choice.Summarizer {
				writtenNote.SetText(entry.Note)
				writtenNote.Hidden = entry.Problem != "" // said below
				readsRow.Hidden = entry.Cached           // it summarizes everything it holds
			}
		}
		for _, entry := range plan.Levels {
			if entry.ID == choice.Level {
				readsNote.SetText(entry.Description)
			}
		}
		text := plan.Problem(choice)
		problem.SetText(text)
		problem.Hidden = text == ""
		if continueButton != nil {
			if text == "" {
				continueButton.Enable()
			} else {
				continueButton.Disable()
			}
		}
		summaryBox.Refresh()
		// As tall as it needs once its texts wrap, while the window has the room.
		body.Resize(fyne.NewSize(width-40-barRoom, body.MinSize().Height))
		scroll.SetMinSize(fyne.NewSize(0, min(body.MinSize().Height, window.Canvas().Size().Height*0.7)))
		if dialog != nil {
			dialog.Refresh()
		}
	}
	whole = option("as_is", "Everything", plan.AsIsNote, func() { choice.Mode = "as_is"; refresh() })
	summary = option("summary", "A summary", "Much less to read. Your latest messages stay word for word, and it can look up the rest.", func() { choice.Mode = "summary"; refresh() })
	written.onChanged = func(label string) { choice.Summarizer = names[label]; refresh() }
	reads.onChanged = func(label string) { choice.Level = levels[label]; refresh() }

	chosen := false
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	continueButton = newRow("Continue", nil, stylePrimary, func() {
		if plan.Problem(choice) != "" {
			return
		}
		choice.Target = &plan.Target
		chosen = true
		dialog.dismiss()
		done(choice)
	})
	body = container.NewVBox(models, note(intro), whole, summary, padded(0, 0, optionPadX+optionCap+optionGap-8, 0, summaryBox), problem)
	scroll = newKineticVScroll(clearOfBar(body))
	refresh()
	dialog = showModal(window.Canvas(), title, scroll, width, func() {
		if !chosen && cancelled != nil {
			cancelled()
		}
	}, cancel, continueButton)
}
