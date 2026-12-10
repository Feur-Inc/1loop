// SPDX-License-Identifier: MPL-2.0

//go:build !unix

package ipc

import "os"

func ownedByMe(os.FileInfo) bool { return true }
