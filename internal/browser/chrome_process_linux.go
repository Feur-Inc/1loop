// SPDX-License-Identifier: MPL-2.0

package browser

import "syscall"

// chromeDeathSignal kills Chrome when 1loop dies, as chromedp does by
// itself unless a ModifyCmdFunc is given.
func chromeDeathSignal(attr *syscall.SysProcAttr) { attr.Pdeathsig = syscall.SIGKILL }
