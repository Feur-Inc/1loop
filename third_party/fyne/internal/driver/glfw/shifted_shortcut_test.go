//go:build !wasm && !test_web_driver

package glfw

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
)

// 1loop: Ctrl+"." runs on a keyboard whose "." needs Shift.
func TestShiftedShortcut(t *testing.T) {
	const control, shift = fyne.KeyModifierControl, fyne.KeyModifierShift
	for _, c := range []struct {
		name     string
		key      fyne.KeyName // without Shift, as Fyne names it
		char     rune         // with Shift
		modifier fyne.KeyModifier
		bound    []desktop.CustomShortcut
		want     string
	}{
		{"French Ctrl+.", ";", '.', control | shift, []desktop.CustomShortcut{{KeyName: ".", Modifier: control}}, "CustomDesktop:Control+."},
		{"a sign Fyne has no name for", fyne.KeyUnknown, '/', control | shift, []desktop.CustomShortcut{{KeyName: "/", Modifier: control}}, "CustomDesktop:Control+/"},
		{"the pressed keys have their own", ";", '.', control | shift,
			[]desktop.CustomShortcut{{KeyName: ".", Modifier: control}, {KeyName: ";", Modifier: control | shift}}, ""},
		{"a letter keeps its Shift", "F", 'F', control | shift, []desktop.CustomShortcut{{KeyName: "F", Modifier: control}}, ""},
		{"typing", ";", '.', shift, []desktop.CustomShortcut{{KeyName: ".", Modifier: control}}, ""},
		{"no Shift", ".", '.', control, []desktop.CustomShortcut{{KeyName: ".", Modifier: control}}, ""},
		{"no such shortcut", ";", '.', control | shift, nil, ""},
	} {
		w := &window{canvas: newCanvas(), shiftedKey: c.key}
		got := ""
		for _, bound := range c.bound {
			w.canvas.AddShortcut(&bound, func(s fyne.Shortcut) { got += s.ShortcutName() })
		}
		w.shiftedShortcut(c.char, c.modifier)
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
