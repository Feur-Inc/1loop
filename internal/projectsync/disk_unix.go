// SPDX-License-Identifier: MPL-2.0

//go:build unix

package projectsync

import "golang.org/x/sys/unix"

// diskFree is how many bytes the disk of a folder still takes.
func diskFree(folder string) int64 {
	var stat unix.Statfs_t
	if unix.Statfs(folder, &stat) != nil {
		return -1
	}
	return int64(stat.Bavail) * int64(stat.Bsize)
}

// flushDisk waits until what was written is on the disk.
func flushDisk() { unix.Sync() }

const flushEach = false // flushDisk does it for every file at once
