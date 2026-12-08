// SPDX-License-Identifier: MPL-2.0

//go:build unix && !linux

package browser

import "syscall"

func chromeDeathSignal(*syscall.SysProcAttr) {}
