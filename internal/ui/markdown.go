// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image/color"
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
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// markdownView renders a model answer. goldmark parses it (mdinline.go);
// each top-level block (a paragraph, a heading, a list, a quote, code, a
// table, a formula) becomes widgets, and every run of text is laid out by
// flowText, which draws the inline styles and knows where each word is,
// for links and selection.
type markdownView struct {
	layer  *selectLayer // over the box: selects its text with the mouse
	box    *fyne.Container
	blocks []mdBlock
	starts []int  // where each block starts in source
	source string // the text last parsed
	objs   []fyne.CanvasObject
	codes  map[int]*codeView // live fenced/indented code blocks, grown in place while streaming
	media  *mdMedia          // draws its images and videos; nil: they are links
}

type codeView struct {
	lang string
	text string
	code *flowText
	box  fyne.CanvasObject
}

// mdBlock identifies a top-level block: while an answer streams, a block
// whose source did not change keeps its widgets.
type mdBlock struct {
	kind string // "text", "code", "table", "math"
	lang string // math: "open" while its end is not written yet
	text string // its source
	hint bool   // the first with a formula of its own line: it tells how to see them drawn
}

func newMarkdownView(text string) *markdownView {
	view := &markdownView{box: container.New(layout.NewCustomPaddedVBoxLayout(12))}
	view.ParseMarkdown(text)
	return view
}

// newMarkdownMediaView renders text that GitHub would show with its images
// and videos, an issue's or a pull request's (markdown_media.go).
func newMarkdownMediaView(text string, media *mdMedia) *markdownView {
	view := &markdownView{box: container.New(layout.NewCustomPaddedVBoxLayout(12)), media: media}
	view.ParseMarkdown(text)
	return view
}

// ParseMarkdown re-renders the text. Unchanged blocks keep their widgets:
// while an answer streams, only its last block is built again. It reports
// whether the layout (block list or a block's height) changed.
func (view *markdownView) ParseMarkdown(text string) bool {
	text = hideOpenTag(text)
	// A streamed answer only grows: the blocks before the last two are
	// final, only the text from there on is parsed again. Parsing the
	// whole answer at each delta cost megabytes by the end of a long one.
	base, keep := 0, 0
	if n := len(view.blocks); n >= 3 && !strings.Contains(text, "]:") { // no link definitions: they reach back
		if at := view.starts[n-2]; at > 0 && at <= len(text) && text[at-1] == '\n' && text[:at] == view.source[:at] {
			base, keep = at, n-2
		}
	}
	source := []byte(text[base:])
	nodes, fresh, starts := splitMarkdownAt(source)
	blocks := append(view.blocks[:keep:keep], fresh...)
	if slices.ContainsFunc(blocks[:keep], func(block mdBlock) bool { return block.hint }) {
		for i := keep; i < len(blocks); i++ {
			blocks[i].hint = false
		}
	}
	for i := range starts {
		starts[i] += base
	}
	starts = append(view.starts[:keep:keep], starts...)
	objs := make([]fyne.CanvasObject, len(blocks))
	copy(objs, view.objs[:keep])
	reshaped, grown := len(blocks) != len(view.blocks), false
	for i := keep; i < len(blocks); i++ {
		block := blocks[i]
		if i < len(view.blocks) && view.blocks[i] == block {
			objs[i] = view.objs[i]
			continue
		}
		// The paragraph being written goes on: the same widget, its text
		// longer. Building it again cost the whole paragraph at each delta.
		if text, ok := view.paragraph(i, nodes[i-keep]); ok {
			before := text.height
			text.grow(inlineSpans(nodes[i-keep], source))
			objs[i], grown = text, grown || text.height != before
			continue
		}
		// A code block being written grows in place too, keeping its frame,
		// scroll container and earlier lines.
		if cv, codeText, ok := view.codeBlock(i, nodes[i-keep], source); ok {
			before := cv.code.height
			cv.text = codeText
			cv.code.grow(codeSpans(codeText))
			objs[i], grown = cv.box, grown || cv.code.height != before
			continue
		}
		if lang, codeText, ok := nodeCode(nodes[i-keep], source); ok {
			cv := newMarkdownCode(lang, codeText)
			if view.codes == nil {
				view.codes = map[int]*codeView{}
			}
			view.codes[i] = cv
			objs[i] = cv.box
			reshaped = true
			continue
		}
		delete(view.codes, i)
		objs[i] = renderNode(nodes[i-keep], source, colText, view.media)
		if block.hint && formulasNeedTeX() {
			objs[i] = withTeXHint(objs[i])
		}
		reshaped = true
	}
	for i := range view.codes {
		if i >= len(blocks) {
			delete(view.codes, i)
		}
	}
	view.starts, view.source = starts, text
	view.blocks, view.objs = blocks, objs
	if grown && !reshaped && view.box.Size().Width > 0 {
		view.box.Layout.Layout(objs, view.box.Size()) // its new height: what comes after it moves
	}
	if reshaped {
		// New widgets are drawn on their own once placed: lay the box out,
		// without the recursive refresh of Container.Refresh.
		view.box.Objects = objs
		view.box.Layout.Layout(objs, view.box.Size())
		// A new block's text gives its height at a provisional width before
		// it is laid out (flowRenderer.MinSize), and another once it flows
		// at its own: lay out again while a block keeps the first. Otherwise
		// a list keeps gaps between its items, and its end is drawn below
		// the answer, under the next row, when the answer's height did not
		// change and nothing lays it out again (#440).
		for pass := 0; pass < 3 && view.box.Size().Width > 0 && !heightsHold(objs); pass++ {
			view.box.Layout.Layout(objs, view.box.Size())
		}
		canvas.Refresh(view.box)
	}
	if view.layer != nil {
		view.layer.changed()
	}
	return grown || reshaped
}

func nodeCode(node ast.Node, source []byte) (lang, text string, ok bool) {
	switch node := node.(type) {
	case *ast.FencedCodeBlock:
		return string(node.Language(source)), codeBlockText(node, source), true
	case *ast.CodeBlock:
		return "", codeBlockText(node, source), true
	}
	return "", "", false
}

func (view *markdownView) codeBlock(i int, node ast.Node, source []byte) (*codeView, string, bool) {
	if i >= len(view.blocks) || view.blocks[i].kind != "code" || view.codes == nil {
		return nil, "", false
	}
	cv := view.codes[i]
	if cv == nil || cv.box != view.objs[i] {
		return nil, "", false
	}
	lang, text, ok := nodeCode(node, source)
	if !ok || lang != cv.lang {
		return nil, "", false
	}
	return cv, text, true
}

// paragraph is block i's widget when it is a paragraph drawn by one
// flowText and node, its new source, is a paragraph too.
func (view *markdownView) paragraph(i int, node ast.Node) (*flowText, bool) {
	if i >= len(view.blocks) || view.media != nil || view.blocks[i].kind != "text" {
		return nil, false
	}
	switch node.(type) {
	case *ast.Paragraph, *ast.TextBlock:
	default:
		return nil, false
	}
	text, ok := view.objs[i].(*flowText)
	return text, ok
}

// heightsHold tells whether each block is as high as it now measures.
func heightsHold(objs []fyne.CanvasObject) bool {
	for _, obj := range objs {
		if obj.Visible() && obj.Size().Height != obj.MinSize().Height {
			return false
		}
	}
	return true
}

// hideOpenTag cuts a citation tag still arriving at the end of a streamed
// answer: it shows once whole.
func hideOpenTag(text string) string {
	if at := strings.LastIndex(text, "<cite"); at >= 0 && !strings.Contains(text[at:], ">") {
		return text[:at]
	}
	return text
}

// splitMarkdown parses the text and gives its top-level blocks, each with
// its source.
func splitMarkdown(source []byte) ([]ast.Node, []mdBlock) {
	nodes, blocks, _ := splitMarkdownAt(source)
	return nodes, blocks
}

// splitMarkdownAt is splitMarkdown, with where each block starts.
func splitMarkdownAt(source []byte) ([]ast.Node, []mdBlock, []int) {
	var nodes []ast.Node
	for node := parseMarkdown(source).FirstChild(); node != nil; node = node.NextSibling() {
		nodes = append(nodes, node)
	}
	starts := make([]int, len(nodes)+1)
	starts[len(nodes)] = len(source)
	for i, node := range nodes {
		starts[i] = blockStart(node)
		if i > 0 && starts[i] < starts[i-1] {
			starts[i] = starts[i-1] // unknown: right after the previous block
		}
		starts[i] = max(starts[i], 0)
	}
	blocks, hinted := make([]mdBlock, len(nodes)), false
	for i, node := range nodes {
		block := mdBlock{kind: "text", text: strings.TrimRight(string(source[starts[i]:max(starts[i], starts[i+1])]), " \t\n")}
		switch node := node.(type) {
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			block.kind = "code"
		case *east.Table:
			block.kind = "table"
		case *mathBlock:
			block.kind = "math"
			if !node.closed {
				block.lang = "open"
			}
		}
		if !hinted && hasFormula(node) {
			block.hint, hinted = true, true
		}
		blocks[i] = block
	}
	return nodes, blocks, starts[:len(nodes)]
}

// blockStart is where a block starts in the source, or -1.
func blockStart(node ast.Node) int {
	if node.Pos() >= 0 {
		return node.Pos()
	}
	if node.Type() == ast.TypeBlock && node.Lines().Len() > 0 {
		return node.Lines().At(0).Start
	}
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		if at := blockStart(child); at >= 0 {
			return at
		}
	}
	return -1
}

var headingSizes = [...]float32{22, 19, 16.5, 15, 14, 14}

// renderNode lays one block out, its own blocks inside it top to bottom.
func renderNode(node ast.Node, source []byte, ink color.Color, media *mdMedia) fyne.CanvasObject {
	size := theme.TextSize()
	switch node := node.(type) {
	case *ast.Heading:
		heading := newFlowText(inlineSpans(node, source), headingSizes[min(max(node.Level, 1), 6)-1], ink)
		heading.bold = true
		return padded(6, 0, 0, 0, heading)
	case *ast.Paragraph, *ast.TextBlock:
		if media != nil {
			return media.paragraph(inlineSpans(node, source), size, ink)
		}
		return newFlowText(inlineSpans(node, source), size, ink)
	case *ast.HTMLBlock:
		var raw strings.Builder
		for i := 0; i < node.Lines().Len(); i++ {
			line := node.Lines().At(i)
			raw.Write(line.Value(source))
		}
		spans := htmlSpans(raw.String())
		if len(spans) == 0 { // only tags that show nothing themselves
			nothing := container.NewWithoutLayout()
			nothing.Hide()
			return nothing
		}
		if media != nil {
			return media.paragraph(spans, size, ink)
		}
		return newFlowText(spans, size, ink)
	case *ast.ThematicBreak:
		rule := canvas.NewRectangle(colBorder)
		rule.SetMinSize(fyne.NewSize(0, 1))
		return padded(4, 4, 0, 0, rule)
	case *ast.Blockquote:
		bar := canvas.NewRectangle(colBorder)
		bar.SetMinSize(fyne.NewSize(3, 0))
		bar.CornerRadius = 1.5
		return container.NewBorder(nil, nil, bar, nil, padded(1, 1, 12, 0, renderChildren(node, source, colMuted, media)))
	case *ast.List:
		var last *flowText
		list := renderList(node, source, 0, ink, &last, media)
		if last != nil {
			last.tail = "\n\n"
		}
		return list
	case *ast.FencedCodeBlock:
		return markdownCode(string(node.Language(source)), codeBlockText(node, source))
	case *ast.CodeBlock:
		return markdownCode("", codeBlockText(node, source))
	case *east.Table:
		return markdownTableBox(newMarkdownTable(tableSpans(node, source), node.Alignments, media))
	case *mathBlock:
		if !node.closed { // still being written: not worth composing yet
			return markdownCode("latex", node.formula())
		}
		formula := newFlowText([]span{{math: node.formula(), text: node.formula()}}, size, colText)
		formula.center, formula.display = true, true
		return padded(4, 4, 0, 0, formula)
	}
	return renderChildren(node, source, ink, media)
}

// hasFormula tells whether a formula of its own line, whole, is in a block.
func hasFormula(block ast.Node) bool {
	found := false
	ast.Walk(block, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if formula, ok := node.(*mathBlock); ok && formula.closed {
			found = true
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return found
}

// withTeXHint puts under an answer's first formula how to see it drawn. The
// words are 1loop's: they are not copied with the answer.
func withTeXHint(formula fyne.CanvasObject) fyne.CanvasObject {
	how := newFlowText([]span{{text: "Shown as LaTeX. Install latex and dvipng to see formulas drawn."}}, 12, colMuted)
	how.center, how.notice = true, true
	return container.New(layout.NewCustomPaddedVBoxLayout(4), formula, how)
}

// renderChildren stacks a container block's blocks.
func renderChildren(node ast.Node, source []byte, ink color.Color, media *mdMedia) fyne.CanvasObject {
	var out []fyne.CanvasObject
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		out = append(out, renderNode(child, source, ink, media))
	}
	if len(out) == 1 {
		return out[0]
	}
	return container.New(layout.NewCustomPaddedVBoxLayout(12), out...)
}

// renderList lays a list out: bullets or numbers in a margin, items that
// wrap under themselves, sublists and the items' other blocks indented
// under their item. last is the list's last line of text, which ends it
// in copied text.
func renderList(list *ast.List, source []byte, level int, ink color.Color, last **flowText, media *mdMedia) fyne.CanvasObject {
	size := theme.TextSize()
	box := container.New(layout.NewCustomPaddedVBoxLayout(6))
	indent := float32(level) * 20
	number := list.Start
	hang := float32(24)
	if list.IsOrdered() { // every number has the room of the longest, so the texts line up
		last := strconv.Itoa(list.Start+max(list.ChildCount()-1, 0)) + "."
		width, _, _ := measureText(last, size, fyne.TextStyle{})
		hang = fyne.Max(hang, width+10)
	}
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		marker := [...]string{"•", "◦", "▪"}[min(level, 2)]
		if list.IsOrdered() {
			marker = strconv.Itoa(number) + "."
			number++
		}
		child := item.FirstChild()
		switch child.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			if box, ok := child.FirstChild().(*east.TaskCheckBox); ok {
				marker = taskOpen
				if box.IsChecked {
					marker = taskDone
				}
			}
			spans := inlineSpans(child, source)
			var pictures fyne.CanvasObject // an item's images and videos, under its text (markdown_media.go)
			if media != nil && hasMedia(spans) {
				var text, shown []span
				for _, s := range spans {
					if s.media == "" {
						text = append(text, s)
					} else {
						shown = append(shown, s)
					}
				}
				spans, pictures = text, media.paragraph(shown, size, ink)
			}
			if len(spans) > 0 { // a bullet whose text is not written yet waits
				entry := newFlowText(spans, size, ink)
				entry.marker, entry.hang, entry.tail = marker, hang, "\n"
				box.Add(padded(0, 0, indent, 0, entry))
				*last = entry
			}
			if pictures != nil {
				box.Add(padded(0, 0, indent+hang, 0, pictures))
			}
			child = child.NextSibling()
		}
		for ; child != nil; child = child.NextSibling() {
			if sublist, ok := child.(*ast.List); ok {
				box.Add(renderList(sublist, source, level+1, ink, last, media))
				continue
			}
			box.Add(padded(0, 0, indent+hang, 0, renderNode(child, source, ink, media)))
			*last = nil
		}
	}
	return box
}

// codeBlockText is a code block's text.
func codeBlockText(node ast.Node, source []byte) string {
	var code strings.Builder
	for i := 0; i < node.Lines().Len(); i++ {
		line := node.Lines().At(i)
		code.Write(line.Value(source))
	}
	return strings.TrimSuffix(code.String(), "\n")
}

// tableSpans are a table's cells, row by row, the header first.
func tableSpans(table *east.Table, source []byte) [][][]span {
	var rows [][][]span
	for row := table.FirstChild(); row != nil; row = row.NextSibling() {
		var cells [][]span
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, inlineSpans(cell, source))
		}
		rows = append(rows, cells)
	}
	return rows
}

func codeSpans(text string) []span {
	lines := strings.Split(text, "\n")
	spans := make([]span, 0, len(lines)*2)
	for i, line := range lines {
		if i > 0 {
			spans = append(spans, span{hard: true})
		}
		spans = append(spans, span{text: line})
	}
	return spans
}

// markdownCode frames a fenced block with its language and a copy button.
func markdownCode(lang, text string) fyne.CanvasObject {
	return newMarkdownCode(lang, text).box
}

func newMarkdownCode(lang, text string) *codeView {
	code := newFlowText(codeSpans(text), 13, colText)
	code.mono = true
	scroll := newSideScroll(code)
	bar := newCodeBar(scroll, false)
	upright := newCodeBar(scroll, true)
	label := lang
	if label == "" {
		label = "code"
	}
	cv := &codeView{lang: lang, text: text, code: code}
	var copyButton *tapRow
	copyButton = newRow("Copy", iconCopy, styleChip, func() {
		fyne.CurrentApp().Clipboard().SetContent(cv.text)
		copyButton.SetText("Copied")
		time.AfterFunc(1400*time.Millisecond, func() { fyne.Do(func() { copyButton.SetText("Copy") }) })
	})
	header := container.NewBorder(nil, nil, padded(0, 0, 10, 0, textLine(label, 12, colMuted)), copyButton)
	rule := canvas.NewRectangle(colBorderSoft)
	rule.SetMinSize(fyne.NewSize(0, 1))
	// The block's own bars are hidden: codeBar under the text is the one bar.
	hidden := container.NewThemeOverride(scroll, chatScrollTheme{flatScrollTheme{loopTheme{theme.DefaultTheme()}}})
	frame := container.New(&codeFrame{scroll: scroll}, hidden)
	body := container.NewBorder(container.NewVBox(padded(2, 2, 0, 2, header), rule), nil, nil, nil,
		padded(10, 12, 12, 12, container.NewBorder(nil, bar, nil, upright, frame)))
	cv.box = surface(body, colCode, colBorderSoft, 10, 0)
	return cv
}

// ---------------------------------------------------------------------------
// markdownTable: a real grid with a header row, row rules and wrapping cells.

type markdownTable struct {
	widget.BaseWidget
	cells   [][]*flowText
	weights []float32
	minimum []float32 // widest single word per column: never broken
	width   float32   // last laid out width, used to size wrapped rows
	// pictures are each cell's images, under its text, in the preview of
	// an issue or a pull request (markdown_media.go); stale says one has
	// loaded since the rows were measured.
	pictures [][][]*remoteImage
	stale    bool
}

// selPieces gives the selection layer the cells' text, row by row, as
// tab-separated columns.
func (table *markdownTable) selPieces() []selPiece {
	var pieces []selPiece
	for _, row := range table.cells {
		for _, cell := range row {
			for _, piece := range cell.selPieces() {
				piece.at = piece.at.Add(cell.Position())
				pieces = append(pieces, piece)
			}
		}
	}
	return pieces
}

// linkAt and Tapped pass on to the cell under the pointer.
func (table *markdownTable) linkAt(at fyne.Position) string {
	for _, row := range table.cells {
		for _, cell := range row {
			if link := cell.linkAt(at.Subtract(cell.Position())); link != "" {
				return link
			}
		}
	}
	return ""
}

func (table *markdownTable) Tapped(e *fyne.PointEvent) { openLink(table.linkAt(e.Position)) }

// tableFrame gives a table its natural height and at least the width its
// longest words need: past the chat's width, it scrolls sideways.
type tableFrame struct {
	table  *markdownTable
	scroll *sideScroll
	bar    *codeBar
}

const tableBarGap = 4

func markdownTableBox(table *markdownTable) fyne.CanvasObject {
	scroll := newSideScroll(table)
	bar := newCodeBar(scroll, false)
	// The scroll's own bars are hidden, as in a code block (code_scrollbar.go).
	hidden := container.NewThemeOverride(scroll, chatScrollTheme{flatScrollTheme{loopTheme{theme.DefaultTheme()}}})
	return container.New(&tableFrame{table: table, scroll: scroll, bar: bar}, hidden, bar)
}

func (frame *tableFrame) MinSize([]fyne.CanvasObject) fyne.Size {
	height := frame.table.MinSize().Height
	if frame.table.width > frame.scroll.Size().Width+1 {
		height += tableBarGap + codeBarThickness
	}
	return fyne.NewSize(0, height)
}

func (frame *tableFrame) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	frame.table.width = fyne.Max(size.Width, frame.table.narrowest())
	height := frame.table.MinSize().Height
	objects[0].Move(fyne.NewPos(0, 0))
	objects[0].Resize(fyne.NewSize(size.Width, height))
	frame.bar.Move(fyne.NewPos(0, height+tableBarGap))
	frame.bar.Resize(fyne.NewSize(size.Width, codeBarThickness))
	frame.bar.Hidden = frame.table.width <= size.Width+1
}

// narrowest is the least width that breaks no word.
func (table *markdownTable) narrowest() float32 {
	width := float32(0)
	for _, w := range table.minimum {
		width += w + 2*cellPadX
	}
	return width
}

func newMarkdownTable(rows [][][]span, aligned []east.Alignment, media *mdMedia) *markdownTable {
	table := &markdownTable{width: 600}
	columns := len(rows[0])
	table.weights = make([]float32, columns)
	table.minimum = make([]float32, columns)
	for r, cells := range rows {
		var row []*flowText
		pictures := make([][]*remoteImage, columns)
		for c := 0; c < columns; c++ {
			var cell []span
			if c < len(cells) {
				cell = cells[c]
			}
			if media != nil && hasMedia(cell) {
				var text []span
				for _, s := range cell {
					if s.media == "" || s.video || videoAddress(s.media) {
						text = append(text, s) // a video stays a link here
						continue
					}
					picture := newRemoteImage(s, theme.TextSize(), media)
					picture.loaded = func() { table.stale = true }
					pictures[c] = append(pictures[c], picture)
				}
				cell = text
				// Room for a picture, as for a long text.
				table.weights[c] = fyne.Max(table.weights[c], 320)
				table.minimum[c] = fyne.Max(table.minimum[c], 120)
			}
			flow := newFlowText(cell, theme.TextSize(), colText)
			flow.bold = r == 0 // the header row
			if c < len(aligned) {
				flow.center = aligned[c] == east.AlignCenter
				flow.right = aligned[c] == east.AlignRight
			}
			flow.tail = "\t"
			if c == columns-1 {
				flow.tail = "\n"
			}
			row = append(row, flow)
			// A little slack, so a word that fits is never pushed to a new line.
			natural, widest := flow.extent()
			table.weights[c] = fyne.Max(table.weights[c], fyne.Min(natural+4, 320))
			table.minimum[c] = fyne.Max(table.minimum[c], fyne.Min(widest, 320)+4)
		}
		table.cells = append(table.cells, row)
		table.pictures = append(table.pictures, pictures)
	}
	table.ExtendBaseWidget(table)
	return table
}

// cellHeight is a cell's text and pictures' height in width: the pictures
// are under the text, 6 apart.
func (table *markdownTable) cellHeight(r, c int, width float32) float32 {
	cell := table.cells[r][c]
	cell.Resize(fyne.NewSize(width, 10))
	height := float32(0)
	if len(cell.spans) > 0 || len(table.pictures[r][c]) == 0 {
		height = cell.MinSize().Height
	}
	for _, picture := range table.pictures[r][c] {
		if height > 0 {
			height += 6
		}
		height += picture.heightAt(width)
	}
	return height
}

func (table *markdownTable) CreateRenderer() fyne.WidgetRenderer {
	renderer := &tableRenderer{table: table, frame: canvas.NewRectangle(colCode), head: canvas.NewRectangle(colRaised)}
	renderer.frame.CornerRadius = rounded(10)
	renderer.frame.StrokeColor = colBorder
	renderer.frame.StrokeWidth = 1
	renderer.head.CornerRadius = rounded(9)
	for range table.cells[1:] {
		rule := canvas.NewRectangle(colBorderSoft)
		renderer.rules = append(renderer.rules, rule)
	}
	return renderer
}

type tableRenderer struct {
	table *markdownTable
	frame *canvas.Rectangle
	head  *canvas.Rectangle
	rules []*canvas.Rectangle
	// Fyne asks every object for its MinSize on every frame; measuring the
	// table lays out each cell, so the height is kept for its width.
	measuredAt float32
	height     float32
}

const cellPadX, cellPadY = float32(12), float32(8)

func (renderer *tableRenderer) columns(width float32) []float32 {
	total := float32(0)
	for _, w := range renderer.table.weights {
		total += w + 2*cellPadX
	}
	widths := make([]float32, len(renderer.table.weights))
	chrome := 2 * cellPadX
	// Too wide: each column has its longest word, and what is left goes to
	// those that would use it.
	least := renderer.table.narrowest()
	room, wanted := fyne.Max(width-least, 0), float32(0)
	for i, w := range renderer.table.weights {
		wanted += fyne.Max(w-renderer.table.minimum[i], 0)
	}
	for i, w := range renderer.table.weights {
		if total <= width {
			widths[i] = w + chrome
			continue
		}
		widths[i] = renderer.table.minimum[i] + chrome
		if wanted > 0 {
			widths[i] += room * fyne.Max(w-renderer.table.minimum[i], 0) / wanted
		}
	}
	return widths
}

func (renderer *tableRenderer) rowHeights(width float32) []float32 {
	widths := renderer.columns(width)
	heights := make([]float32, len(renderer.table.cells))
	for i, row := range renderer.table.cells {
		for c := range row {
			heights[i] = fyne.Max(heights[i], renderer.table.cellHeight(i, c, widths[c]-2*cellPadX)+2*cellPadY)
		}
	}
	return heights
}

func (renderer *tableRenderer) MinSize() fyne.Size {
	if renderer.height == 0 || renderer.measuredAt != renderer.table.width || renderer.table.stale {
		renderer.measuredAt, renderer.height, renderer.table.stale = renderer.table.width, 0, false
		for _, h := range renderer.rowHeights(renderer.table.width) {
			renderer.height += h
		}
	}
	return fyne.NewSize(renderer.table.narrowest(), renderer.height)
}

func (renderer *tableRenderer) Layout(size fyne.Size) {
	renderer.table.width = size.Width
	widths := renderer.columns(size.Width)
	heights := renderer.rowHeights(size.Width)
	tableWidth := float32(0)
	for _, w := range widths {
		tableWidth += w
	}
	y := float32(0)
	for i, row := range renderer.table.cells {
		x := float32(0)
		for c, cell := range row {
			width := widths[c] - 2*cellPadX
			cell.Move(fyne.NewPos(x+cellPadX, y+cellPadY))
			at := y + cellPadY
			if pictures := renderer.table.pictures[i][c]; len(pictures) > 0 {
				text := float32(0)
				if len(cell.spans) > 0 {
					text = cell.MinSize().Height
					at += text + 6
				}
				cell.Resize(fyne.NewSize(width, text))
				for _, picture := range pictures {
					h := picture.heightAt(width)
					picture.Move(fyne.NewPos(x+cellPadX, at))
					picture.Resize(fyne.NewSize(width, h))
					at += h + 6
				}
			} else {
				cell.Resize(fyne.NewSize(width, heights[i]-2*cellPadY))
			}
			x += widths[c]
		}
		if i > 0 {
			renderer.rules[i-1].Move(fyne.NewPos(0, y))
			renderer.rules[i-1].Resize(fyne.NewSize(tableWidth, 1))
		}
		y += heights[i]
	}
	renderer.frame.Resize(fyne.NewSize(tableWidth, y))
	renderer.head.Move(fyne.NewPos(1, 1))
	renderer.head.Resize(fyne.NewSize(tableWidth-2, heights[0]-1))
}

func (renderer *tableRenderer) Refresh() {
	renderer.Layout(renderer.table.Size())
	renderer.frame.Refresh()
	renderer.head.Refresh()
	for _, row := range renderer.table.cells {
		for _, cell := range row {
			cell.Refresh()
		}
	}
	for _, row := range renderer.table.pictures {
		for _, pictures := range row {
			for _, picture := range pictures {
				picture.Refresh()
			}
		}
	}
}

func (renderer *tableRenderer) Objects() []fyne.CanvasObject {
	objects := []fyne.CanvasObject{renderer.frame, renderer.head}
	for _, rule := range renderer.rules {
		objects = append(objects, rule)
	}
	for _, row := range renderer.table.cells {
		for _, cell := range row {
			objects = append(objects, cell)
		}
	}
	for _, row := range renderer.table.pictures {
		for _, pictures := range row {
			for _, picture := range pictures {
				objects = append(objects, picture)
			}
		}
	}
	return objects
}

func (renderer *tableRenderer) Destroy() {}
