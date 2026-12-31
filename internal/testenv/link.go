// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
)

// link is how 1loop acts on an environment. A turn's id names its folder
// there and marks everything it starts, so that clean finds it all.
type link interface {
	// connect reaches the environment and says what system it runs.
	connect(ctx context.Context) (system string, err error)
	// lock takes the lock on the environment for me, or says who holds it.
	// stale, when set, is a holder that is gone: its lock is taken over.
	lock(ctx context.Context, me, stale string) (holder string, err error)
	// beat shows that me still uses the environment; false when it lost it.
	beat(ctx context.Context, me string, count int) (bool, error)
	unlock(ctx context.Context, me string) error
	// prepare makes the turn's folder and notes what is there, for clean.
	prepare(ctx context.Context, turn string) (before []string, err error)
	folder(turn string) string
	// start runs a command in the turn's folder; cancelling ctx stops it
	// and what it started.
	start(ctx context.Context, turn, command string, stdout, stderr io.Writer) (wait func() (int, error), err error)
	put(ctx context.Context, local, remote string) error
	get(ctx context.Context, remote, local string) error
	// clean removes everything the turn left.
	clean(ctx context.Context, turn string, before []string) error
	close()
}

// adbLink is a link that also takes adb's own commands.
type adbLink interface {
	adb(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error)
}

// kinds are the kinds of environment, in the order the settings list them.
var kinds = []struct {
	id, label string
	program   string // what this computer needs to use it
	open      func(env Environment, secrets Secrets) link
}{
	{SSH, "SSH (PC or VM)", "", func(env Environment, secrets Secrets) link { return newSSHLink(env, secrets) }},
	{Android, "Android (adb)", "adb", func(env Environment, _ Secrets) link { return newAndroidLink(env) }},
	{Docker, "Docker", "docker", func(env Environment, _ Secrets) link { return newDockerLink(env) }},
	{Command, "Other (a command)", "", func(env Environment, _ Secrets) link { return newCommandLink(env) }},
}

// Kinds are the kinds of environment this computer can use, or why not.
func Kinds() []KindInfo {
	var out []KindInfo
	for _, kind := range kinds {
		info := KindInfo{ID: kind.id, Label: kind.label}
		if kind.program != "" {
			if _, err := exec.LookPath(kind.program); err != nil {
				info.Missing = kind.program + " is not installed on this computer"
			}
		}
		out = append(out, info)
	}
	return out
}

// KindLabel names a kind.
func KindLabel(id string) string {
	for _, kind := range kinds {
		if kind.id == id {
			return kind.label
		}
	}
	return id
}

// openLink is the link to an environment; nothing connects yet.
func openLink(env Environment, secrets Secrets) (link, error) {
	for _, kind := range kinds {
		if kind.id == env.Kind {
			return kind.open(env, secrets), nil
		}
	}
	return nil, fmt.Errorf("This version of 1loop does not know this kind of environment")
}

// UnknownHostKey: the machine's host key was never trusted.
type UnknownHostKey struct{ Key string } // "type SHA256:…"

func (err *UnknownHostKey) Error() string {
	return "Its host key is not trusted yet: open it in Settings → Test environments and press Test"
}

// runLocal runs a program of this computer to its end, its input given.
// Cancelling closes its input first, so that what watches it over there can
// stop what it started, then ends it.
func runLocal(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	wait, err := startLocal(ctx, argv, stdin, stdout, stderr)
	if err != nil {
		return -1, err
	}
	return wait()
}

// startLocal is runLocal, without waiting. A nil stdin stays open until the
// program ends or ctx does.
func startLocal(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (func() (int, error), error) {
	command := exec.Command(argv[0], argv[1:]...)
	platform.PrepareProcess(command)
	command.Stdout, command.Stderr = stdout, stderr
	command.WaitDelay = 2 * time.Second
	input, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%s is not installed on this computer", argv[0])
		}
		return nil, err
	}
	if stdin != nil {
		go func() {
			_, _ = io.Copy(input, stdin)
			_ = input.Close()
		}()
	}
	ended := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = input.Close()
		select {
		case <-ended:
		case <-time.After(4 * time.Second):
			_ = platform.KillProcessTree(command)
		}
	})
	return func() (int, error) {
		err := command.Wait()
		close(ended)
		stop()
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), fmt.Errorf("exit status %d", exit.ExitCode())
		}
		if err != nil {
			return -1, err
		}
		return 0, nil
	}, nil
}

// outputOf runs a program and returns what it printed on both outputs.
func outputOf(ctx context.Context, stdin string, argv ...string) (string, int, error) {
	var out lockedBuffer
	code, err := runLocal(ctx, argv, strings.NewReader(stdin), &out, &out)
	return strings.TrimSpace(out.String()), code, err
}

// lockedBuffer takes two outputs at once, 1 MiB at most.
type lockedBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (buffer *lockedBuffer) Write(p []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	if room := 1<<20 - buffer.data.Len(); room > 0 {
		buffer.data.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (buffer *lockedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.data.String()
}

// failure is a failed step, with what the program said rather than its
// exit code.
func failure(what, output string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: no answer in time", what)
	}
	if output != "" {
		lines := strings.Split(strings.TrimSpace(output), "\n")
		return fmt.Errorf("%s: %s", what, strings.TrimSpace(lines[len(lines)-1]))
	}
	return fmt.Errorf("%s: %w", what, err)
}
