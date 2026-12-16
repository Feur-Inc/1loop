// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
)

func TestTrayAvailableFalseWithoutSessionBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/1loop-test-dbus.sock")
	if trayAvailable() {
		t.Fatal("trayAvailable() = true with unreachable session bus, want false")
	}
}
