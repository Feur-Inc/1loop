// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"errors"
	"image/color"
	"strconv"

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
	policy  func() *agent.AutoResume // nil until it is first saved
	models  func() []resumeModel     // the ones a step may switch to, in the picker's order
	account func(id string) string   // a connection's name, "" when it is gone
	save    func(policy agent.AutoResume, done func(error))
}

// resumeModel is a model a step may switch to.
type resumeModel struct {
	label, name string // in the picker, and on the step's card
	account, id string
	efforts     []string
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
		account: func(id string) string {
			for _, choice := range ui.choices {
				if choice.Connection.ID == id {
					return choice.Connection.Name
				}
			}
			return ""
		},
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
		account: func(id string) string {
			for _, account := range remote.accounts {
				if account.ID == id {
					return account.Name
				}
			}
			return ""
		},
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
		var policy agent.AutoResume
		if current := source.policy(); current != nil {
			policy = *current
		}
		if on && len(policy.Steps) == 0 {
			toggle.set(false)
			configure() // no steps yet: they are chosen there
			return
		}
		policy.Enabled = on
		source.save(policy, func(err error) {
			toggle.set(enabled())
			if err != nil {
				ui.notice("Automatic resumption", err.Error())
			}
		})
	}
	return settingRow("Automatic resumption", "Waits for the reset, or switches model in your order.",
		container.New(layout.NewCustomPaddedHBoxLayout(14), container.NewCenter(toggle), newRow("Configure…", nil, styleOutline, configure)))
}

// configureAutoResume edits what a rate limit does to a run, for every
// conversation of source: steps tried in order (wait for the reset, or go
// on with another account's model, the conversation sent as is or
// summarized), reordered by dragging them. saved runs once it is saved.
func (ui *desktopUI) configureAutoResume(source resumeSource, saved func()) {
	current := source.policy()
	policy := agent.AutoResume{}
	if current != nil {
		policy.Enabled, policy.Steps = current.Enabled, append([]agent.ResumeStep(nil), current.Steps...)
	}
	problem := note("")
	problem.Hide()
	say := func(text string) { problem.SetText(text); problem.Hidden = text == ""; problem.Refresh() }
	steps := &stepList{box: container.NewWithoutLayout(), dragging: -1}
	steps.box.Layout = stepLayout{steps}
	list := container.NewVScroll(clearOfBar(steps.box))
	hint := textLine("Drag to reorder", 12, colFaint)
	var render func()
	render = func() {
		steps.rows = nil
		steps.box.Objects = nil
		for index, step := range policy.Steps {
			index := index
			row := newStepRow(steps, index, source.stepTitle(step), source.stepDetail(step), step.Action == "switch", func() {
				policy.Steps = append(policy.Steps[:index], policy.Steps[index+1:]...)
				render()
			})
			steps.rows = append(steps.rows, row)
			steps.box.Objects = append(steps.box.Objects, row)
		}
		if len(policy.Steps) == 0 {
			empty := surface(container.NewCenter(container.NewVBox(
				container.NewCenter(textLine("No steps yet", 13.5, colText)),
				container.NewCenter(textLine("Add a wait or another model below.", 12.5, colMuted)))), colField, colBorderSoft, 10, 18)
			steps.box.Objects = []fyne.CanvasObject{empty}
		}
		// As tall as the steps, up to four: more scroll.
		shown := float32(min(len(policy.Steps), 4))
		height := shown*stepHeight + (shown-1)*stepGap
		if len(policy.Steps) == 0 {
			height = steps.box.Objects[0].MinSize().Height
		}
		list.SetMinSize(fyne.NewSize(0, height))
		hint.Hidden = len(policy.Steps) < 2
		steps.box.Refresh()
	}
	steps.onDrop = func(from, to int) {
		step := policy.Steps[from]
		policy.Steps = append(policy.Steps[:from], policy.Steps[from+1:]...)
		policy.Steps = append(policy.Steps[:to], append([]agent.ResumeStep{step}, policy.Steps[to:]...)...)
		render()
	}
	render()
	add := func(step agent.ResumeStep) {
		policy.Steps = append(policy.Steps, step)
		say("")
		render()
	}
	full := func() bool {
		if len(policy.Steps) >= 16 {
			say("Use at most 16 steps.")
			return true
		}
		return false
	}
	wait := newRow("Wait for the reset", iconClock, styleOutline, func() {
		if !full() {
			add(agent.ResumeStep{Action: "wait"})
		}
	})
	model := newRow("Switch to a model", iconArrowTurn, styleOutline, func() {
		if full() {
			return
		}
		models := source.models()
		if len(models) == 0 {
			say("No model is available.")
			return
		}
		ui.addResumeModel(models, add)
	})
	var dialog *sheet
	cancel := newRow("Cancel", nil, styleOutline, func() { dialog.dismiss() })
	save := newRow("Save", nil, stylePrimary, nil)
	save.onTap = func() {
		if err := policy.Validate(); err != nil {
			say(err.Error())
			return
		}
		next := agent.AutoResume{Enabled: policy.Enabled, Steps: append([]agent.ResumeStep(nil), policy.Steps...)}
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
	enabled := card(settingRow("Resume automatically",
		"At a rate limit, 1loop tries these steps in order.",
		newToggle(policy.Enabled, func(on bool) { policy.Enabled = on })))
	heading := container.NewBorder(nil, nil, textLine("Steps", 13.5, colText), hint)
	body := container.NewVBox(enabled, padded(18, 8, 2, 2, heading), list,
		padded(10, 0, 0, 0, container.New(layout.NewCustomPaddedHBoxLayout(8), wait, model)), problem)
	dialog = ui.modal("Automatic resumption", body, 620, nil, cancel, save)
}

// stepTitle and stepDetail describe a step on its card.
func (source resumeSource) stepTitle(step agent.ResumeStep) string {
	if step.Action != "switch" {
		return "Wait for the limit to reset"
	}
	for _, model := range source.models() {
		if model.account == step.ConnectionID && model.id == step.Model {
			return "Switch to " + model.name
		}
	}
	return "Switch to " + step.Model
}

func (source resumeSource) stepDetail(step agent.ResumeStep) string {
	if step.Action != "switch" {
		return "Resumes the same model when its quota comes back"
	}
	detail := source.account(step.ConnectionID)
	if detail == "" {
		detail = step.ConnectionID
	}
	if step.Handoff == "summary" {
		detail += " · conversation summarized"
	} else {
		detail += " · conversation sent as is"
	}
	if step.Effort != "" {
		detail += " · " + step.Effort + " reasoning"
	}
	return detail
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

// stepRow is one step's card: a grip, its number, what it does, and Remove.
// Dragging it anywhere but on Remove moves it.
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

func newStepRow(list *stepList, index int, title, detail string, model bool, onRemove func()) *stepRow {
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
	icon, tint := iconClock, colMuted
	if model {
		icon, tint = iconArrowTurn, colAmber
	}
	glyph := canvas.NewImageFromResource(tinted(icon, tint))
	glyph.SetMinSize(fyne.NewSquareSize(16))
	tile := canvas.NewRectangle(withAlpha(tint, 0.14))
	tile.CornerRadius = rounded(8)
	tile.SetMinSize(fyne.NewSquareSize(32))
	text := container.New(layout.NewCustomPaddedVBoxLayout(2), newFitLabel(title, 13.5, colText), newFitLabel(detail, 12, colMuted))
	remove := newIconButton(iconTrash, color.NRGBA{}, colMuted, onRemove)
	lead := container.New(layout.NewCustomPaddedHBoxLayout(10), container.NewCenter(row.grip),
		container.NewCenter(container.NewStack(badge, container.NewCenter(number))),
		container.NewCenter(container.NewStack(tile, container.NewCenter(glyph))))
	row.content = padded(0, 0, 10, 8, container.NewBorder(nil, nil, lead, container.NewCenter(remove),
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
