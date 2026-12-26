// SPDX-License-Identifier: MPL-2.0

package ui

// The outline of a chat that waits on the user, in the sidebar: a line and a
// soft glow inside it that slowly fade in and out. Both are one picture,
// drawn once: a fade only changes how opaque it is, and the window paints
// that row alone (glfw/damage.go). With the animations off it stands still.

import (
	"image"
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

const (
	glowBreath = 2800 * time.Millisecond // a fade in and out
	// glowFrame is the time between two frames. Under 50 ms the window would
	// be painted whole, and the driver's loop would turn faster (retainGap
	// and movingGap in third_party/fyne/internal/driver/glfw).
	glowFrame = 64 * time.Millisecond
	glowDim   = 0.12 // how opaque it is at its faintest
	glowStill = 0.8  // and with the animations off
	glowSteps = 48   // the levels of a fade: a frame that would look the same is not drawn
	glowLine  = 1.5  // points
	glowDepth = 10   // points the glow reaches inside the row
)

type waitingGlow struct {
	image *canvas.Image
	back  *canvas.Rectangle // the row's background, at the same place
	made  glowKey           // what the picture shows
}

type glowKey struct {
	w, h   int // in pixels
	size   fyne.Size
	radius float32
	ink    color.NRGBA
}

func newWaitingGlow(back *canvas.Rectangle) *waitingGlow {
	glow := &waitingGlow{image: canvas.NewImageFromImage(nil), back: back}
	glow.image.FillMode = canvas.ImageFillStretch
	return glow
}

// layout places the outline, drawn again only for another size, screen
// density or accent.
func (glow *waitingGlow) layout(pos fyne.Position, size fyne.Size, radius float32) {
	glow.image.Move(pos)
	glow.image.Resize(size)
	screen := fyne.CurrentApp().Driver().CanvasForObject(glow.image)
	key := glowKey{devicePixels(screen, size.Width), devicePixels(screen, size.Height), size, radius, colAmber}
	if key.w <= 0 || key.h <= 0 { // in no window yet
		key.w, key.h = int(size.Width), int(size.Height)
	}
	if key == glow.made || key.w <= 0 || key.h <= 0 {
		return
	}
	glow.made = key
	glow.image.Image = paintGlow(key)
	glow.image.Refresh()
}

func (glow *waitingGlow) setLevel(level float64) { glow.image.Translucency = 1 - level }

// glowLevel is how opaque the outlines are at that time, the same for all.
func glowLevel(now time.Time) float64 {
	if !motionOn() {
		return glowStill
	}
	turn := float64(now.UnixNano()%int64(glowBreath)) / float64(glowBreath)
	level := glowDim + (1-glowDim)*(0.5-0.5*math.Cos(2*math.Pi*turn))
	return math.Round(level*glowSteps) / glowSteps
}

// paintGlow draws the outline of a rounded rectangle and the glow inside it.
func paintGlow(key glowKey) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, key.w, key.h))
	scale := float64(key.w) / float64(key.size.Width)
	hw, hh := float64(key.w)/2, float64(key.h)/2
	r := min(float64(key.radius)*scale, hw, hh)
	line, depth := glowLine*scale, glowDepth*scale
	for y := range key.h {
		for x := range key.w {
			qx, qy := math.Abs(float64(x)+0.5-hw)-(hw-r), math.Abs(float64(y)+0.5-hh)-(hh-r)
			inside := r - math.Hypot(max(qx, 0), max(qy, 0)) - min(max(qx, qy), 0) // from the edge, in pixels
			if inside < -0.5 || inside > depth {
				continue
			}
			edge := min(inside+0.5, 1) // the shape's own soft edge
			stroke := edge * min(max(line-inside+0.5, 0), 1)
			inner := edge * 0.34 * math.Pow(1-max(inside, 0)/depth, 2)
			ink := key.ink
			ink.A = uint8(255*(1-(1-stroke)*(1-inner)) + 0.5)
			img.SetNRGBA(x, y, ink)
		}
	}
	return img
}

// waitingPulse fades the outlines of a sidebar's waiting rows, and only runs
// while there are some.
type waitingPulse struct {
	rows  []*tapRow
	shown func() bool // whether the sidebar is on screen
	anim  *fyne.Animation
	drawn time.Time
	level float64
}

// follow gives the rows that wait, after each rendering of the sidebar.
func (pulse *waitingPulse) follow(rows []*tapRow) {
	pulse.rows = rows
	if len(rows) == 0 {
		stopMotion(&pulse.anim)
		return
	}
	if pulse.anim == nil && motionOn() {
		pulse.anim = fyne.NewAnimation(glowBreath, func(float32) { pulse.tick(time.Now()) })
		pulse.anim.RepeatCount = fyne.AnimationRepeatForever
		pulse.anim.Start()
	}
}

// tick draws a frame when one is due, and says whether it did.
func (pulse *waitingPulse) tick(now time.Time) bool {
	if pulse.shown != nil && !pulse.shown() {
		return false
	}
	level, due := glowLevel(now), now.Sub(pulse.drawn) >= glowFrame
	if !motionOn() { // turned off meanwhile: this last frame is the still one
		stopMotion(&pulse.anim)
		due = true
	}
	if !due || level == pulse.level {
		return false
	}
	pulse.drawn, pulse.level = now, level
	for _, row := range pulse.rows {
		if row.glow != nil {
			row.glow.setLevel(level)
			row.glow.back.Refresh() // not the picture, which would be sent to the GPU again
		}
	}
	return true
}
