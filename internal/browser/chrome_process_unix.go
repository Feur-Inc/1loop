// SPDX-License-Identifier: MPL-2.0

//go:build unix

package browser

import (
	"os/exec"
	"syscall"
)

// prepareChrome starts Chrome in a process group of its own, so that the
// processes it starts (GPU, renderers, utilities) can be ended with it.
// It keeps what chromedp sets when no ModifyCmdFunc is given (chromeDeathSignal).
func prepareChrome(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	chromeDeathSignal(cmd.SysProcAttr)
}

// killChromeLeftovers ends what is left of Chrome's process group once
// Chrome itself has closed: a child it left behind kept its RAM.
func killChromeLeftovers(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
