// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"io"
	"strings"
	"sync"

	"1loop/internal/platform"
	"1loop/internal/sshmachine"
)

// sshLink is a PC or a VM over SSH. What answers says whether it is
// Windows (windows.go) or has a POSIX shell; files go over SFTP.
type sshLink struct {
	machine *sshmachine.Machine
	mu      sync.Mutex
	unknown *UnknownHostKey // the key met, when it is not the trusted one
	link                    // the system's, once connected
}

func newSSHLink(env Environment, secrets Secrets) *sshLink {
	ssh := &sshLink{}
	trust := func(_ context.Context, _, _, keyType, fingerprint string) bool {
		key := keyType + " " + fingerprint
		if key == env.HostKey {
			return true
		}
		ssh.mu.Lock()
		ssh.unknown = &UnknownHostKey{Key: key}
		ssh.mu.Unlock()
		return false
	}
	ssh.machine = sshmachine.New(env.ssh(), sshmachine.Secrets{Password: secrets.Password, Passphrase: secrets.Passphrase}, trust)
	ssh.link = &posixLink{exec: ssh.exec}
	return ssh
}

// exec runs a program there: the machine's shell reads the words.
func (ssh *sshLink) exec(ctx context.Context, words []string, stdin io.Reader, stdout, stderr io.Writer) (func() (int, error), error) {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = quote(word)
	}
	return ssh.machine.Exec(ctx, strings.Join(quoted, " "), stdin, stdout, stderr)
}

func (ssh *sshLink) connect(ctx context.Context) (string, error) {
	windows, err := ssh.isWindows(ctx)
	if err != nil {
		ssh.mu.Lock()
		defer ssh.mu.Unlock()
		if ssh.unknown != nil {
			return "", ssh.unknown
		}
		return "", err
	}
	// Connecting again keeps the same one: a command may still use it.
	if _, was := ssh.link.(*windowsLink); windows && !was {
		ssh.link = &windowsLink{machine: ssh.machine}
	} else if !windows && was {
		ssh.link = &posixLink{exec: ssh.exec}
	}
	return ssh.link.connect(ctx)
}

// isWindows asks the machine: cmd and PowerShell each put its name in one of
// the two words, a POSIX shell in none, whichever the
// SSH server starts.
func (ssh *sshLink) isWindows(ctx context.Context) (bool, error) {
	var out lockedBuffer
	wait, err := ssh.machine.Exec(ctx, "echo %OS% $env:OS", strings.NewReader(""), &out, &out)
	if err != nil {
		return false, err
	}
	if _, err := wait(); strings.TrimSpace(out.String()) == "" { // cut, not a POSIX shell
		return false, errOr(err, "The machine did not answer")
	}
	platform.Devf("testenv", "system: %s", platform.DevText(out.String(), 80))
	return strings.Contains(out.String(), "Windows_NT"), ctx.Err()
}

func (ssh *sshLink) put(ctx context.Context, local, remote string) error {
	return ssh.machine.Put(ctx, local, sftpPath(remote))
}

func (ssh *sshLink) get(ctx context.Context, remote, local string) error {
	return ssh.machine.Get(ctx, sftpPath(remote), local)
}

func (ssh *sshLink) close() { ssh.machine.Close() }

// sftpPath is a path as SFTP names it: C:\x is /C:/x there.
func sftpPath(name string) string {
	if len(name) > 1 && name[1] == ':' {
		return "/" + strings.ReplaceAll(name, `\`, "/")
	}
	return name
}
