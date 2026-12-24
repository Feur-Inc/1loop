// SPDX-License-Identifier: MPL-2.0

package ui

// Footnotes: [^1] in the text is a raised number, and the definitions
// ([^1]: …), wherever they are written, are listed at the end of the
// message. goldmark parses them, and numbers them in the order the text
// refers to them, as GitHub does.

import (
	"bytes"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// footnoteGap is the narrow space between two footnotes' numbers.
const footnoteGap = "\u2009"

// footnotes is goldmark's footnote extension, but for its HTML.
func footnotes() parser.Option {
	return parserOptions{
		parser.WithBlockParsers(util.Prioritized(extension.NewFootnoteBlockParser(), 999)),
		parser.WithInlineParsers(util.Prioritized(extension.NewFootnoteParser(), 101)),
		parser.WithASTTransformers(
			util.Prioritized(unusedFootnotes{}, 998),
			util.Prioritized(extension.NewFootnoteASTTransformer(), 999),
		),
	}
}

// parserOptions are several parser options given as one.
type parserOptions []parser.Option

func (options parserOptions) SetParserOption(config *parser.Config) {
	for _, option := range options {
		option.SetParserOption(config)
	}
}

// unusedFootnotes numbers the definitions nothing refers to after the
// others: goldmark drops them, and their text would be missing from the
// answer (or not there yet, while it is being written).
type unusedFootnotes struct{}

func (unusedFootnotes) Transform(document *ast.Document, reader text.Reader, _ parser.Context) {
	if !bytes.Contains(reader.Source(), []byte("[^")) {
		return
	}
	ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		list, ok := node.(*east.FootnoteList)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		for child := list.FirstChild(); child != nil; child = child.NextSibling() {
			if note := child.(*east.Footnote); note.Index < 0 {
				list.Count++
				note.Index = list.Count
			}
		}
		return ast.WalkStop, nil // a message has one list
	})
}

// footnoteMark is a footnote's number, raised.
func footnoteMark(index int) string {
	var mark strings.Builder
	for _, digit := range strconv.Itoa(index) {
		mark.WriteString([]string{"⁰", "¹", "²", "³", "⁴", "⁵", "⁶", "⁷", "⁸", "⁹"}[digit-'0'])
	}
	return mark.String()
}

// footnoteRefs are the numbers of the footnotes a block refers to.
func footnoteRefs(block ast.Node, source []byte) string {
	if !bytes.Contains(source, []byte("[^")) {
		return ""
	}
	var refs []string
	ast.Walk(block, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if link, ok := node.(*east.FootnoteLink); ok && entering {
			refs = append(refs, strconv.Itoa(link.Index))
		}
		return ast.WalkContinue, nil
	})
	return strings.Join(refs, " ")
}

// footnoteSource is what the definitions are written as: the list is drawn
// again when it changes.
func footnoteSource(list *east.FootnoteList, source []byte) string {
	var out strings.Builder
	ast.Walk(list, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || node.Type() != ast.TypeBlock {
			return ast.WalkContinue, nil
		}
		out.WriteString(node.Kind().String())
		switch node := node.(type) { // what their lines do not say
		case *mathBlock:
			out.WriteString(node.formula())
			out.WriteString(strconv.FormatBool(node.closed))
		case *ast.FencedCodeBlock:
			out.Write(node.Language(source))
		}
		out.WriteByte('\n')
		if lines := node.Lines(); lines != nil {
			for i := 0; i < lines.Len(); i++ {
				line := lines.At(i)
				out.Write(line.Value(source))
			}
		}
		return ast.WalkContinue, nil
	})
	return out.String()
}

// renderFootnotes lists the definitions under a short rule, smaller than
// the text.
func renderFootnotes(list *east.FootnoteList, source []byte, media *mdMedia) fyne.CanvasObject {
	const size = 12.5
	rule := canvas.NewRectangle(colBorder)
	rule.SetMinSize(fyne.NewSize(96, 1))
	box := container.New(layout.NewCustomPaddedVBoxLayout(5), padded(4, 3, 0, 0, container.NewHBox(rule)))
	var last *flowText
	for note := list.FirstChild(); note != nil; note = note.NextSibling() {
		marker := strconv.Itoa(note.(*east.Footnote).Index) + "."
		child := note.FirstChild()
		var spans []span
		if child != nil && (child.Kind() == ast.KindParagraph || child.Kind() == ast.KindTextBlock) {
			spans = inlineSpans(child, source)
			child = child.NextSibling()
		}
		entry := newFlowText(spans, size, colMuted)
		entry.marker, entry.hang, entry.tail = marker, 24, "\n"
		if width, _, _ := measureText(marker, size, fyne.TextStyle{}); width+10 > entry.hang {
			entry.hang = width + 10
		}
		box.Add(entry)
		last = entry
		for ; child != nil; child = child.NextSibling() {
			if child.Kind() == east.KindFootnoteBacklink { // a web page's way back to the text
				continue
			}
			box.Add(padded(0, 0, entry.hang, 0, renderNode(child, source, colMuted, media)))
		}
	}
	if last != nil {
		last.tail = "\n\n"
	}
	return box
}
