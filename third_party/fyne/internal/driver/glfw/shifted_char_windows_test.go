package glfw

import (
	"runtime"
	"slices"
	"syscall"
	"testing"
	"unsafe"
)

// 1loop: the characters of the French and US layouts, by the key's place.
func TestShiftedChar(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	load, activate := user32.NewProc("LoadKeyboardLayoutW"), user32.NewProc("ActivateKeyboardLayout")
	before, _, _ := user32.NewProc("GetKeyboardLayout").Call(0)
	var had [64]uintptr
	count, _, _ := user32.NewProc("GetKeyboardLayoutList").Call(uintptr(len(had)), uintptr(unsafe.Pointer(&had[0])))
	for layout, keys := range map[string]map[int]rune{
		"0000040c": {0x33: '.', 0x34: '/', 0x02: '1', 0x32: '?', 0x10: 0, 0x01: 0, 0x148: 0},
		"00000409": {0x33: '<', 0x34: '>', 0x02: '!', 0x32: 0, 0x27: ':', 0x148: 0},
	} {
		name, _ := syscall.UTF16PtrFromString(layout)
		loaded, _, _ := load.Call(uintptr(unsafe.Pointer(name)), 0)
		if loaded == 0 {
			t.Skip("no keyboard layout", layout)
		}
		if !slices.Contains(had[:count], loaded) { // the user's list stays as it was
			defer user32.NewProc("UnloadKeyboardLayout").Call(loaded)
		}
		defer activate.Call(before, 0)
		activate.Call(loaded, 0)
		for scancode, want := range keys {
			if got := shiftedChar(scancode); got != want {
				t.Errorf("layout %s, key %#x: %q, want %q", layout, scancode, got, want)
			}
		}
	}
}
