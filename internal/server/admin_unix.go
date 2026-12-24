// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package server

import (
	"os"
	"syscall"
)

// socketBase is where 1loop makes its folder for sockets.
func socketBase() (string, error) { return os.TempDir(), nil }

// privateFolder: the folder belongs to the user this server runs as, and
// nobody else can open it.
func privateFolder(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.Mode().Perm() == 0700
}
