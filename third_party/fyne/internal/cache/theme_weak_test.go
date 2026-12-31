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

var static = &drawn{size: 5} // in the program's data, not on the heap

type byValue struct {
	fyne.CanvasObject
	name string
}

// An object of the program's own data, or one that is not a pointer, has its
// theme like any other.
func TestOverridesOfOtherObjects(t *testing.T) {
	for _, o := range []fyne.CanvasObject{static, byValue{name: "a"}} {
		OverrideTheme(o, nil)
		runtime.GC()
		if WidgetScopeID(o) == "" {
			t.Errorf("%T has no theme", o)
		}
		overrides.Delete(o)
		if WidgetScopeID(o) != "" {
			t.Errorf("%T keeps its theme", o)
		}
	}
	one, two := byValue{name: "one"}, byValue{name: "two"}
	OverrideTheme(one, nil)
	OverrideTheme(two, nil)
	overrides.Delete(two)
	if WidgetScopeID(one) == "" {
		t.Error("a value lost its theme to another")
	}
	overrides.Delete(one)
	if WidgetScopeID(nil) != "" {
		t.Error("nothing has a theme")
	}
}
