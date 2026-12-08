// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"
)

func TestWorkRingSmooth60FPS(t *testing.T) {
	art := newRingArt(40)
	ring := workRing{art: art}
	start := time.Now()
	ring.change("write", true, start)

	// First frame renders immediately.
	if img, _ := ring.frame(start.Add(17 * time.Millisecond)); img == nil {
		t.Fatal("expected initial frame at 17ms")
	}
	// At +10ms (<16ms), frame should be skipped to cap at ~60fps.
	if img, _ := ring.frame(start.Add(27 * time.Millisecond)); img != nil {
		t.Fatal("expected frame within 16ms to be skipped")
	}
	// At +17ms after previous drawn frame, a new frame must render (smooth 60fps, not 20fps).
	if img, _ := ring.frame(start.Add(34 * time.Millisecond)); img == nil {
		t.Fatal("expected new frame after 17ms (60fps)")
	}
}
