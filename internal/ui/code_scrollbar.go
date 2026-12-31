// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/scrollbar"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// The bars of a code block (#792). Fyne's own bars sit at the block's edges,
// so a block taller than the chat's view hides its bottom one, and the lines
// past the edge can be reached only by a wheel that may not be there. These
// bars sit beside the text instead: the sideways one under it, the upright one
// at its right, in reach however tall the block is. The block's own bars are
// hidden (chatScrollTheme). They are Fyne's scrollbar package, turned to the
// block's axis.

const codeBarThickness = 8

// codeMaxHeight caps a block's height: a taller block scrolls inside itself,
// and its bars stay in reach.
const codeMaxHeight = 360

// codeFrame gives a code block its height: its text's, up to codeMaxHeight.
type codeFrame struct{ scroll *sideScroll }

func (frame *codeFrame) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(0, fyne.Min(frame.scroll.Content.MinSize().Height, codeMaxHeight))
}

func (frame *codeFrame) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, object := range objects {
		object.Move(fyne.NewPos(0, 0))
		object.Resize(size)
	}
}

// codeInside places a code block's text and its bars. Each bar takes room
// that the other may need for the text, and each needs it only for the view
// the last layout left: again, until they agree. Placed once, a text that
// just fits kept bars it does not need, and its message a height too tall.
type codeInside struct {
	border       fyne.Layout
	bar, upright *codeBar
}

func (inside *codeInside) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return inside.border.MinSize(objects)
}

func (inside *codeInside) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for i := 0; i < 4; i++ {
		under, beside := inside.bar.MinSize(), inside.upright.MinSize()
		inside.border.Layout(objects, size)
		if inside.bar.MinSize() == under && inside.upright.MinSize() == beside {
			return
		}
	}
}

// codeBar is one of a code block's bars: sideways (under the text) or upright
// (at its right).
type codeBar struct {
	widget.BaseWidget
	scroll   *sideScroll
	vertical bool
	dragging bool
	grab     float32 // where in the thumb the drag holds it
}

func newCodeBar(scroll *sideScroll, vertical bool) *codeBar {
	bar := &codeBar{scroll: scroll, vertical: vertical}
	bar.ExtendBaseWidget(bar)
	// Fyne moves the offset itself on a wheel, a swipe or a key: the thumbs follow.
	before := scroll.OnScrolled
	scroll.OnScrolled = func(position fyne.Position) {
		if before != nil {
			before(position)
		}
		bar.Refresh()
	}
	return bar
}

// metrics are the code's view, its content and its offset along the bar's axis.
func (bar *codeBar) metrics() (view, content, offset float32) {
	if bar.vertical {
		return bar.scroll.Size().Height, bar.scroll.Content.MinSize().Height, bar.scroll.Offset.Y
	}
	return bar.scroll.Size().Width, bar.scroll.Content.MinSize().Width, bar.scroll.Offset.X
}

// along is a position on the bar's axis.
func (bar *codeBar) along(p fyne.Position) float32 {
	if bar.vertical {
		return p.Y
	}
	return p.X
}

// alongDelta is a drag's movement along the bar's axis.
func (bar *codeBar) alongDelta(d fyne.Delta) float32 {
	if bar.vertical {
		return d.DY
	}
	return d.DX
}

// MinSize is the bar's thickness while the code overflows its view along the
// bar's axis, and nothing otherwise: a short block leaves no gap.
func (bar *codeBar) MinSize() fyne.Size {
	view, content, _ := bar.metrics()
	if content <= view+1 {
		return fyne.NewSize(0, 0)
	}
	if bar.vertical {
		return fyne.NewSize(codeBarThickness, 0)
	}
	return fyne.NewSize(0, codeBarThickness)
}

func (bar *codeBar) trackLength() float32 {
	if bar.vertical {
		return bar.Size().Height
	}
	return bar.Size().Width
}

func (bar *codeBar) thumb() (length, pos float32, ok bool) {
	view, content, offset := bar.metrics()
	return scrollbar.Thumb(bar.trackLength(), view, content, offset)
}

func (bar *codeBar) setOffset(offset float32) {
	view, content, _ := bar.metrics()
	offset = fyne.Min(fyne.Max(0, offset), fyne.Max(0, content-view))
	if bar.vertical {
		bar.scroll.ScrollToOffset(fyne.NewPos(bar.scroll.Offset.X, offset))
	} else {
		bar.scroll.ScrollToOffset(fyne.NewPos(offset, bar.scroll.Offset.Y))
	}
	bar.Refresh()
}

func (bar *codeBar) Dragged(e *fyne.DragEvent) {
	length, pos, ok := bar.thumb()
	if !ok {
		return
	}
	if !bar.dragging {
		bar.dragging = true
		bar.grab = scrollbar.Grab(bar.along(e.Position)-bar.alongDelta(e.Dragged), length, pos) // from where the press was
	}
	view, content, _ := bar.metrics()
	bar.setOffset(scrollbar.OffsetFor(bar.trackLength(), view, content, length, bar.along(e.Position)-bar.grab))
}

func (bar *codeBar) DragEnd() {
	bar.dragging = false
	bar.Refresh()
}

// Tapped pages towards the tap, as the chat's bar does.
func (bar *codeBar) Tapped(e *fyne.PointEvent) {
	length, pos, ok := bar.thumb()
	if !ok {
		return
	}
	view, _, offset := bar.metrics()
	switch {
	case bar.along(e.Position) < pos:
		bar.setOffset(offset - scrollbar.Page(view))
	case bar.along(e.Position) > pos+length:
		bar.setOffset(offset + scrollbar.Page(view))
	}
}

// Scrolled: the wheel over a bar moves the code, and the rest goes on to the
// conversation, as anywhere on the block.
func (bar *codeBar) Scrolled(e *fyne.ScrollEvent) {
	bar.scroll.Scrolled(e)
}

func (bar *codeBar) CreateRenderer() fyne.WidgetRenderer {
	renderer := &codeBarRenderer{bar: bar, track: canvas.NewRectangle(color.Transparent), thumb: canvas.NewRectangle(color.Transparent)}
	renderer.Refresh()
	return renderer
}

type codeBarRenderer struct {
	bar   *codeBar
	track *canvas.Rectangle
	thumb *canvas.Rectangle
}

func (renderer *codeBarRenderer) Layout(size fyne.Size) {
	bar := renderer.bar
	view, content, offset := bar.metrics()
	track := size.Width
	if bar.vertical {
		track = size.Height
	}
	length, pos, ok := scrollbar.Thumb(track, view, content, offset)
	renderer.track.Resize(size)
	renderer.thumb.Hidden = !ok
	if bar.vertical {
		renderer.thumb.Move(fyne.NewPos(2, pos))
		renderer.thumb.Resize(fyne.NewSize(size.Width-4, length))
	} else {
		renderer.thumb.Move(fyne.NewPos(pos, 2))
		renderer.thumb.Resize(fyne.NewSize(length, size.Height-4))
	}
	canvas.Refresh(renderer.track)
	canvas.Refresh(renderer.thumb)
}

func (renderer *codeBarRenderer) Refresh() {
	_, thumbColor, trackColor := scrollbar.Look(theme.CurrentForWidget(renderer.bar), renderer.bar.dragging)
	renderer.track.FillColor = trackColor
	renderer.thumb.FillColor = thumbColor
	renderer.Layout(renderer.bar.Size())
}

func (renderer *codeBarRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{renderer.track, renderer.thumb}
}

func (renderer *codeBarRenderer) MinSize() fyne.Size {
	return renderer.bar.MinSize()
}

func (renderer *codeBarRenderer) Destroy() {}
