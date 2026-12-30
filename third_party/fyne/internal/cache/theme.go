package cache

import (
	"strconv"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/internal/async"
)

var (
	overrides     async.Map[fyne.CanvasObject, *overrideScope]
	overrideCount atomic.Uint32
)

type overrideScope struct {
	th      fyne.Theme
	cacheID string
	// 1loop: how many widgets it holds, and its texts, lines and pictures,
	// forgotten with the last widget.
	widgets int
	others  []fyne.CanvasObject
}

// OverrideTheme allows an app to specify that a single object should use a different theme to the app.
// This should be used sparingly to avoid a jarring user experience.
// If the object is a container it will theme the children, if it is a canvas primitive it will do nothing.
//
// Since: 2.5
func OverrideTheme(o fyne.CanvasObject, th fyne.Theme) {
	// 1loop: the caches were reset once per widget under the override, at
	// each of its refreshes (thousands for the transcript), the measured
	// text sizes too. Those are keyed by font and size, not by theme; the
	// themed icons are dropped, once.
	ResetThemeColourCaches()
	OverrideUndrawnTheme(o, th)
}

// OverrideUndrawnTheme is OverrideTheme for an object never drawn (1loop):
// no cache holds anything of it yet, so none is reset.
func OverrideUndrawnTheme(o fyne.CanvasObject, th fyne.Theme) {
	id := overrideCount.Add(1)
	overrideTheme(o, &overrideScope{th: th, cacheID: strconv.Itoa(int(id))})
}

func OverrideThemeMatchingScope(o, parent fyne.CanvasObject) bool {
	scope, ok := overrides.Load(parent)
	if !ok { // not overridden in parent
		return false
	}

	overrideTheme(o, scope)
	return true
}

func WidgetScopeID(o fyne.CanvasObject) string {
	scope, ok := overrides.Load(o)
	if !ok {
		return ""
	}

	return scope.cacheID
}

func WidgetTheme(o fyne.CanvasObject) fyne.Theme {
	scope, ok := overrides.Load(o)
	if !ok {
		return nil
	}

	return scope.th
}

func overrideContainer(c *fyne.Container, s *overrideScope) {
	for _, o := range c.Objects {
		overrideTheme(o, s)
	}
}

func overrideTheme(o fyne.CanvasObject, s *overrideScope) {
	if _, ok := o.(interface{ SetDeviceIsMobile(bool) }); ok { // ThemeOverride without the import loop
		return // do not apply this theme over a new scope
	}

	switch c := o.(type) {
	case fyne.Widget:
		overrideWidget(c, s)
	case *fyne.Container:
		overrideContainer(c, s)
	default:
		setOverride(c, s)
	}
}

// setOverride puts o in a scope, and out of the one it was in (1loop).
func setOverride(o fyne.CanvasObject, s *overrideScope) {
	old, found := overrides.Load(o)
	if found && old == s {
		return
	}
	overrides.Store(o, s)
	if _, ok := o.(fyne.Widget); ok {
		s.widgets++
	} else {
		s.others = append(s.others, o)
	}
	if found {
		old.left(o)
	}
}

// forgetOverride is for a widget whose renderer goes (1loop).
func forgetOverride(wid fyne.Widget) {
	if s, found := overrides.LoadAndDelete(wid); found {
		s.left(wid)
	}
}

// left tells that o is in the scope no more. With its last widget go the
// texts, lines and pictures: only the widgets were forgotten, so each code
// block once shown stayed for good, with its text, as its theme knows its
// container.
func (s *overrideScope) left(o fyne.CanvasObject) {
	if _, ok := o.(fyne.Widget); !ok {
		return
	}
	if s.widgets--; s.widgets > 0 {
		return
	}
	for _, other := range s.others {
		if now, found := overrides.Load(other); found && now == s {
			overrides.Delete(other)
		}
	}
	s.others = nil
}

func overrideWidget(w fyne.Widget, s *overrideScope) {
	setOverride(w, s)

	r := Renderer(w)
	if r == nil {
		return
	}

	for _, o := range r.Objects() {
		overrideTheme(o, s)
	}
}
