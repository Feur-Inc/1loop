// SPDX-License-Identifier: MPL-2.0

package platform

import (
	"context"
	"strings"
	"testing"
)

func TestShellCommandExitCode(t *testing.T) {
	for _, test := range []struct {
		command string
		code    int
		output  string
	}{
		{"cmd /c exit 7", 7, ""},
		{"cmd /c exit 2 # a comment", 2, ""},
		{"Write-Output before; cmd /c exit 42", 42, "before"},
		{"cmd /c exit 7; Write-Output after", 0, "after"},
		{"Write-Output fine", 0, "fine"},
		{"Write-Output 'joined' `", 0, "joined"},
		{"Write-Output @'\nhere\n'@", 0, "here"},
		{"exit 3", 3, ""},
		{"Get-Item C:\\does-not-exist-1loop", 1, "does-not-exist-1loop"},
		{"throw 'broken'", 1, "broken"},
		{"cmd /c exit -1073741819", -1073741819, ""},
	} {
		t.Run(test.command, func(t *testing.T) {
			t.Parallel()
			command := ShellCommand(context.Background(), test.command)
			PrepareProcess(command)
			output, _ := command.CombinedOutput()
			if command.ProcessState == nil {
				t.Fatal("PowerShell did not start")
			}
			if code := command.ProcessState.ExitCode(); int32(code) != int32(test.code) {
				t.Errorf("exit code %d, want %d (%s)", code, test.code, output)
			}
			if !strings.Contains(string(output), test.output) || strings.Contains(string(output), "LASTEXITCODE") {
				t.Errorf("output %q, want %q", output, test.output)
			}
		})
	}
}
