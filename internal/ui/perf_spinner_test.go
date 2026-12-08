// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
	"time"
)

func TestWorkRingFollowsHighRefreshRate(t *testing.T) {
	art := newRingArt(40)
	ring := workRing{art: art}
	start := time.Now()
	ring.change("write", true, start)

	// Let transitions settle (>320ms), then verify high-refresh ticks (e.g. 144Hz = ~7ms)
	// advance smoothly without a 20fps or 60fps cap.
	settledAt := start.Add(400 * time.Millisecond)
	if img, _ := ring.frame(settledAt); img == nil {
		t.Fatal("expected initial steady frame")
	}
	// At +7ms (~144 Hz), angle advances by ~2.3 deg (> 2 deg step), so a fresh frame renders.
	if img, _ := ring.frame(settledAt.Add(7 * time.Millisecond)); img == nil {
		t.Fatal("expected new frame at 144Hz tick (7ms)")
	}
	// At +0ms (same step), no redundant redraw.
	if img, _ := ring.frame(settledAt.Add(7 * time.Millisecond)); img != nil {
		t.Fatal("expected unchanged step to skip redundant redraw")
	}
}
