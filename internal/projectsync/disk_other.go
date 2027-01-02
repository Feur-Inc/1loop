// SPDX-License-Identifier: MPL-2.0

//go:build !unix && !windows

package projectsync

func diskFree(string) int64 { return -1 }

func flushDisk() {}

const flushEach = false
