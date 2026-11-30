// SPDX-License-Identifier: MPL-2.0

package ui

// Windows' own Explorer dialogs, to open files, choose a folder or save a
// file (#725): IFileOpenDialog and IFileSaveDialog, called through their
// tables as cmd/1loop-setup does for its install folder. Quick access,
// recent folders and search come with them. When COM cannot make one,
// Fyne's dialog is the fallback (errNoNativePicker).

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pickOle32         = windows.NewLazySystemDLL("ole32.dll")
	pickCoCreate      = pickOle32.NewProc("CoCreateInstance")
	pickCoTaskMemFree = pickOle32.NewProc("CoTaskMemFree")
	pickShell32       = windows.NewLazySystemDLL("shell32.dll")
	pickItemFromName  = pickShell32.NewProc("SHCreateItemFromParsingName")

	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	clsidFileSaveDialog = windows.GUID{Data1: 0xC0B4E2F3, Data2: 0xBA21, Data3: 0x4773, Data4: [8]byte{0x8D, 0xBA, 0x33, 0x5E, 0xC9, 0x46, 0xEB, 0x8B}}
	iidFileSaveDialog   = windows.GUID{Data1: 0x84BCCD23, Data2: 0x5FDE, Data3: 0x4CDB, Data4: [8]byte{0xAE, 0xA4, 0xAF, 0x64, 0xB8, 0x3D, 0x78, 0xAB}}
	iidShellItem        = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

// The functions of IFileDialog (and of its open and save kinds) used here,
// by their place in its table.
const (
	fdShow, fdSetFileTypes, fdSetOptions, fdGetOptions = 3, 4, 9, 10
	fdSetFolder, fdSetFileName, fdSetTitle             = 12, 15, 17
	fdGetResult, fdSetDefaultExtension                 = 20, 22
	fdGetResults                                       = 27 // IFileOpenDialog
	itemArrayCount, itemArrayAt                        = 7, 8
	itemDisplayName                                    = 5
	sigdnFileSysPath                                   = 0x80058000

	fosOverwritePrompt, fosPickFolders, fosForceFileSystem  = 0x2, 0x20, 0x40
	fosAllowMultiSelect, fosPathMustExist, fosFileMustExist = 0x200, 0x800, 0x1000
)

// errCancelled is the dialog closed without a choice.
const errCancelled = syscall.Errno(0x800704C7)

// comObject is a COM object: its first word is its table of functions.
type comObject struct{ table *[40]uintptr }

func (o *comObject) call(index int, args ...uintptr) error {
	result, _, _ := syscall.SyscallN(o.table[index], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(result) < 0 {
		return syscall.Errno(uint32(result))
	}
	return nil
}

func (o *comObject) release() { o.call(2) }

// windowsPick shows Explorer's dialog for the request: open (files or a
// folder) or save. owner is the 1loop window it belongs to.
func windowsPick(owner string, request pickRequest) ([]string, error) {
	// COM objects of a single-threaded apartment stay on the thread that
	// made them.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	class, iid := &clsidFileOpenDialog, &iidFileOpenDialog
	if request.save {
		class, iid = &clsidFileSaveDialog, &iidFileSaveDialog
	}
	var dialog *comObject
	if result, _, _ := pickCoCreate.Call(uintptr(unsafe.Pointer(class)), 0, 1, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&dialog))); int32(result) < 0 || dialog == nil {
		return nil, errNoNativePicker
	}
	defer dialog.release()

	var keep []*uint16 // what Windows reads, kept alive until it is done
	wide := func(text string) uintptr {
		pointer, err := windows.UTF16PtrFromString(text)
		if err != nil {
			pointer = new(uint16)
		}
		keep = append(keep, pointer)
		return uintptr(unsafe.Pointer(pointer))
	}
	defer runtime.KeepAlive(&keep)

	var options uint32
	dialog.call(fdGetOptions, uintptr(unsafe.Pointer(&options)))
	options |= fosForceFileSystem | fosPathMustExist
	switch {
	case request.save:
		options |= fosOverwritePrompt
	case request.folder:
		options |= fosPickFolders
	default:
		options |= fosFileMustExist
		if request.multiple {
			options |= fosAllowMultiSelect
		}
	}
	dialog.call(fdSetOptions, uintptr(options))
	if request.title != "" {
		dialog.call(fdSetTitle, wide(request.title))
	}
	if !request.folder {
		type filterSpec struct{ name, spec uintptr }
		var filters []filterSpec
		if len(request.extensions) > 0 {
			patterns := strings.ReplaceAll(globs(request.extensions), " ", ";")
			name := request.filterName
			if name == "" {
				name = "Files"
			}
			filters = append(filters, filterSpec{wide(name + " (" + patterns + ")"), wide(patterns)})
		}
		filters = append(filters, filterSpec{wide("All files (*.*)"), wide("*.*")})
		dialog.call(fdSetFileTypes, uintptr(len(filters)), uintptr(unsafe.Pointer(&filters[0])))
		runtime.KeepAlive(filters)
	}
	if request.save {
		if request.name != "" {
			dialog.call(fdSetFileName, wide(request.name))
		}
		if ext := strings.TrimPrefix(filepath.Ext(request.name), "."); ext != "" {
			dialog.call(fdSetDefaultExtension, wide(ext))
		}
	}
	if folder := existingFolder(request.start); folder != "" {
		var start *comObject
		if result, _, _ := pickItemFromName.Call(wide(folder), 0, uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&start))); int32(result) >= 0 && start != nil {
			dialog.call(fdSetFolder, uintptr(unsafe.Pointer(start)))
			start.release()
		}
	}

	hwnd, _ := strconv.ParseUint(owner, 10, 64)
	if err := dialog.call(fdShow, uintptr(hwnd)); err != nil {
		if errors.Is(err, errCancelled) {
			return nil, nil
		}
		return nil, errNoNativePicker
	}
	if request.save || request.folder || !request.multiple {
		var item *comObject
		if dialog.call(fdGetResult, uintptr(unsafe.Pointer(&item))) != nil || item == nil {
			return nil, nil
		}
		defer item.release()
		if path := itemPath(item); path != "" {
			return []string{path}, nil
		}
		return nil, nil
	}
	var items *comObject
	if dialog.call(fdGetResults, uintptr(unsafe.Pointer(&items))) != nil || items == nil {
		return nil, nil
	}
	defer items.release()
	var count uint32
	items.call(itemArrayCount, uintptr(unsafe.Pointer(&count)))
	var paths []string
	for i := range count {
		var item *comObject
		if items.call(itemArrayAt, uintptr(i), uintptr(unsafe.Pointer(&item))) != nil || item == nil {
			continue
		}
		if path := itemPath(item); path != "" {
			paths = append(paths, path)
		}
		item.release()
	}
	return paths, nil
}

// itemPath is a shell item's path on disk.
func itemPath(item *comObject) string {
	var name *uint16
	if item.call(itemDisplayName, sigdnFileSysPath, uintptr(unsafe.Pointer(&name))) != nil || name == nil {
		return ""
	}
	defer pickCoTaskMemFree.Call(uintptr(unsafe.Pointer(name)))
	return windows.UTF16PtrToString(name)
}

// existingFolder is the nearest folder of path that exists, or "".
func existingFolder(path string) string {
	if path == "" {
		return ""
	}
	for {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		path = parent
	}
}
