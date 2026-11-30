// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

// The open editor's input line keeps its height while lines are added: Fyne
// lays out again what changes its minimum size, inside out, before the
// editor learns of it, so a line that grew by a row and then shrank back
// made the composer jump for a frame or two at each new line.
func TestOpenEditorKeepsItsHeightAsLinesAreAdded(t *testing.T) {
	animationsOff = true
	defer func() { animationsOff = false }()
	ui, _ := perfWindow(t, 4)
	var line *fyne.Container
	walkTree(ui.window.Content(), func(object fyne.CanvasObject) {
		if c, ok := object.(*fyne.Container); ok {
			if _, grows := c.Layout.(editorGrowLayout); grows {
				line = c
			}
		}
	})
	if line == nil {
		t.Fatal("no input line in the composer")
	}
	ui.editor.expand()
	ui.window.Resize(fyne.NewSize(1181, 760)) // a layout pass: the editor learns its room
	ui.window.Resize(fyne.NewSize(1180, 760))
	open := line.MinSize().Height
	if open < 300 {
		t.Fatalf("the open editor is %.0f high", open)
	}
	text := "first line"
	for n := 2; n <= 14; n++ {
		text += "\nline " + strings.Repeat("x", n)
		ui.prompt.SetText(text)
		if got := line.MinSize().Height; got != open {
			t.Fatalf("%d lines: the input line asks for %.1f, it had %.1f", n, got, open)
		}
	}
	ui.editor.close()
	if closed := line.MinSize().Height; closed >= open {
		t.Fatalf("closed, the input line still asks for %.1f", closed)
	}
}

// walkTree visits every object drawn under root, widgets' parts included.
func walkTree(root fyne.CanvasObject, visit func(fyne.CanvasObject)) {
	if root == nil {
		return
	}
	visit(root)
	switch object := root.(type) {
	case *fyne.Container:
		for _, child := range object.Objects {
			walkTree(child, visit)
		}
	case fyne.Widget:
		for _, child := range test.WidgetRenderer(object).Objects() {
			walkTree(child, visit)
		}
	}
}
