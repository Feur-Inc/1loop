// SPDX-License-Identifier: MPL-2.0

package ui

// Reading a long chat ahead. Its widgets are made on the interface's thread,
// a few milliseconds a frame (chat_loading.go), but most of what a message
// costs is plain computing: parsing its Markdown, shaping its words, and
// breaking its paragraphs into lines to know their height. That part is done
// here on other cores, from the first message on, a little ahead of the
// interface, by the same code (flowText.flow, measuring only). What is not
// ready when the interface gets there, or was measured for another width, it
// does itself: the result is the same, only sooner.

import (
	"image/color"
	"runtime"
	"sync/atomic"

	"fyne.io/fyne/v2"
	fynedriver "fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/theme"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"

	"1loop/internal/agent"
)

// chatWarmers bounds the goroutines. More of them compete with the window's
// own thread and the garbage collector: the waiting ring then skips frames.
const chatWarmers = 3

// chatWarm is a chat being read ahead.
type chatWarm struct {
	texts    []warmText
	reads    []atomic.Pointer[readMarkdown]
	next     atomic.Int64 // the message to read next
	stopped  atomic.Bool
	width    float32 // the rows'
	textSize float32 // theme.TextSize
	padding  float32 // theme.InnerPadding
	gap      float32 // theme.Padding
	fonts    map[fyne.TextStyle]fyne.Resource
	round    uint64 // measuresFonts, for these fonts
}

// warmText is a message's text: strings do not change, the chat's items may.
type warmText struct {
	text string
	kind string // the item's
}

// warmChat starts reading the items ahead, for rows of this width; nil when
// there is no core for it, or nothing to measure with.
func warmChat(items []agent.ChatItem, width float32) *chatWarm {
	warmers := min(chatWarmers, runtime.GOMAXPROCS(0)-1)
	if warmers <= 0 || width <= 0 || fynedriver.TextMeasurer == nil {
		return nil
	}
	// What belongs to the interface (the theme, the chat's items) is read
	// here, on its goroutine.
	warm := &chatWarm{
		texts: make([]warmText, len(items)), reads: make([]atomic.Pointer[readMarkdown], len(items)),
		width: width, textSize: theme.TextSize(), padding: theme.InnerPadding(), gap: theme.Padding(), fonts: map[fyne.TextStyle]fyne.Resource{},
		round: measuresFonts.Load(),
	}
	for i := range items {
		if kind := items[i].Kind; kind == "assistant" || kind == "user" && items[i].From == nil {
			warm.texts[i] = warmText{items[i].Text, kind}
		}
	}
	fonts := theme.CurrentForWidget(nil)
	for i := range 8 {
		style := fyne.TextStyle{Bold: i&1 != 0, Italic: i&2 != 0, Monospace: i&4 != 0}
		warm.fonts[style] = fonts.Font(style)
	}
	for range warmers {
		go warm.run()
	}
	return warm
}

func (warm *chatWarm) stop() {
	if warm != nil {
		warm.stopped.Store(true)
	}
}

// take gives a message as read, once, if it is.
func (warm *chatWarm) take(index int) *readMarkdown {
	if warm == nil || index >= len(warm.reads) {
		return nil
	}
	// The interface is here: reading this one, or one before, is of no use
	// any more.
	for at := warm.next.Load(); at <= int64(index) && !warm.next.CompareAndSwap(at, int64(index)+1); at = warm.next.Load() {
	}
	return warm.reads[index].Swap(nil)
}

func (warm *chatWarm) run() {
	words := &warmWords{measure: fynedriver.TextMeasurer(warm.fonts), fonts: warm.round, known: map[measureKey]measured{}}
	for !warm.stopped.Load() && measuresFonts.Load() == warm.round {
		i := int(warm.next.Add(1)) - 1
		if i >= len(warm.texts) {
			return
		}
		text := warm.texts[i]
		if text.text == "" {
			continue
		}
		var read *readMarkdown
		if text.kind == "user" {
			read = &readMarkdown{text: text.text, sizes: warm.bubble(words, text.text)}
		} else {
			read = readMarkdownText(text.text)
			for _, node := range read.nodes {
				warm.block(words, node, read.source, warm.width, 0)
			}
		}
		words.share()
		warm.reads[i].Store(read)
	}
}

// bubble measures a message of the user's: its natural width, then its
// height in the bubble that gives it (appendItem, bubbleLayout).
func (warm *chatWarm) bubble(words *warmWords, text string) []flowSize {
	flow := flowText{spans: plainSpans(text), size: warm.textSize, tight: true}
	whole, ok := words.flow(&flow, extentWidth)
	if !ok {
		return nil
	}
	shape := bubbleLayout{natural: whole.natural, chrom: 2*warm.padding + 4, known: true}
	width := shape.width(warm.width) - 2 - 2 - warm.padding - warm.padding
	if size, ok := words.flow(&flow, width); ok {
		return []flowSize{whole, size}
	}
	return nil
}

// readTextKey is the node attribute that holds what was read of its text.
var readTextKey = []byte("1loop-read")

// readText is a paragraph's spans and what they measure at its width.
type readText struct {
	spans []span
	sizes []flowSize
}

// readSpans is a node's spans, with their sizes when it was read ahead.
func readSpans(node ast.Node, source []byte) ([]span, []flowSize) {
	if value, ok := node.Attribute(readTextKey); ok {
		if read, ok := value.(*readText); ok {
			return read.spans, read.sizes
		}
	}
	if source == nil {
		return nil, nil
	}
	return inlineSpans(node, source), nil
}

// newReadFlow is a node's text, with its sizes when it was read ahead.
func newReadFlow(node ast.Node, source []byte, size float32, ink color.Color) *flowText {
	spans, sizes := readSpans(node, source)
	flow := newFlowText(spans, size, ink)
	flow.sizes = sizes
	return flow
}

// block measures a block's text at the width renderNode and renderList give
// it, and notes it on its node. level is that of a list in it.
func (warm *chatWarm) block(words *warmWords, node ast.Node, source []byte, width float32, level int) {
	paragraph := func(node ast.Node, flow *flowText, width float32) {
		flow.spans = inlineSpans(node, source)
		read := &readText{spans: flow.spans}
		if size, ok := words.flow(flow, width); ok {
			read.sizes = []flowSize{size}
		}
		node.SetAttribute(readTextKey, read)
	}
	children := func(from ast.Node, width float32, level int) {
		for child := from; child != nil; child = child.NextSibling() {
			warm.block(words, child, source, width, level)
		}
	}
	switch node := node.(type) {
	case *ast.Heading:
		paragraph(node, &flowText{size: headingSizes[min(max(node.Level, 1), 6)-1], bold: true}, width)
	case *ast.Paragraph, *ast.TextBlock:
		paragraph(node, &flowText{size: warm.textSize}, width)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		flow := flowText{spans: codeSpans(codeBlockText(node, source)), size: 13, mono: true}
		if size, ok := words.flow(&flow, width); ok {
			node.SetAttribute(readTextKey, &readText{sizes: []flowSize{size}})
		}
	case *east.Table: // its columns share the width: its words only
		for i, row := range tableSpans(node, source) {
			for _, cell := range row {
				words.flow(&flowText{spans: cell, size: warm.textSize, bold: i == 0}, extentWidth)
			}
		}
	case *ast.Blockquote:
		children(node.FirstChild(), width-3-warm.gap-12, 0)
	case *ast.List:
		indent, number := float32(level)*20, node.Start
		for item := node.FirstChild(); item != nil; item = item.NextSibling() {
			child := item.FirstChild()
			marker := listMarker(node, child, level, number)
			number++
			switch child.(type) {
			case *ast.Paragraph, *ast.TextBlock:
				paragraph(child, &flowText{size: warm.textSize, hang: markerRoom(marker, warm.textSize, words.size)}, width-indent)
				child = child.NextSibling()
			}
			for ; child != nil; child = child.NextSibling() {
				if _, ok := child.(*ast.List); ok {
					warm.block(words, child, source, width, level+1)
				} else {
					warm.block(words, child, source, width-indent-24, 0)
				}
			}
		}
	default: // a formula, HTML: rare, left to the interface
	}
}

// warmWords measures words for one goroutine, and shares what it finds with
// the interface (measures).
type warmWords struct {
	measure fynedriver.TextMeasure
	fonts   uint64                  // measuresFonts, for the fonts it measures with
	known   map[measureKey]measured // met by this goroutine
	fresh   []measureKey            // of them, those not shared yet
	missed  bool                    // a word only the interface can measure was met
}

// size is measureText beside the interface.
func (words *warmWords) size(text string, size float32, style fyne.TextStyle) (width, height, base float32) {
	key := measureKey{text, size, style}
	value, ok := words.known[key]
	if !ok {
		measuresMu.RLock()
		value, ok = measures[key]
		measuresMu.RUnlock()
		if !ok {
			bounds, baseline, covered := words.measure(text, size, style)
			if !covered {
				words.missed = true
				return 0, 0, 0
			}
			value = measured{bounds.Width, bounds.Height, baseline}
			words.fresh = append(words.fresh, key)
		}
		words.known[key] = value
	}
	return value.width, value.height, value.base
}

// flow lays a block out at a width, only to measure it; ok is false when
// the interface has to.
func (words *warmWords) flow(flow *flowText, width float32) (size flowSize, ok bool) {
	for i := range flow.spans {
		if flow.spans[i].math != "" {
			return flowSize{}, false // a formula: typeset by the interface
		}
	}
	words.missed = false
	flow.measuring, flow.sizer = true, words.size
	flow.flow(width)
	return flowSize{width, flow.height, flow.natural, flow.widest, flow.hang, words.fonts}, !words.missed
}

// share gives the interface the sizes found since the last time, at once:
// it holds the lock for as little as it can. Those of fonts that changed
// meanwhile are dropped.
func (words *warmWords) share() {
	if len(words.fresh) == 0 {
		return
	}
	measuresMu.Lock()
	if measuresFonts.Load() == words.fonts {
		for _, key := range words.fresh {
			keepMeasure(key, words.known[key])
		}
	}
	measuresMu.Unlock()
	words.fresh = words.fresh[:0]
}
