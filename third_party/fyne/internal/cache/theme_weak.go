// SPDX-License-Identifier: MPL-2.0
// 1loop addition: the objects under a theme of their own, let go of with
// what shows them.

package cache

import (
	"reflect"
	"runtime"
	"unsafe"
	"weak"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/internal/async"
)

// overrideMap is the theme of each object that has one of its own. Fyne kept
// the objects themselves as its keys, and took only widgets out: a text, an
// icon or a background once under a ThemeOverride (each code block, each
// input) stayed in memory for good, with the chat or the window it was in.
// Here an entry goes when its object does.
type overrideMap struct {
	entries async.Map[overrideKey, *overrideEntry]
	values  async.Map[fyne.CanvasObject, *overrideScope] // those that are not pointers, kept as Fyne did
}

// overrideKey tells an object by where it is, and by its type: a struct and
// its first field are at the same place.
type overrideKey struct {
	kind reflect.Type
	at   uintptr
}

type overrideEntry struct {
	object weak.Pointer[byte]
	scope  *overrideScope
}

// placeOf is the object o points to. ok is false when it is not a pointer.
func placeOf(o fyne.CanvasObject) (key overrideKey, object *byte, ok bool) {
	kind := reflect.TypeOf(o)
	if kind == nil || kind.Kind() != reflect.Ptr {
		return overrideKey{}, nil, false
	}
	object = (*byte)(reflect.ValueOf(o).UnsafePointer())
	return overrideKey{kind, uintptr(unsafe.Pointer(object))}, object, object != nil
}

func (m *overrideMap) Load(o fyne.CanvasObject) (*overrideScope, bool) {
	key, object, ok := placeOf(o)
	if !ok {
		return m.values.Load(o)
	}
	entry, found := m.entries.Load(key)
	if !found || entry.object.Value() != object {
		return nil, false // none, or that of an object gone from the same place
	}
	return entry.scope, true
}

func (m *overrideMap) Store(o fyne.CanvasObject, scope *overrideScope) {
	key, object, ok := placeOf(o)
	if !ok {
		m.values.Store(o, scope)
		return
	}
	if old, found := m.entries.Load(key); found && old.object.Value() == object {
		if old.scope != scope {
			// The same cleanup serves it: a refresh gives it a scope again.
			m.entries.Store(key, &overrideEntry{object: old.object, scope: scope})
		}
		return
	}
	m.entries.Store(key, &overrideEntry{object: weak.Make(object), scope: scope})
	runtime.AddCleanup(object, m.forget, key)
}

// forget runs once the object that was at key is gone.
func (m *overrideMap) forget(key overrideKey) {
	if entry, found := m.entries.Load(key); found && entry.object.Value() == nil {
		m.entries.CompareAndDelete(key, entry)
	}
}

func (m *overrideMap) Delete(o fyne.CanvasObject) {
	if key, _, ok := placeOf(o); ok {
		m.entries.Delete(key)
	} else {
		m.values.Delete(o)
	}
}
