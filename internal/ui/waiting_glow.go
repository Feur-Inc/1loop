// SPDX-License-Identifier: MPL-2.0

package ui

// The outline of a chat that waits on the user, in the sidebar: it breathes,
// and two lights run around it, half a turn apart, each with a fading tail
// and a soft glow inside the row. It is one small picture drawn by 1loop, so
// it looks the same on every driver. With the animations off it is a still,
// brighter outline.

import (
	"image"
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

const (
	glowTurn   = 5200 * time.Millisecond // a light's way around the row
	glowBreath = 2600 * time.Millisecond // half a turn: the whole starts again every glowTurn
	glowFrame  = 55 * time.Millisecond   // closer frames would each draw the whole window (glfw/damage.go: retainGap)
	glowLine   = 1.5                     // points
	glowDepth  = 10                      // points the glow reaches inside the row
	glowSteps  = 1024
)

// glowPixel is a pixel the outline or its glow can light.
type glowPixel struct {
	offset int     // in the picture's Pix
	at     int     // its place along the outline, in glowSteps
	line   float32 // how much of it the outline covers
	inner  float32 // the glow's strength there
}

type waitingGlow struct {
	image  *canvas.Image // not a Raster: the window can draw an image's place alone (glfw/damage.go)
	size   fyne.Size
	radius float32
	now    func() time.Time

	img    *image.NRGBA
	pixels []glowPixel
	drawn  struct { // what img and pixels were made for
		w, h   int
		size   fyne.Size
		radius float32
	}
}

func newWaitingGlow() *waitingGlow {
	glow := &waitingGlow{now: time.Now}
	glow.image = canvas.NewImageFromImage(nil)
	glow.image.FillMode = canvas.ImageFillStretch
	return glow
}

func (glow *waitingGlow) layout(pos fyne.Position, size fyne.Size, radius float32) {
	glow.image.Move(pos)
	if glow.size != size || glow.radius != radius {
		glow.size, glow.radius = size, radius
		glow.image.Resize(size)
		glow.refresh()
	}
}

// refresh shows the outline as it is now, at the screen's own density.
func (glow *waitingGlow) refresh() {
	screen := fyne.CurrentApp().Driver().CanvasForObject(glow.image)
	w, h := devicePixels(screen, glow.size.Width), devicePixels(screen, glow.size.Height)
	if w <= 0 || h <= 0 { // in no window yet
		w, h = int(glow.size.Width), int(glow.size.Height)
	}
	glow.image.Image = glow.draw(w, h)
	glow.image.Refresh()
}

// draw is the picture at w × h pixels, as it is now.
func (glow *waitingGlow) draw(w, h int) image.Image {
	if glow.img == nil || glow.drawn.w != w || glow.drawn.h != h || glow.drawn.size != glow.size || glow.drawn.radius != glow.radius {
		glow.drawn.w, glow.drawn.h, glow.drawn.size, glow.drawn.radius = w, h, glow.size, glow.radius
		glow.img = image.NewNRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
		glow.pixels = nil
		if w > 0 && h > 0 && glow.size.Width > 0 {
			glow.pixels = glowPixels(w, h, float64(w)/float64(glow.size.Width), float64(glow.radius))
		}
	}
	turn := -1.0
	if motionOn() {
		turn = float64(glow.now().UnixNano()%int64(glowTurn)) / float64(glowTurn)
	}
	paintGlow(glow.img, glow.pixels, turn, colAmber, colAmberHot)
	return glow.img
}

// glowPixels lists the pixels of a w × h rounded rectangle's outline and of
// the glow inside it, at scale pixels per point.
func glowPixels(w, h int, scale, radius float64) []glowPixel {
	hw, hh := float64(w)/2, float64(h)/2
	r := min(radius*scale, hw, hh)
	line, depth := glowLine*scale, glowDepth*scale
	straightX, straightY, arc := 2*(hw-r), 2*(hh-r), r*math.Pi/2
	around := 2*(straightX+straightY) + 4*arc
	var pixels []glowPixel
	for y := range h {
		for x := range w {
			px, py := float64(x)+0.5-hw, float64(y)+0.5-hh
			qx, qy := math.Abs(px)-(hw-r), math.Abs(py)-(hh-r)
			inside := r - math.Hypot(max(qx, 0), max(qy, 0)) - min(max(qx, qy), 0) // from the edge, in pixels
			if inside < -0.5 || inside > depth {
				continue
			}
			// Its place along the outline, clockwise from the top left corner's end.
			var at float64
			switch {
			case qx > 0 && qy > 0:
				turned := math.Atan2(qy, qx) // from the side towards the top or bottom
				switch {
				case px > 0 && py < 0:
					at = straightX + r*(math.Pi/2-turned)
				case px > 0:
					at = straightX + arc + straightY + r*turned
				case py > 0:
					at = 2*straightX + 2*arc + straightY + r*(math.Pi/2-turned)
				default:
					at = 2*straightX + 3*arc + 2*straightY + r*turned
				}
			case qy >= qx && py < 0:
				at = px + hw - r
			case qy >= qx:
				at = straightX + 2*arc + straightY + (hw - r - px)
			case px > 0:
				at = straightX + arc + (py + hh - r)
			default:
				at = 2*straightX + 3*arc + straightY + (hh - r - py)
			}
			at = math.Mod(at/around+1, 1)
			edge := min(max(inside+0.5, 0), 1) // the shape's own soft edge
			pixels = append(pixels, glowPixel{
				offset: 4 * (y*w + x),
				at:     int(at*glowSteps) % glowSteps,
				line:   float32(edge * min(max(line-inside+0.5, 0), 1)),
				inner:  float32(edge * math.Pow(1-max(inside, 0)/depth, 2)),
			})
		}
	}
	return pixels
}

// paintGlow draws the outline at turn, from 0 to 1, or still when turn is
// negative.
func paintGlow(img *image.NRGBA, pixels []glowPixel, turn float64, ink, hot color.NRGBA) {
	breath := 0.6
	var light [glowSteps]float32
	if turn >= 0 {
		breath = 0.5 - 0.5*math.Cos(2*math.Pi*turn*float64(glowTurn)/float64(glowBreath))
		for i := range light {
			// How far behind the nearest light, of the half turn between two.
			behind := math.Mod(turn-float64(i)/glowSteps+2, 0.5) * 2
			light[i] = float32(math.Exp(-5*behind) * min(1, behind*25+0.1))
		}
	}
	line, inner := float32(0.35+0.35*breath), float32(0.06+0.16*breath)
	for _, pixel := range pixels {
		lit := light[pixel.at]
		a := pixel.line * min(1, line+0.65*lit)
		b := pixel.inner * min(1, inner+0.5*lit)
		c := mix(ink, hot, lit)
		p := img.Pix[pixel.offset : pixel.offset+4 : pixel.offset+4]
		p[0], p[1], p[2], p[3] = c.R, c.G, c.B, uint8(255*(1-(1-a)*(1-b))+0.5)
	}
}

// waitingPulse moves the outlines of a sidebar's waiting rows, about 20
// times a second, and only while there are some.
type waitingPulse struct {
	rows  []*tapRow
	shown func() bool // whether the sidebar is on screen
	anim  *fyne.Animation
	drawn time.Time
}

// follow gives the rows that wait, after each rendering of the sidebar.
func (pulse *waitingPulse) follow(rows []*tapRow) {
	pulse.rows = rows
	if len(rows) == 0 {
		stopMotion(&pulse.anim)
		return
	}
	if pulse.anim == nil && motionOn() {
		pulse.anim = fyne.NewAnimation(glowTurn, func(float32) { pulse.tick(time.Now()) })
		pulse.anim.RepeatCount = fyne.AnimationRepeatForever
		pulse.anim.Start()
	}
}

func (pulse *waitingPulse) tick(now time.Time) {
	if now.Sub(pulse.drawn) < glowFrame {
		return
	}
	pulse.drawn = now
	if !motionOn() { // turned off meanwhile: this last frame is the still one
		stopMotion(&pulse.anim)
	}
	if pulse.shown != nil && !pulse.shown() {
		return // a refresh would draw the whole window for nothing
	}
	for _, row := range pulse.rows {
		if row.glow != nil {
			row.glow.refresh()
		}
	}
}
