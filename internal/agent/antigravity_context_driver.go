// SPDX-License-Identifier: MPL-2.0

//go:build !js

package agent

// The driver that reads Antigravity's conversations (agyContextUsage). The
// browser client (GOOS=js) runs no agent, and modernc's libc does not build
// there.
import _ "modernc.org/sqlite"
