// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"1loop/internal/platform"
)

// A project's environment variables (#408) reach the shell tool and its
// background tasks, and are not saved with the chat; their values are not
// in the model's instructions.
func TestProjectEnvReachesShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash commands")
	}
	secret := `s3cr'et "$HOME"`
	cfg := Config{Workspace: t.TempDir(), Env: map[string]string{"ONELOOP_TEST_TOKEN": secret, "bad name": "x"}}
	tasks := &BackgroundTasks{}
	done := make(chan BackgroundTaskInfo, 1)
	tasks.OnFinish = func(info BackgroundTaskInfo, _ Message) { done <- info }
	cfg.Tasks = tasks
	ctx := context.WithValue(toolContext(context.Background(), cfg), approvalContextKey{}, approvalPolicy{yolo: true})

	text, err := runShell(t, ctx, cfg.Workspace, map[string]any{"command": `printf %s "$ONELOOP_TEST_TOKEN"`})
	if got := commandJSON(t, text); err != nil || got["stdout"] != secret {
		t.Fatalf("the shell tool did not get the project's variable: %v %+v", err, got)
	}
	if _, err := runShell(t, ctx, cfg.Workspace, map[string]any{"command": `printf %s "$ONELOOP_TEST_TOKEN" > out.txt`, "run_in_background": true}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the background task did not end")
	}
	text, _ = runShell(t, ctx, cfg.Workspace, map[string]any{"command": "cat out.txt"})
	if got := commandJSON(t, text); got["stdout"] != secret {
		t.Fatalf("a background task did not get the project's variable: %+v", got)
	}

	saved, _ := json.Marshal(cfg)
	if strings.Contains(string(saved), "s3cr") || strings.Contains(string(saved), "ONELOOP_TEST_TOKEN") {
		t.Fatalf("the variables are saved with the chat: %s", saved)
	}
	if strings.Contains(systemInstructions(cfg), "s3cr") {
		t.Fatal("a variable's value is in the model's instructions")
	}
}

// Every harness's model is told the names of the project's variables, once
// and without their values; a project without any adds nothing.
func TestProjectEnvNamesReachModel(t *testing.T) {
	cfg := Config{Workspace: t.TempDir(), Env: map[string]string{"B_TOKEN": "s3cret=1\nline", "A_URL": "hidden-url", "bad name": "x"}}
	bare := cfg
	bare.Env = nil
	for name, build := range map[string]func(Config) string{
		"compatible":  systemInstructions,
		"claudecode":  harnessBaseInstructions,
		"antigravity": func(cfg Config) string { return agySystemAppend(cfg, agyProfile(cfg)) },
	} {
		prompt := build(cfg)
		if strings.Count(prompt, "available to your commands: A_URL, B_TOKEN. They may hold sensitive data") != 1 {
			t.Errorf("%s: the variables' names are not in the instructions once", name)
		}
		for _, hidden := range []string{"s3cret", "hidden-url", "bad name"} {
			if strings.Contains(prompt, hidden) {
				t.Errorf("%s: %q is in the instructions", name, hidden)
			}
		}
		if strings.Contains(build(bare), "Project environment variables") {
			t.Errorf("%s: a project without variables mentions them", name)
		}
	}
}

// Antigravity CLI runs receive the project's environment variables (#408)
// through agyProcess, just like Claude Code and the built-in shell tool.
func TestProjectEnvReachesAntigravityProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub")
	}
	bin := t.TempDir()
	stub := filepath.Join(bin, "agy")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")

	ctx := platform.WithProjectEnv(context.Background(), map[string]string{"TEST1LOOP": "hello-env"})
	cmd, err := agyACPCommand(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("agyACPCommand: %v", err)
	}
	if !slices.Contains(cmd.Env, "TEST1LOOP=hello-env") {
		t.Fatalf("agyACPCommand env missing TEST1LOOP=hello-env")
	}
}

// Claude Code runs receive the project's environment variables (#408) even
// when started with context.WithoutCancel(ctx), and changing cfg.Env changes
// claudeProcessKey so a parked process is not reused with stale variables.
func TestProjectEnvReachesClaudeProcessAndKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub")
	}
	bin := t.TempDir()
	stub := filepath.Join(bin, "claude")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ONELOOP_FLATPAK", "")

	cfg := Config{Workspace: t.TempDir(), Env: map[string]string{"TEST1LOOP": "v1"}}
	ctx := context.WithoutCancel(toolContext(context.Background(), cfg))
	cmd, err := claudeCommand(ctx, "", cfg.Workspace)
	if err != nil {
		t.Fatalf("claudeCommand: %v", err)
	}
	if !slices.Contains(cmd.Env, "TEST1LOOP=v1") {
		t.Fatalf("claudeCommand env missing TEST1LOOP=v1")
	}

	k1 := claudeProcessKey(cfg, nil)
	cfg.Env = map[string]string{"TEST1LOOP": "v2"}
	k2 := claudeProcessKey(cfg, nil)
	if k1 == k2 {
		t.Fatalf("claudeProcessKey did not change when cfg.Env changed")
	}
}
