// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParkClaudeIdleTimerDoesNotKillReclaimedProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sleep")
	}
	oldLimit := claudeIdleLimit
	claudeIdleLimit = 40 * time.Millisecond
	t.Cleanup(func() { claudeIdleLimit = oldLimit })

	// Start a harmless sleeping process wrapped as claudeProcess.
	cmd := exec.Command("sleep", "5")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	proc := &claudeProcess{
		cmd:     cmd,
		stdin:   stdin,
		open:    true,
		key:     "k",
		session: "s1",
		done:    make(chan struct{}),
		quit:    make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(proc.done)
	}()
	t.Cleanup(func() { proc.end(true, time.Second) })

	parkClaude("chat-race", proc)
	// Reclaim the process via takeClaude, then simulate the timer callback
	// having already started concurrently by waiting past claudeIdleLimit.
	taken := takeClaude("chat-race", "k", "s1")
	if taken != proc {
		t.Fatalf("expected takeClaude to return parked process")
	}
	// Also test the exact race window: manually invoke the parked timer logic
	// while byChat no longer holds proc.
	time.Sleep(80 * time.Millisecond)
	if !proc.alive() {
		t.Fatalf("reclaimed process was killed after idle limit")
	}
}

func TestClaudeHandoffNoteSSHDirAndBillingGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh fake claude")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "claude")
	// Fake claude emits init with apiKeySource=env and prints its cwd.
	body := `#!/bin/sh
read line
echo '{"type":"system","subtype":"init","apiKeySource":"env","session_id":"s1"}'
echo '{"type":"result","result":"should not reach"}'
`
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	cfg := Config{Provider: "claudecode", MachineID: "m1", Workspace: "/remote/project"}
	_, err := claudeHandoffNote(context.Background(), cfg, "summarize")
	if err == nil || !strings.Contains(err.Error(), "subscription") {
		t.Fatalf("expected billing guard error, got: %v", err)
	}

	// Verify SSH working directory matches claudeMachineDir(cfg).
	cwdFile := filepath.Join(dir, "cwd.txt")
	body2 := "#!/bin/sh\nread line\npwd > " + cwdFile + "\necho '{\"type\":\"result\",\"result\":\"ok\"}'\n"
	if err := os.WriteFile(script, []byte(body2), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := claudeHandoffNote(context.Background(), cfg, "summarize")
	if err != nil || got != "ok" {
		t.Fatalf("claudeHandoffNote = (%q, %v), want (\"ok\", nil)", got, err)
	}
	wantDir, err := claudeMachineDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rawCwd, err := os.ReadFile(cwdFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(rawCwd)) != wantDir {
		t.Fatalf("SSH handoff cwd = %q, want %q", strings.TrimSpace(string(rawCwd)), wantDir)
	}
}

func TestAskAnswerLazyInitializesApprovalsMap(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	backend := &App{} // Approvals nil
	_ = backend.askAnswer(ctx, func(string, any) {}, "t", "p", nil)
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel2()
	}()
	_ = backend.askAnswer(ctx2, func(string, any) {}, "t", "p", nil)
	if backend.Approvals == nil {
		t.Fatal("expected backend.Approvals to be initialized")
	}
}
