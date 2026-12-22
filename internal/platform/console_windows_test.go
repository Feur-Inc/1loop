// SPDX-License-Identifier: MPL-2.0

package platform

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

// A program 1loop starts gets no console window of its own.
func TestHideConsole(t *testing.T) {
	if os.Getenv("ONELOOP_TEST_CONSOLE") == "1" {
		window, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		if window != 0 {
			os.Exit(3)
		}
		os.Exit(0)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestHideConsole$")
	command.Env = append(os.Environ(), "ONELOOP_TEST_CONSOLE=1")
	PrepareProcess(command)
	HideConsole(command)
	if command.SysProcAttr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Error("HideConsole dropped the flags already set")
	}
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("the program has a console window: %v %s", err, out)
	}
}
