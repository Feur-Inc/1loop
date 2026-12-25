// SPDX-License-Identifier: MPL-2.0
// 1loop addition: what the last frame painted, to paint only what differs.

package glfw

import (
	"hash/maphash"
	"image/color"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/internal"
	"fyne.io/fyne/v2/internal/cache"
	"fyne.io/fyne/v2/internal/driver/common"
)

// maxAreas is how many separate places a frame paints alone: the work ring,
// the line being written, a counter.
const maxAreas = 4

// scene is what the last frame of a window painted. A layout that moves its
// objects away and back, or refreshes what did not change, asks for a frame
// like any change: comparing what each object would paint with what it
// painted tells the places that really differ, whoever asked.
type scene struct {
	frame        uint64
	valid        bool // the last frame's record holds
	size         fyne.Size
	scale, texel float32

	last, now []sceneItem  // what each frame painted, in order
	areas     []damageArea // the places that differ
	blurs     []damageArea
	whole     bool // too much differs, or it cannot be told where
	index     int  // of the last node both frames painted
}

// sceneItem is an object a frame paints.
type sceneItem struct {
	node   *common.RenderCacheNode
	pos    fyne.Position
	clip   *internal.ClipItem // nil: the window
	hidden bool               // what is painted after it covers it
}

// begin starts the record of a frame of c.
func (s *scene) begin(c *glCanvas) {
	s.frame++
	s.last, s.now = s.now, s.last[:0]
	s.areas, s.blurs = s.areas[:0], s.blurs[:0]
	s.whole = !s.valid || s.size != c.size || s.scale != c.scale || s.texel != c.texScale
	s.valid, s.size, s.scale, s.texel = true, c.size, c.scale, c.texScale
	s.index = -1
}

// cover marks the objects that opaque ones painted after them cover: the
// window's background under a panel's, a panel's under a page.
func (s *scene) cover() {
	if len(s.blurs) > 0 {
		return // a blur between them reads what lies under
	}
	var over [6]damageArea
	count := 0
	for i := len(s.now) - 1; i >= 0; i-- {
		item := &s.now[i]
		area := damageArea{item.node.Painted.Pos, item.node.Painted.Size}
		for _, o := range over[:count] {
			if area.pos.X >= o.pos.X && area.pos.Y >= o.pos.Y &&
				area.pos.X+area.size.Width <= o.pos.X+o.size.Width && area.pos.Y+area.size.Height <= o.pos.Y+o.size.Height {
				item.hidden = true
				break
			}
		}
		if item.hidden || count == len(over) || area.surface() < s.size.Width*s.size.Height/50 {
			continue
		}
		if solid, ok := s.solid(item); ok {
			over[count] = solid
			count++
		}
	}
}

// solid is the area where item is painted opaque, whatever is under it.
func (s *scene) solid(item *sceneItem) (area damageArea, ok bool) {
	rect, ok := item.node.Obj().(*canvas.Rectangle)
	if !ok || clear(rect.FillColor) || rect.StrokeWidth != 0 || rect.Aspect != 0 || rect.CornerRadius != 0 || rect.TopLeftCornerRadius != 0 ||
		rect.TopRightCornerRadius != 0 || rect.BottomLeftCornerRadius != 0 || rect.BottomRightCornerRadius != 0 {
		return area, false
	}
	if _, _, _, alpha := rect.FillColor.RGBA(); alpha != 0xffff {
		return area, false
	}
	area = damageArea{item.pos, rect.Size()}
	window := damageArea{size: s.size}
	if item.clip != nil {
		clip := damageArea{}
		clip.pos, clip.size = item.clip.Rect()
		area = area.within(clip)
	}
	// Its edges are antialiased, and rounded to a pixel, but not past the
	// window's.
	x1, y1, x2, y2 := area.pos.X, area.pos.Y, area.pos.X+area.size.Width, area.pos.Y+area.size.Height
	if x1 > 0 {
		x1++
	}
	if y1 > 0 {
		y1++
	}
	if x2 < window.size.Width {
		x2--
	}
	if y2 < window.size.Height {
		y2--
	}
	area = damageArea{fyne.NewPos(x1, y1), fyne.NewSize(x2-x1, y2-y1)}
	return area, !area.empty()
}

// see records what painting node at pos within clip gives.
func (s *scene) see(node *common.RenderCacheNode, pos fyne.Position, clip *internal.ClipItem) {
	bounds := damageArea{size: s.size}
	if clip != nil {
		bounds.pos, bounds.size = clip.Rect()
	}
	area, look, ok := s.look(node.Obj(), pos, bounds)
	if !ok {
		return
	}
	if blur, is := node.Obj().(*canvas.Blur); is {
		// It paints what lies beside it too.
		s.blurs = append(s.blurs, damageArea{pos, blur.Size()}.grown(blur.Radius*1.5+damageMargin))
	}
	was := node.Painted
	known := was.Frame == s.frame-1 && was.Frame > 0
	if known {
		if was.Index < s.index {
			s.whole = true // drawn in another order
		}
		s.index = was.Index
	}
	if !s.whole && (!known || was.Look != look) {
		s.differs(area)
		if known {
			s.differs(damageArea{was.Pos, was.Size})
		}
	}
	node.Painted = common.Painted{Pos: area.pos, Size: area.size, Look: look, Frame: s.frame, Index: len(s.now)}
	s.now = append(s.now, sceneItem{node: node, pos: pos, clip: clip})
}

// end ends the record: small says whether painting s.areas alone gives the
// frame, for less than painting it whole.
func (s *scene) end() (small bool) {
	for i := range s.last {
		node := s.last[i].node
		if !s.whole && node.Painted.Frame < s.frame { // no longer there
			s.differs(damageArea{node.Painted.Pos, node.Painted.Size})
		}
		s.last[i] = sceneItem{} // a chat left is not kept by it
	}
	if s.whole {
		return false
	}
	for _, area := range s.areas {
		for _, blur := range s.blurs {
			if area.overlaps(blur.pos, blur.size) {
				return false // it reads what is under it
			}
		}
	}
	return true
}

// pixel is the size of a pixel of the screen.
func (s *scene) pixel() float32 { return 1 / (s.scale * s.texel) }

// pixels is area in whole pixels, with one more around it: what is painted
// is rounded to pixels, within a clip that is too. At a scale of 1.25 the
// row of pixels beside an area cut in one was cleared, and left so.
func (s *scene) pixels(area damageArea) damageArea {
	per := s.scale * s.texel
	down := func(v float32) float32 { return (float32(math.Floor(float64(v*per))) - 1) / per }
	up := func(v float32) float32 { return (float32(math.Ceil(float64(v*per))) + 1) / per }
	x1, y1 := down(area.pos.X), down(area.pos.Y)
	x2, y2 := up(area.pos.X+area.size.Width), up(area.pos.Y+area.size.Height)
	return damageArea{fyne.NewPos(x1, y1), fyne.NewSize(x2-x1, y2-y1)}.within(damageArea{size: s.size})
}

// differs adds an area to those to paint.
func (s *scene) differs(area damageArea) {
	if s.whole || area.empty() {
		return
	}
	area = s.pixels(area)
	for { // areas never overlap: what they share would be painted twice
		joined := false
		for i, other := range s.areas {
			if area.overlaps(other.pos, other.size) {
				area = area.with(other)
				s.areas = append(s.areas[:i], s.areas[i+1:]...)
				joined = true
				break
			}
		}
		if joined {
			continue
		}
		if len(s.areas) < maxAreas {
			break
		}
		best, least := 0, float32(math.MaxFloat32)
		for i, other := range s.areas {
			if more := area.with(other).surface() - other.surface(); more < least {
				best, least = i, more
			}
		}
		area = area.with(s.areas[best])
		s.areas = append(s.areas[:best], s.areas[best+1:]...)
	}
	s.areas = append(s.areas, area)
	total := float32(0)
	for _, a := range s.areas {
		total += a.surface()
	}
	if total > s.size.Width*s.size.Height/2 {
		s.whole = true // as well painted whole
	}
}

// look is the area obj may paint and a hash of all that decides its pixels.
// ok is false when it paints nothing.
func (s *scene) look(obj fyne.CanvasObject, pos fyne.Position, clip damageArea) (area damageArea, look uint64, ok bool) {
	h := hasher(1469598103934665603)
	size := obj.Size()
	area = damageArea{pos, size}
	pad := float32(damageMargin)
	textured := false
	switch o := obj.(type) {
	case *canvas.Rectangle:
		if clear(o.FillColor) && (clear(o.StrokeColor) || o.StrokeWidth == 0) {
			return area, 0, false
		}
		pad += o.StrokeWidth
		h.add(1)
		h.colour(o.FillColor)
		h.colour(o.StrokeColor)
		h.floats(o.StrokeWidth, o.CornerRadius, o.Aspect, o.TopRightCornerRadius, o.TopLeftCornerRadius, o.BottomRightCornerRadius, o.BottomLeftCornerRadius)
	case *canvas.Circle:
		pad += o.StrokeWidth
		h.add(2)
		h.colour(o.FillColor)
		h.colour(o.StrokeColor)
		h.floats(o.StrokeWidth)
	case *canvas.Line:
		if clear(o.StrokeColor) || o.StrokeWidth == 0 {
			return area, 0, false
		}
		pad += o.StrokeWidth
		h.add(3)
		h.colour(o.StrokeColor)
		h.floats(o.StrokeWidth, o.Position1.X, o.Position1.Y, o.Position2.X, o.Position2.Y)
	case *canvas.Text:
		if o.Text == "" || o.Text == " " {
			return area, 0, false
		}
		// Its glyphs may be wider than its size: it takes its whole band.
		area.pos.X, area.size.Width = clip.pos.X, clip.size.Width
		area.size.Height = fyne.Max(size.Height, o.TextSize*2)
		pad += o.TextSize / 2
		h.add(4)
		h.text(o.Text)
		h.colour(o.Color)
		h.floats(o.TextSize)
		h.add(uint64(o.Alignment))
		h.style(o.TextStyle)
		if o.FontSource != nil {
			h.text(o.FontSource.Name())
		}
	case *canvas.Image:
		if o.Image == nil && o.Resource == nil && o.File == "" {
			return area, 0, false
		}
		textured = true
		h.add(5)
		h.floats(float32(o.Translucency), o.CornerRadius)
		h.add(uint64(o.FillMode))
		h.add(uint64(o.ScaleMode))
	case *canvas.Raster:
		textured = true
		h.add(6)
		h.floats(float32(o.Translucency))
	case *canvas.LinearGradient, *canvas.RadialGradient:
		textured = true
		h.add(7)
	case *canvas.Shader:
		if o.Source == "" {
			return area, 0, false
		}
		h.add(8)
		h.text(o.Source)
		for name, values := range o.Uniforms() { // in any order
			one := hasher(0)
			one.text(name)
			one.floats(values...)
			h += one
		}
	case *canvas.Blur:
		if o.Radius <= 0 || !canvas.BlurSupported() {
			return area, 0, false
		}
		h.add(9)
		h.floats(o.Radius, o.CornerRadius, o.TopLeftCornerRadius, o.TopRightCornerRadius, o.BottomLeftCornerRadius, o.BottomRightCornerRadius)
	case *canvas.Arc, *canvas.Polygon:
		area = clip
		h.add(s.frame) // never taken for the same
	default:
		return area, 0, false // a widget or a container: its objects paint
	}
	area = area.grown(pad).within(clip)
	if area.empty() {
		return area, 0, false
	}
	if textured {
		// A refresh frees the texture, which this frame makes again.
		if _, made := cache.GetTexture(obj); !made {
			h.add(s.frame)
		}
	}
	h.floats(pos.X, pos.Y, size.Width, size.Height, clip.pos.X, clip.pos.Y, clip.size.Width, clip.size.Height)
	return area, uint64(h), true
}

func clear(c color.Color) bool {
	if c == nil {
		return true
	}
	_, _, _, alpha := c.RGBA()
	return alpha == 0
}

// hasher mixes what decides an object's pixels.
type hasher uint64

var textSeed = maphash.MakeSeed()

func (h *hasher) add(v uint64) {
	x := (uint64(*h) ^ v) * 0x9E3779B97F4A7C15
	*h = hasher(x ^ x>>32)
}

func (h *hasher) floats(values ...float32) {
	for _, v := range values {
		h.add(uint64(math.Float32bits(v)))
	}
}

func (h *hasher) text(s string) { h.add(maphash.String(textSeed, s)) }

func (h *hasher) colour(c color.Color) {
	if c == nil {
		h.add(1 << 40)
		return
	}
	if n, ok := c.(color.NRGBA); ok { // most are: no loss, no conversion
		h.add(uint64(n.R)<<24 | uint64(n.G)<<16 | uint64(n.B)<<8 | uint64(n.A))
		return
	}
	r, g, b, a := c.RGBA()
	h.add(1<<63 ^ (uint64(r)<<48 | uint64(g)<<32 | uint64(b)<<16 | uint64(a)))
}

func (h *hasher) style(style fyne.TextStyle) {
	flags := uint64(style.TabWidth) << 8
	for i, on := range [...]bool{style.Bold, style.Italic, style.Monospace, style.Symbol, style.Underline} {
		if on {
			flags |= 1 << i
		}
	}
	h.add(flags)
}

func (a damageArea) empty() bool { return a.size.Width <= 0 || a.size.Height <= 0 }

func (a damageArea) surface() float32 { return a.size.Width * a.size.Height }

func (a damageArea) grown(by float32) damageArea {
	return damageArea{fyne.NewPos(a.pos.X-by, a.pos.Y-by), fyne.NewSize(a.size.Width+2*by, a.size.Height+2*by)}
}

func (a damageArea) with(b damageArea) damageArea {
	x1, y1 := fyne.Min(a.pos.X, b.pos.X), fyne.Min(a.pos.Y, b.pos.Y)
	x2 := fyne.Max(a.pos.X+a.size.Width, b.pos.X+b.size.Width)
	y2 := fyne.Max(a.pos.Y+a.size.Height, b.pos.Y+b.size.Height)
	return damageArea{fyne.NewPos(x1, y1), fyne.NewSize(x2-x1, y2-y1)}
}

func (a damageArea) within(b damageArea) damageArea {
	x1, y1 := fyne.Max(a.pos.X, b.pos.X), fyne.Max(a.pos.Y, b.pos.Y)
	x2 := fyne.Min(a.pos.X+a.size.Width, b.pos.X+b.size.Width)
	y2 := fyne.Min(a.pos.Y+a.size.Height, b.pos.Y+b.size.Height)
	return damageArea{fyne.NewPos(x1, y1), fyne.NewSize(x2-x1, y2-y1)}
}
