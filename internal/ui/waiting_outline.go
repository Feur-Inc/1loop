// SPDX-License-Identifier: MPL-2.0

package ui

// The outline of a chat that waits on the user, in the sidebar: the line of a
// chat at work, as thin and as quiet, that slowly fades in and out. A frame
// changes that line's colour alone, so the window paints that row alone
// (glfw/damage.go). With the animations off it stands still.

import (
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
)

const (
	workingOpacity = 0.45 // the still outline of a chat at work: light enough to stay quiet, over any fill
	waitingDim     = 0.08 // a waiting chat's, at its faintest
	waitingBright  = 0.52 // and at its brightest, or with the animations off

	waitingFade = 2800 * time.Millisecond // a fade in and out
	// waitingFrame is the time between two frames: ten a second are smooth
	// for so faint a line. Under 50 ms the window would be painted whole,
	// and the driver's loop would turn faster (retainGap and movingGap in
	// third_party/fyne/internal/driver/glfw).
	waitingFrame = 96 * time.Millisecond
)

// waitingInk is the outlines' colour at that time, the same for all.
func waitingInk(now time.Time) color.NRGBA {
	if !motionOn() {
		return withAlpha(colAmber, waitingBright)
	}
	turn := float64(now.UnixNano()%int64(waitingFade)) / float64(waitingFade)
	return withAlpha(colAmber, float32(waitingDim+(waitingBright-waitingDim)*(0.5-0.5*math.Cos(2*math.Pi*turn))))
}

// waitingPulse fades the outlines of a sidebar's waiting rows, and only runs
// while there are some.
type waitingPulse struct {
	rows  []*tapRow
	shown func() bool // whether the sidebar is on screen
	anim  *fyne.Animation
	drawn time.Time
	ink   color.NRGBA
}

// follow gives the rows that wait, after each rendering of the sidebar.
func (pulse *waitingPulse) follow(rows []*tapRow) {
	pulse.rows = rows
	if len(rows) == 0 {
		stopMotion(&pulse.anim)
		return
	}
	if pulse.anim == nil && motionOn() {
		pulse.anim = fyne.NewAnimation(waitingFade, func(float32) { pulse.tick(time.Now()) })
		pulse.anim.RepeatCount = fyne.AnimationRepeatForever
		pulse.anim.Start()
	}
}

// tick draws a frame when one is due, and says whether it did.
func (pulse *waitingPulse) tick(now time.Time) bool {
	if pulse.shown != nil && !pulse.shown() {
		return false
	}
	due := now.Sub(pulse.drawn) >= waitingFrame
	if !motionOn() { // turned off meanwhile: this last frame is the still one
		stopMotion(&pulse.anim)
		due = true
	}
	if !due {
		return false
	}
	ink := waitingInk(now)
	if ink == pulse.ink { // it would look the same
		return false
	}
	pulse.drawn, pulse.ink = now, ink
	for _, row := range pulse.rows {
		if row.outline != nil {
			row.outline.StrokeColor = withAlpha(ink, row.alpha)
			row.outline.Refresh()
		}
	}
	return true
}
