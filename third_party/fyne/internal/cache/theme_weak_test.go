// SPDX-License-Identifier: MPL-2.0
package cache

import (
	"runtime"
	"testing"
	"time"

	"fyne.io/fyne/v2"
)

// drawn stands for a text, an icon or a background.
type drawn struct {
	fyne.CanvasObject
	size int
}

func overridden() int {
	n := 0
	overrides.entries.Range(func(overrideKey, *overrideEntry) bool { n++; return true })
	return n
}

// The objects under a theme of their own go with what shows them.
func TestOverridesLetGoOfTheirObjects(t *testing.T) {
	before := overridden()
	kept := &drawn{size: 1}
	OverrideTheme(kept, nil)
	func() {
		for i := 0; i < 200; i++ {
			box := &fyne.Container{Objects: []fyne.CanvasObject{
				&drawn{size: 2}, &drawn{size: 3}, &drawn{size: 4},
			}}
			OverrideTheme(box, nil)
			OverrideTheme(box, nil) // as a refresh does
		}
	}()
	if got := overridden() - before; got < 100 {
		t.Fatalf("only %d objects have their theme", got)
	}
	for i := 0; i < 100; i++ {
		runtime.GC()
		if overridden()-before == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := overridden() - before; got != 1 {
		t.Errorf("%d objects are still held, 1 is in use", got)
	}
	if WidgetScopeID(kept) == "" {
		t.Error("the object in use lost its theme")
	}
	overrides.Delete(kept)
	if WidgetScopeID(kept) != "" {
		t.Error("a deleted theme is still there")
	}
}
