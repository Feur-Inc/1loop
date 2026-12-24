// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// paragraphSpans parses one paragraph.
func paragraphSpans(t *testing.T, markdown string) []span {
	t.Helper()
	source := []byte(markdown)
	nodes, _ := splitMarkdown(source)
	if len(nodes) != 1 {
		t.Fatalf("%q: %d blocks", markdown, len(nodes))
	}
	return inlineSpans(nodes[0], source)
}

func TestMarkdownInline(t *testing.T) {
	for _, tc := range []struct {
		markdown string
		want     []span
	}{
		{"**b** *i* ***bi*** ~~s~~ `c`", []span{{text: "b", bold: true}, {text: " "}, {text: "i", italic: true}, {text: " "},
			{text: "bi", bold: true, italic: true}, {text: " "}, {text: "s", strike: true}, {text: " "}, {text: "c", code: true}}},
		{"about ~5 minutes or ~10", []span{{text: "about ~5 minutes or ~10"}}},
		{"snake_case_name and 2 * 3 * 4", []span{{text: "snake_case_name and 2 * 3 * 4"}}},
		{`\*not\* &amp; &copy;`, []span{{text: "*not* & ©"}}},
		{"[l](https://a.example) https://b.example.", []span{{text: "l", link: "https://a.example"}, {text: " "},
			{text: "https://b.example", link: "https://b.example"}, {text: "."}}},
		{"$x^2$ and \\(y\\) cost $5 and $10", []span{{text: "$x^2$", math: "x^2"}, {text: " and "},
			{text: `\(y\)`, math: "y"}, {text: " cost $5 and $10"}}},
		{"a  \nb\nc", []span{{text: "a"}, {hard: true}, {text: "b c"}}},
		{`see <cite file="internal/ui/a.go" lines="3-4"/> now`, []span{{text: "see "},
			{text: "a.go\u00a0·\u00a03–4", cite: true, link: citeScheme + "3-4:internal/ui/a.go"}, {text: " now"}}},
		{"line<br>next", []span{{text: "line"}, {hard: true}, {text: "next"}}},
	} {
		if got := paragraphSpans(t, tc.markdown); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q:\n got %+v\nwant %+v", tc.markdown, got, tc.want)
		}
	}
}

func TestMarkdownBlocks(t *testing.T) {
	source := "# Title\n\npara\n\n```go\ncode\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n$$\nx\n$$\n\n\\[ y \\]\n\n- item\n\n$$ open"
	_, blocks := splitMarkdown([]byte(source))
	var kinds []string
	for _, block := range blocks {
		kinds = append(kinds, block.kind+"/"+block.lang)
	}
	want := []string{"text/", "text/", "code/", "table/", "math/", "math/", "text/", "math/open"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	if blocks[1].text != "para" || !strings.HasPrefix(blocks[2].text, "```go") {
		t.Errorf("sources = %q, %q", blocks[1].text, blocks[2].text)
	}
}

// While an answer streams, every block before the last one is already in
// its final form, so its widgets are kept.
func TestMarkdownStreamingKeepsBlocks(t *testing.T) {
	answer := "Intro paragraph.\n\n- one\n- two\n\n```sh\nmake\n```\n\nThe end, $x$ written word by word."
	_, final := splitMarkdown([]byte(answer))
	if len(final) != 4 {
		t.Fatalf("%d blocks", len(final))
	}
	for n := 1; n <= len(answer); n++ {
		_, blocks := splitMarkdown([]byte(answer[:n]))
		for i := 0; i+1 < len(blocks); i++ {
			if blocks[i] != final[i] {
				t.Fatalf("after %q, block %d is %+v, not yet %+v", answer[:n], i, blocks[i], final[i])
			}
		}
	}
}

func TestMarkdownOpenTag(t *testing.T) {
	if got := hideOpenTag(`text <cite file="a.g`); got != "text " {
		t.Errorf("open tag: %q", got)
	}
	if got := hideOpenTag(`text <cite file="a.go"/>`); got != `text <cite file="a.go"/>` {
		t.Errorf("whole tag: %q", got)
	}
}

func TestMarkdownView(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	view := newMarkdownView("> quoted\n> - with a list\n\n1. step\n   ```bash\n   make\n   ```\n2. [x] done\n   - sub")
	if len(view.objs) != 2 {
		t.Fatalf("%d blocks", len(view.objs))
	}
	var markers []string
	var walk func(fyne.CanvasObject)
	walk = func(obj fyne.CanvasObject) {
		switch obj := obj.(type) {
		case *fyne.Container:
			for _, child := range obj.Objects {
				walk(child)
			}
		case *flowText:
			if obj.marker != "" {
				markers = append(markers, obj.marker+obj.tail)
			}
		}
	}
	for _, obj := range view.objs {
		walk(obj)
	}
	want := []string{"•\n\n", "1.\n", "☑\n", "◦\n\n"}
	if !reflect.DeepEqual(markers, want) {
		t.Errorf("markers = %q, want %q", markers, want)
	}
	first := view.objs[0]
	view.ParseMarkdown("> quoted\n> - with a list\n\n1. step")
	if view.objs[0] != first {
		t.Error("an unchanged block was built again")
	}
}

// flows are the blocks of text under an object.
func flows(object fyne.CanvasObject) []*flowText {
	var found []*flowText
	eachFlow(object, func(flow *flowText) { found = append(found, flow) })
	return found
}

// tableFrameOf is the frame of an answer's first table, nil without one.
func tableFrameOf(view *markdownView) *tableFrame {
	for _, object := range view.box.Objects {
		if box, ok := object.(*fyne.Container); ok {
			if frame, ok := box.Layout.(*tableFrame); ok {
				return frame
			}
		}
	}
	return nil
}

func firstTable(view *markdownView) *markdownTable {
	if frame := tableFrameOf(view); frame != nil {
		return frame.table
	}
	return nil
}

func TestMarkdownTableAlignsAndScrolls(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	view := newMarkdownView("| Left | Middle | Right |\n|:--|:-:|--:|\n| a | b | c |\n| longer cell | longer cell | longer cell |")
	window := test.NewWindow(view.box)
	defer window.Close()
	window.Resize(fyne.NewSize(700, 300))
	cells := flows(view.box)
	start := func(cell *flowText) float32 { return cell.selPieces()[0].at.X }
	end := func(cell *flowText) float32 {
		piece := cell.selPieces()[0]
		return cell.Size().Width - piece.at.X - piece.size.Width
	}
	if a := cells[3]; start(a) != 0 {
		t.Errorf("left cell starts at %v", start(a))
	}
	if b := cells[4]; start(b) < 5 || abs(int(start(b)-end(b))) > 1 {
		t.Errorf("middle cell: %v before, %v after", start(b), end(b))
	}
	if c := cells[5]; start(c) < 5 || end(c) > 1 {
		t.Errorf("right cell: %v before, %v after", start(c), end(c))
	}

	frame := tableFrameOf(view)
	if frame == nil {
		t.Fatal("no table")
	}
	if !frame.bar.Hidden {
		t.Error("a table that fits has a bar")
	}
	window.Resize(fyne.NewSize(120, 500))
	if frame.bar.Hidden || frame.table.Size().Width <= frame.scroll.Size().Width || frame.scroll.Size().Width > 120 {
		t.Errorf("narrow window: table %v in %v, bar hidden %v", frame.table.Size(), frame.scroll.Size(), frame.bar.Hidden)
	}
}

func TestMarkdownListNumbersLineUp(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	var source strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&source, "%d. item\n", i)
	}
	items := flows(newMarkdownView(source.String()).box)
	if len(items) != 100 || items[0].hang != items[99].hang {
		t.Fatalf("%d items, margins %v and %v", len(items), items[0].hang, items[len(items)-1].hang)
	}
}

func TestMarkdownDetails(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	view := newMarkdownView("<details>\n<summary>More</summary>\n\nHidden **text**.\n\n</details>")
	var text strings.Builder
	for _, flow := range flows(view.box) {
		for _, span := range flow.spans {
			text.WriteString(span.text)
		}
		text.WriteString("|")
	}
	if text.String() != "More|Hidden text.|" {
		t.Fatalf("shown %q", text.String())
	}
	one := htmlSpans("<details><summary>More</summary>text</details>")
	if len(one) != 3 || one[0] != (span{text: "More", bold: true}) || !one[1].hard || one[2].text != "text" {
		t.Fatalf("on one line: %+v", one)
	}
	// Without a blank line after the title, the text still starts under it.
	tight := htmlSpans("<details>\n<summary>More</summary>\nHidden text.\nAnd more.\n</details>")
	if len(tight) != 3 || tight[0] != (span{text: "More", bold: true}) || !tight[1].hard || tight[2].text != "Hidden text. And more." {
		t.Fatalf("without a blank line: %+v", tight)
	}
}

func TestPlainTextKeepsItsIndentation(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	flow := newFlowText(plainSpans("  if ok {\n\treturn\n}"), 14, colText)
	flow.Resize(fyne.NewSize(300, 100))
	var text strings.Builder
	for _, piece := range flow.selPieces() {
		text.WriteString(string(piece.runes))
		text.WriteString(piece.after)
	}
	if got := text.String(); got != "  if ok {\n    return\n}\n\n" {
		t.Fatalf("copied %q", got)
	}
}

// How to see formulas drawn is told once in an answer, also while it is
// written, and is not part of what is copied.
func TestFormulaHintIsToldOnce(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	formulas.Lock()
	had := formulas.tools
	formulas.tools = -1 // as looked for, and not found
	formulas.Unlock()
	defer func() { formulas.Lock(); formulas.tools = had; formulas.Unlock() }()
	if !formulasNeedTeX() {
		t.Fatal("this test needs formulas not to be drawn")
	}
	answer := "One:\n\n$$\na\n$$\n\nTwo:\n\nand\n\n$$\nb\n$$\n\nThree:\n\n- item\n\n  $$\n  c\n  $$\n\nend\n"
	hints := func(view *markdownView) (count, copied int) {
		for _, flow := range flows(view.box) {
			if len(flow.spans) > 0 && strings.HasPrefix(flow.spans[0].text, "Shown as LaTeX") {
				count++
				flow.Resize(fyne.NewSize(500, 40))
				copied += len(flow.selPieces())
			}
		}
		return count, copied
	}
	streamed := newMarkdownView("")
	for n := 1; n <= len(answer); n++ {
		streamed.ParseMarkdown(answer[:n])
	}
	for name, view := range map[string]*markdownView{"whole": newMarkdownView(answer), "streamed": streamed} {
		if count, copied := hints(view); count != 1 || copied != 0 {
			t.Errorf("%s: %d hints, %d pieces of them copied", name, count, copied)
		}
	}
}
