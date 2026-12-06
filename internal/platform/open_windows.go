// SPDX-License-Identifier: MPL-2.0

//go:build windows

package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	shell32       = syscall.NewLazyDLL("shell32.dll")
	shellExecuteW = shell32.NewProc("ShellExecuteW")
)

// OpenExternal opens a URL or file with the default Windows handler using
// ShellExecuteW, which works reliably in GUI builds (-H=windowsgui) on
// Windows 10 and Windows 11 without spawning rundll32.
func OpenExternal(target string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	const swShowNormal = 1
	r, _, callErr := shellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		swShowNormal,
	)
	if r <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW(%q): %w (code %d)", target, callErr, r)
		}
		return fmt.Errorf("ShellExecuteW(%q) failed with code %d", target, r)
	}
	return nil
}

// RevealPath opens Explorer on path, selecting the file when path is not a
// directory.
func RevealPath(path string) error {
	clean := filepath.Clean(path)
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		return OpenExternal(clean)
	}
	cmd := exec.Command("explorer.exe", "/select,"+clean)
	if err := cmd.Start(); err != nil {
		return OpenExternal(filepath.Dir(clean))
	}
	return nil
}
