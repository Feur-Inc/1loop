package glfw

import (
	"runtime"
	"syscall"
	"unicode"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/internal/scale"

	"golang.org/x/sys/windows/registry"
)

func (w *window) setDarkMode() {
	if runtime.GOOS == "windows" {
		hwnd := w.view().GetWin32Window()
		dark := isDark()
		// cannot use a go bool.
		var winBool int32
		if dark {
			winBool = 1
		}
		dwm := syscall.NewLazyDLL("dwmapi.dll")
		setAtt := dwm.NewProc("DwmSetWindowAttribute")
		ret, _, err := setAtt.Call(uintptr(unsafe.Pointer(hwnd)), // window handle
			20,                                // DWMWA_USE_IMMERSIVE_DARK_MODE
			uintptr(unsafe.Pointer(&winBool)), // on or off
			4)                                 // sizeof(bool for windows)

		if ret != 0 && ret != 0x80070057 { // err is always non-nil, we check return value (except erroneous code)
			fyne.LogError("Failed to set dark mode", err)
		}
	}
}

var (
	mapVirtualKey = user32.NewProc("MapVirtualKeyW")
	vkKeyScan     = user32.NewProc("VkKeyScanW")
)

// shiftedChar is the ASCII digit or sign a key gives with Shift on the
// user's keyboard layout, or 0 (1loop). It asks which key gives each one:
// ToUnicode, which answers directly, disturbs the dead keys being typed.
func shiftedChar(scancode int) rune {
	const scancodeToKey, shiftOnly = 3, 1 // MAPVK_VSC_TO_VK_EX, VkKeyScan's shift state
	if scancode&0x100 != 0 {
		scancode = scancode&0xff | 0xe000 // GLFW's extended keys
	}
	key, _, _ := mapVirtualKey.Call(uintptr(scancode), scancodeToKey)
	if key == 0 {
		return 0
	}
	for char := '!'; char <= '~'; char++ {
		if unicode.IsLetter(char) {
			continue
		}
		scan, _, _ := vkKeyScan.Call(uintptr(char))
		if scan&0xffff == shiftOnly<<8|key&0xff {
			return char
		}
	}
	return 0
}

func isDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil { // older version of Windows will not have this key
		return false
	}
	defer k.Close()

	useLight, _, err := k.GetIntegerValue("AppsUseLightTheme")
	if err != nil { // older version of Windows will not have this value
		return false
	}

	return useLight == 0
}

func (w *window) computeCanvasSize(width, height int) fyne.Size {
	if w.fixedSize {
		return fyne.NewSize(scale.ToFyneCoordinate(w.canvas, w.width), scale.ToFyneCoordinate(w.canvas, w.height))
	}
	return fyne.NewSize(scale.ToFyneCoordinate(w.canvas, width), scale.ToFyneCoordinate(w.canvas, height))
}

// assert we are implementing driver.NativeWindow
var _ driver.NativeWindow = (*window)(nil)

func (w *window) RunNative(f func(any)) {
	context := driver.WindowsWindowContext{}
	if v := w.view(); v != nil {
		context.HWND = uintptr(unsafe.Pointer(v.GetWin32Window()))
	}

	f(context)
}
