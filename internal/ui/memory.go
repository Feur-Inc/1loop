// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"runtime/debug"
	"runtime/metrics"
	"time"

	fyneDriver "fyne.io/fyne/v2/driver"

	"1loop/internal/platform"
)

const (
	memoryChecked = time.Minute
	// memorySpare is how much freed memory 1loop keeps for its next need.
	memorySpare = 64 << 20
	// restingRefreshes is how much a window may change in a minute and be
	// resting: the caret blinks. An answer being written changes far more.
	restingRefreshes = 3000
)

// returnMemory gives freed memory back to the system while 1loop rests. Go
// keeps what a large chat, a window or a picture took, and returns it so
// slowly that hundreds of megabytes still counted as 1loop's long after.
func returnMemory() {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/free:bytes"}}
	seen := fyneDriver.Refreshes.Load()
	for range time.Tick(memoryChecked) {
		now := fyneDriver.Refreshes.Load()
		resting := now-seen < restingRefreshes
		seen = now
		if !resting {
			continue
		}
		if metrics.Read(sample); sample[0].Value.Kind() == metrics.KindUint64 && sample[0].Value.Uint64() > memorySpare {
			debug.FreeOSMemory()
			platform.Devf("perf", "gave %d MB back to the system", sample[0].Value.Uint64()>>20)
		}
	}
}
