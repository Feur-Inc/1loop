// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"slices"

	"fyne.io/fyne/v2"
)

// A change of theme redraws more than what the windows show: the artwork, the
// halos, the blurs and the space not shown (Loopy's or 1loop's), which are kept
// in lists for it. Those of a window, a pane or a browser tab leave the lists
// when it closes: they held all it had shown until 1loop quit, and every later
// change of theme redrew them.

// themeHook is a function in one of those lists.
type themeHook struct{ run func() }

// rootsHook gives subtrees out of the windows (extraRoots).
type rootsHook struct{ roots func() []fyne.CanvasObject }

// registered is what an owner put in the lists.
type registered struct {
	hooks   []*themeHook // of onRepaint or onBlurSync
	roots   []*rootsHook
	glows   []*shadow
	glasses []*elementGlass
}

// registering is the owner of what is being built, if it has one. UI thread
// only.
var registering *registered

// during builds something: what it puts in the lists is owned.
func (owned *registered) during(build func()) {
	outer := registering
	registering = owned
	defer func() { registering = outer }()
	build()
}

// release takes out of the lists all that owned put there.
func (owned *registered) release() {
	onRepaint = without(onRepaint, owned.hooks)
	onBlurSync = without(onBlurSync, owned.hooks)
	extraRoots = without(extraRoots, owned.roots)
	glows = without(glows, owned.glows)
	elementGlasses = without(elementGlasses, owned.glasses)
	*owned = registered{}
}

func without[T comparable](list, gone []T) []T {
	if len(gone) == 0 {
		return list
	}
	drop := make(map[T]bool, len(gone))
	for _, one := range gone {
		drop[one] = true
	}
	return slices.DeleteFunc(list, func(one T) bool { return drop[one] })
}

// whenRepainted runs hook at each change of theme.
func whenRepainted(run func()) {
	hook := &themeHook{run}
	onRepaint = append(onRepaint, hook)
	if registering != nil {
		registering.hooks = append(registering.hooks, hook)
	}
}

// whenBlurSynced runs hook once the blurs follow a new theme.
func whenBlurSynced(run func()) {
	hook := &themeHook{run}
	onBlurSync = append(onBlurSync, hook)
	if registering != nil {
		registering.hooks = append(registering.hooks, hook)
	}
}

// addRoots has a change of theme reach subtrees out of the windows.
func addRoots(roots func() []fyne.CanvasObject) {
	hook := &rootsHook{roots}
	extraRoots = append(extraRoots, hook)
	if registering != nil {
		registering.roots = append(registering.roots, hook)
	}
}
