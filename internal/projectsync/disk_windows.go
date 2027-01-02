// SPDX-License-Identifier: MPL-2.0

package projectsync

import "golang.org/x/sys/windows"

func diskFree(folder string) int64 {
	path, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return -1
	}
	var free uint64
	if windows.GetDiskFreeSpaceEx(path, &free, nil, nil) != nil {
		return -1
	}
	return int64(free)
}

func flushDisk() {}

const flushEach = true // Windows flushes a file at a time
