// SPDX-License-Identifier: MPL-2.0
package cache

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
)

type slowRenderer struct {
	fyne.WidgetRenderer
	destroyed *int
}

func (r slowRenderer) Destroy() {
	*r.destroyed++
	time.Sleep(50 * time.Microsecond)
}

type cleanedWidget struct{ fyne.Widget }

// What a long chat leaves behind goes over several frames, all of it.
func TestExpiredRenderersGoOverSeveralFrames(t *testing.T) {
	const count = 1000
	last := lastClean
	t.Cleanup(func() { Tick(time.Now()); lastClean, renderersLeft = last, false })
	now := time.Now()
	Tick(now)
	destroyed := 0
	for i := 0; i < count; i++ {
		info := &rendererInfo{renderer: slowRenderer{destroyed: &destroyed}}
		info.setAlive()
		renderers.Store(&cleanedWidget{}, info)
	}
	Tick(now.Add(2 * ValidDuration))
	Clean(true)
	if destroyed == 0 || destroyed == count || !renderersLeft {
		t.Fatalf("%d of %d destroyed by the first frame", destroyed, count)
	}
	before := destroyed
	Clean(false)
	if destroyed != before {
		t.Error("renderers destroyed without a refresh of the canvas")
	}
	for frames := 0; renderersLeft && frames < count; frames++ {
		Clean(true)
	}
	if destroyed != count {
		t.Errorf("%d of %d destroyed in the end", destroyed, count)
	}
}
