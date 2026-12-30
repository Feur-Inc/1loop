// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"errors"

	"1loop/internal/extensions"
)

// extensionHost: the browser client installs nothing itself, its server
// does (serverExtensions).
func (ui *desktopUI) extensionHost() extensions.Host {
	return extensions.Host{
		Changed:  func() {},
		Projects: func() string { return "" },
		StartChat: func(string, string, string) (string, string, error) {
			return "", "", errors.New("Open a server to install extensions")
		},
	}
}
