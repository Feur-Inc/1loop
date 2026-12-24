// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2"
)

// noteTexts is what each block's texts show, in order, with their markers.
func noteTexts(objects []fyne.CanvasObject) []string {
	var out []string
	var walk func(fyne.CanvasObject)
	walk = func(object fyne.CanvasObject) {
		switch object := object.(type) {
		case *flowText:
			var line strings.Builder
			line.WriteString(object.marker)
			for _, span := range object.spans {
				line.WriteString(span.text)
			}
			out = append(out, line.String())
		case *markdownTable:
			for _, row := range object.cells {
				for _, cell := range row {
					walk(cell)
				}
			}
		case *fyne.Container:
			for _, child := range object.Objects {
				walk(child)
			}
		}
	}
	for _, object := range objects {
		walk(object)
	}
	return out
}

// A footnote's reference is a raised number, and the definitions are at
// the end of the message in the order the text refers to them, one nothing
// refers to after the others (#516).
func TestFootnotes(t *testing.T) {
	for _, tc := range []struct{ name, markdown, want string }{
		{"one", "Footnote[^1].\n\n[^1]: The *note*.\n\nAfter.", "Footnote¹.|After.|1.The note."},
		{"order", "[^b]: Second.\n[^a]: First.\n\nA[^a], b[^b], a[^a].", "A¹, b², a¹.|1.First.|2.Second."},
		{"adjacent", "Both[^1][^2]\n\n[^1]: One\n[^2]: Two", "Both¹\u2009²|1.One|2.Two"},
		{"unused", "Text.\n\n[^x]: Kept.", "Text.|1.Kept."},
		{"in a list and a table", "- item[^n]\n\n| a |\n|---|\n| b[^n] |\n\n[^n]: Note", "•item¹|a|b¹|1.Note"},
		{"paragraphs", "T[^1]\n\n[^1]: First.\n\n    Second.", "T¹|1.First.|Second."},
		{"no definition", "Missing[^9].", "Missing[^9]."},
		{"code", "`a[^1]`\n\n[^1]: Note", "a[^1]|1.Note"},
	} {
		view := newMarkdownView(tc.markdown)
		if got := strings.Join(noteTexts(view.objs), "|"); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// While an answer is written, its definitions come after the text that
// refers to them: that text is drawn again with the numbers, and the
// answer ends as if it had come at once.
func TestFootnotesWhileStreaming(t *testing.T) {
	for _, answer := range []string{
		"Claim[^1], other[^2].\n\nMiddle.\n\n- item[^2]\n\n[^1]: Source one.\n[^2]: Source two,\n    longer.\n",
		"Claim[^1].\n\n[^1]: Source, *here*.\n\nMore text[^2].\n\n[^2]: Last.",
		"Claim[^1].\n\n[^1]: See\n\n    $$\n    x^2 + 1\n    $$\n",
		"Claim[^1].\n\n[^1]: See\n\n    ```golang\n    x := 1\n    ```\n",
	} {
		view := newMarkdownView("")
		for n := 1; n <= len(answer); n++ {
			view.ParseMarkdown(answer[:n])
			if got, want := noteTexts(view.objs), noteTexts(newMarkdownView(answer[:n]).objs); strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("after %q:\n got %q\nwant %q", answer[:n], got, want)
			}
		}
	}
}

// A definition that does not end with a paragraph has goldmark's links back
// to the text, one per reference, as blocks of its own: nothing shows them.
func TestFootnoteWithoutParagraphAtItsEnd(t *testing.T) {
	for _, definition := range []string{"", "\n\n    - item", "\n\n    ```\n    code\n    ```"} {
		blocks := func(text string) int {
			view := newMarkdownView(text + "\n\n[^1]:" + definition + "\n")
			return len(view.objs[len(view.objs)-1].(*fyne.Container).Objects)
		}
		if one, three := blocks("A[^1]"), blocks("A[^1] b[^1] c[^1]"); one != three {
			t.Errorf("[^1]:%q is drawn with %d blocks when referred to once, %d when thrice", definition, one, three)
		}
	}
}
