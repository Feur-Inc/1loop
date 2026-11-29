// SPDX-License-Identifier: MPL-2.0

package ui

// A question call in the tool panel (request_user_input, Claude Code's
// AskUserQuestion): the questions as the user saw them, the options they
// picked marked, and their own words, instead of the call's JSON.

import (
	"fmt"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

// questionsPreview lays out every question of the call, one block each.
func questionsPreview(questions []agent.AskedQuestion, running bool) fyne.CanvasObject {
	caption := textLine("QUESTIONS", 11.5, colFaint)
	caption.TextStyle = fyne.TextStyle{Bold: true}
	if len(questions) > 1 {
		caption.Text = fmt.Sprintf("%d QUESTIONS", len(questions))
	}
	blocks := container.New(layout.NewCustomPaddedVBoxLayout(10))
	for i, question := range questions {
		blocks.Add(askedQuestionView(question, i, len(questions), running))
	}
	return container.NewVBox(padded(0, 2, 2, 0, caption), blocks)
}

// askedQuestionView is one question: its header, its text, what came of it,
// its options (the picked ones marked) and the user's own words.
func askedQuestionView(question agent.AskedQuestion, index, count int, running bool) fyne.CanvasObject {
	rows := container.New(layout.NewCustomPaddedVBoxLayout(8))
	head := container.NewHBox()
	if question.Header != "" {
		head.Add(tag(question.Header, colMuted, colSelected))
	}
	if count > 1 {
		head.Add(container.NewCenter(textLine(fmt.Sprintf("%d of %d", index+1, count), 12, colMuted)))
	}
	if question.MultiSelect {
		head.Add(container.NewCenter(textLine("· several allowed", 12, colFaint)))
	}
	if len(head.Objects) > 0 {
		rows.Add(head)
	}
	text := widget.NewLabel(question.Question)
	text.Wrapping = fyne.TextWrapWord
	text.TextStyle = fyne.TextStyle{Bold: true}
	rows.Add(padded(-8, -8, -8, -8, text))

	status, ink := "Answered", colAdded
	switch {
	case !question.Answered && running:
		status, ink = "Waiting for the answer", colAmber
	case !question.Answered:
		status, ink = "Not answered", colMuted
	case len(question.Picked) == 0 && question.Own != "":
		status = "Answered in their own words"
	}
	rows.Add(textLine(status, 12, ink))

	if len(question.Options) > 0 {
		list := container.New(layout.NewCustomPaddedVBoxLayout(6))
		for _, option := range question.Options {
			list.Add(askedOptionRow(option, slices.Contains(question.Picked, option.Label), question.MultiSelect))
		}
		rows.Add(list)
	}
	if question.Own != "" {
		label := textLine("Their answer", 12, colMuted)
		words := widget.NewLabel(question.Own)
		words.Wrapping = fyne.TextWrapWord
		icon := canvas.NewImageFromResource(tinted(iconPencil, colAmber))
		icon.SetMinSize(fyne.NewSquareSize(14))
		own := container.NewBorder(nil, nil, container.NewVBox(padded(2, 0, 0, 0, icon)), nil,
			container.NewVBox(label, padded(-8, -8, -8, -8, words)))
		rows.Add(surface(own, withAlpha(colAmber, 0.08), withAlpha(colAmber, 0.35), 8, 9))
	}
	return surface(rows, colCode, colBorderSoft, 10, 12)
}

// askedOptionRow is an option: a mark (filled when picked: round for one
// choice, square for several), its label and its description.
func askedOptionRow(option agent.QuestionOption, picked, multi bool) fyne.CanvasObject {
	const size = 16
	mark := canvas.NewRectangle(colCode)
	mark.CornerRadius = size / 2
	if multi {
		mark.CornerRadius = 4
	}
	mark.StrokeWidth, mark.StrokeColor = 1.5, colBorder
	mark.SetMinSize(fyne.NewSquareSize(size))
	var marker fyne.CanvasObject = mark
	if picked {
		mark.FillColor, mark.StrokeColor = colAmber, colAmber
		check := canvas.NewImageFromResource(tinted(iconCheck, colBackground))
		check.SetMinSize(fyne.NewSquareSize(12))
		marker = container.NewStack(mark, container.NewCenter(check))
	}
	shown, recommended := recommendedLabel(option.Label)
	label := widget.NewLabel(shown)
	label.Wrapping = fyne.TextWrapWord
	if picked {
		label.TextStyle = fyne.TextStyle{Bold: true}
	} else {
		label.Importance = widget.LowImportance
	}
	var title fyne.CanvasObject = padded(-8, -8, -8, -8, label)
	if recommended {
		title = container.NewBorder(nil, nil, nil, container.NewCenter(tag("Recommended", colAmber, withAlpha(colAmber, 0.14))), title)
	}
	body := container.New(layout.NewCustomPaddedVBoxLayout(2), title)
	if option.Description != "" {
		description := widget.NewLabel(option.Description)
		description.Wrapping = fyne.TextWrapWord
		description.Importance = widget.LowImportance
		body.Add(padded(-8, -8, -8, -8, description))
	}
	return container.NewBorder(nil, nil, container.NewVBox(padded(1, 0, 0, 10, marker)), nil, body)
}
