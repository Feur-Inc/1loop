// SPDX-License-Identifier: MPL-2.0

//go:build !unix

package browser

import "os/exec"

// On Windows Chrome ends its own GPU, renderer and utility processes when
// it closes. Its process is gone by the time killChromeLeftovers runs, and
// its id may already be another program's: killing that tree would end
// someone else's processes.
func prepareChrome(*exec.Cmd)       {}
func killChromeLeftovers(*exec.Cmd) {}
