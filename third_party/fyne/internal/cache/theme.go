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
}

// OverrideTheme allows an app to specify that a single object should use a different theme to the app.
// This should be used sparingly to avoid a jarring user experience.
// If the object is a container it will theme the children, if it is a canvas primitive it will do nothing.
//
// Since: 2.5
func OverrideTheme(o fyne.CanvasObject, th fyne.Theme) {
	id := overrideCount.Add(1)
	s := &overrideScope{th: th, cacheID: strconv.Itoa(int(id))}
	// 1loop: the caches were reset once per widget under the override, at
	// each of its refreshes (thousands for the transcript), the measured
	// text sizes too. Those are keyed by font and size, not by theme; the
	// themed icons are dropped, once.
	ResetThemeColourCaches()
	overrideTheme(o, s)
}

// scopeKeeper is a widget that remembers the override it is under (the base
// of every widget does).
type scopeKeeper interface {
	KeepThemeScope(any)
	KeptThemeScope() any
}

// forgetOverride drops a widget whose renderer goes from the overrides, and
// leaves its scope on the widget itself. 1loop: a widget hidden for a minute
// loses its renderer; when only it was hidden, not the ThemeOverride around
// it, nothing gave it its theme again once it was back. On the widget, the
// scope is freed with it.
func forgetOverride(wid fyne.Widget) {
	scope, ok := overrides.LoadAndDelete(wid)
	if !ok {
		return
	}
	if keeper, ok := wid.(scopeKeeper); ok {
		keeper.KeepThemeScope(scope)
	}
}

// recallOverride puts it back under it, before its next renderer is made.
func recallOverride(wid fyne.Widget) {
	keeper, ok := wid.(scopeKeeper)
	if !ok {
		return
	}
	if scope, ok := keeper.KeptThemeScope().(*overrideScope); ok {
		keeper.KeepThemeScope(nil)
		overrides.LoadOrStore(wid, scope)
	}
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
		overrides.Store(c, s)
	}
}

func overrideWidget(w fyne.Widget, s *overrideScope) {
	overrides.Store(w, s)

	r := Renderer(w)
	if r == nil {
		return
	}

	for _, o := range r.Objects() {
		overrideTheme(o, s)
	}
}
