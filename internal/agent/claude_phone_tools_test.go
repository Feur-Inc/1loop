// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"slices"
	"testing"
)

func TestClaudeCommandPhoneToolsKeepsAssistantTools(t *testing.T) {
	keptClaude(t)
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "/bin/true")

	// Normal coding chat on the phone: gets WebSearch and --disable-slash-commands.
	cmd, err := claudeCommand(context.Background(), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFlagPair(cmd.Args, "--tools", "WebSearch") {
		t.Fatalf("coding chat on phone should get --tools WebSearch, got %q", cmd.Args)
	}
	if !slices.Contains(cmd.Args, "--disable-slash-commands") {
		t.Fatalf("coding chat on phone should get --disable-slash-commands, got %q", cmd.Args)
	}

	// Assistant session (Loopy) on the phone: passes --tools "" and must not get WebSearch appended.
	cmd, err = claudeCommand(context.Background(), "", t.TempDir(), "--tools", "")
	if err != nil {
		t.Fatal(err)
	}
	if !hasFlagPair(cmd.Args, "--tools", "") {
		t.Fatalf("assistant session should keep --tools \"\", got %q", cmd.Args)
	}
	if hasFlagPair(cmd.Args, "--tools", "WebSearch") {
		t.Fatalf("assistant session on phone must not get --tools WebSearch, got %q", cmd.Args)
	}
	if !slices.Contains(cmd.Args, "--disable-slash-commands") {
		t.Fatalf("assistant session on phone should still get --disable-slash-commands, got %q", cmd.Args)
	}
}

func hasFlagPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}
