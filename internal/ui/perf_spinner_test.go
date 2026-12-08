// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"

	fynedriver "fyne.io/fyne/v2/driver"
)

// At the screen's rate, the work ring moves one position at every frame:
// the same angle each time, which is what makes it turn without jerks.
func TestWorkRingMovesOneStepPerFrame(t *testing.T) {
	defer fynedriver.ScreenRate.Store(fynedriver.ScreenRate.Load())
	for _, rate := range []int32{60, 120, 144, 240} {
		fynedriver.ScreenRate.Store(rate)
		art := newRingArt(40)
		if want := int(float64(rate)*ringTurn.Seconds() + 0.5); art.steps != want {
			t.Fatalf("%d Hz: %d steps, want %d", rate, art.steps, want)
		}
		if period := art.turn / time.Duration(art.steps); period != time.Second/time.Duration(rate) {
			t.Fatalf("%d Hz: a step lasts %s, want a frame", rate, period)
		}
		ring := workRing{art: art}
		start := time.Unix(1000, 0)
		ring.change("write", true, start)
		now := start.Add(400 * time.Millisecond) // the glyph has popped in
		ring.frame(now)
		period := time.Second / time.Duration(rate)
		uneven, frames := 0, 0
		last := ring.lastStep
		for i := 1; i <= 3*art.steps; i++ {
			// The loop's ticker is not exact: up to a sixth of a frame late or early.
			jitter := time.Duration((i*7919)%7-3) * period / 18
			img, _ := ring.frame(now.Add(time.Duration(i)*period + jitter))
			if img == nil {
				uneven++
				continue
			}
			frames++
			if moved := (ring.lastStep - last + art.steps) % art.steps; moved != 1 {
				uneven++
			}
			last = ring.lastStep
		}
		if uneven > 0 {
			t.Errorf("%d Hz: %d of %d frames did not move exactly one step", rate, uneven, 3*art.steps)
		}
	}
}
