// SPDX-License-Identifier: MPL-2.0

package sshmachine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"1loop/internal/platform"
	"1loop/internal/terminal"
)

// Machine is one SSH machine: connections opened on first use, and again
// after the network dropped them.
type Machine struct {
	mu       sync.Mutex
	settings Settings
	secrets  Secrets
	trust    TrustFunc
	conns    []*connection
	home     string    // the user's home folder there, for ~/
	dialing  *dialCall // the connection being opened, outside mu (#521)
}

// dialCall is one connection being opened: the others who need one wait
// for it rather than dial too, or wait for mu meanwhile.
type dialCall struct {
	done chan struct{}
	conn *connection
	err  error
}

// maxConnections bounds the connections to one machine. OpenSSH allows 10
// sessions on each (MaxSessions): terminals, commands and background tasks
// beyond that go on another connection.
const maxConnections = 6

// New is a machine for these settings; nothing connects yet.
func New(settings Settings, secrets Secrets, trust TrustFunc) *Machine {
	return &Machine{settings: settings, secrets: secrets, trust: trust}
}

func (machine *Machine) Label() string { return machine.settings.Label() }

// Settings is what the machine was made with.
func (machine *Machine) Settings() Settings { return machine.settings }

// Close ends every connection.
func (machine *Machine) Close() {
	machine.mu.Lock()
	defer machine.mu.Unlock()
	for _, conn := range machine.conns {
		conn.close()
	}
	machine.conns = nil
}

// connect opens a new connection, with its SFTP client.
func (machine *Machine) connect(ctx context.Context) (*connection, error) {
	client, err := dial(ctx, machine.settings, machine.secrets, machine.trust)
	if err != nil {
		return nil, err
	}
	files, err := sftp.NewClient(client)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("%s has no SFTP service, which 1loop needs for files: %w", machine.Label(), err)
	}
	conn := &connection{client: client, files: files, broken: make(chan struct{})}
	go func() {
		client.Wait()
		close(conn.broken)
	}()
	go conn.keepAlive()
	if home, err := files.Getwd(); err == nil {
		machine.mu.Lock()
		if machine.home == "" {
			machine.home = home
		}
		machine.mu.Unlock()
	}
	return conn, nil
}

// pruneLocked drops the connections the network broke; mu is held.
func (machine *Machine) pruneLocked() {
	kept := machine.conns[:0]
	for _, conn := range machine.conns {
		if conn.alive() {
			kept = append(kept, conn)
		} else {
			conn.close()
		}
	}
	machine.conns = kept
}

// dialOne opens a connection and keeps it, mu not held meanwhile: a slow
// or unreachable machine, or a host key the user has not answered yet, no
// longer blocks Path() and the calls that have a connection already. One
// dial at a time; who comes meanwhile waits for it, with its own context.
func (machine *Machine) dialOne(ctx context.Context) (*connection, error) {
	machine.mu.Lock()
	call := machine.dialing
	if call == nil {
		call = &dialCall{done: make(chan struct{})}
		machine.dialing = call
		machine.mu.Unlock()
		call.conn, call.err = machine.connect(ctx)
		machine.mu.Lock()
		machine.dialing = nil
		if call.err == nil {
			machine.conns = append(machine.conns, call.conn)
		}
		machine.mu.Unlock()
		close(call.done)
		return call.conn, call.err
	}
	machine.mu.Unlock()
	select {
	case <-call.done:
		return call.conn, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// first is a working connection: the first one alive, or a new one.
func (machine *Machine) first(ctx context.Context) (*connection, error) {
	machine.mu.Lock()
	machine.pruneLocked()
	if len(machine.conns) > 0 {
		conn := machine.conns[0]
		machine.mu.Unlock()
		return conn, nil
	}
	machine.mu.Unlock()
	return machine.dialOne(ctx)
}

// session opens a session on a connection that still has room for one.
func (machine *Machine) session(ctx context.Context) (*ssh.Session, error) {
	if _, err := machine.first(ctx); err != nil {
		return nil, err
	}
	// Opening a session is a round trip: not under mu.
	machine.mu.Lock()
	conns := append([]*connection(nil), machine.conns...)
	machine.mu.Unlock()
	var last error
	for _, conn := range conns {
		if !conn.alive() {
			continue
		}
		session, err := conn.client.NewSession()
		if err == nil {
			return session, nil
		}
		last = err
	}
	if len(conns) >= maxConnections {
		return nil, fmt.Errorf("%s accepts no more sessions: close a terminal or stop a background task (%v)", machine.Label(), last)
	}
	conn, err := machine.dialOne(ctx)
	if err != nil {
		return nil, err
	}
	return conn.client.NewSession()
}

func (machine *Machine) files(ctx context.Context) (*sftp.Client, error) {
	conn, err := machine.first(ctx)
	if err != nil {
		return nil, err
	}
	return conn.files, nil
}

// Check connects, and says whether the projects folder exists there.
func (machine *Machine) Check(ctx context.Context) (string, error) {
	files, err := machine.files(ctx)
	if err != nil {
		return "", err
	}
	folder := machine.Path(machine.settings.Projects)
	info, err := files.Stat(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "Connected. The projects folder " + folder + " does not exist yet: 1loop creates it with the first project.", nil
	case err != nil:
		return "", err
	case !info.IsDir():
		return "", fmt.Errorf("%s is not a folder", folder)
	}
	return "Connected. Projects go in " + folder + ".", nil
}

// Path reads ~/ as the user's home folder on the machine.
func (machine *Machine) Path(name string) string {
	machine.mu.Lock()
	home := machine.home
	machine.mu.Unlock()
	if home != "" && (name == "~" || strings.HasPrefix(name, "~/")) {
		return path.Join(home, strings.TrimPrefix(name, "~"))
	}
	return name
}

// ProjectsFolder is where projects go, ~/ resolved (connected first).
func (machine *Machine) ProjectsFolder(ctx context.Context) (string, error) {
	if _, err := machine.files(ctx); err != nil {
		return "", err
	}
	return path.Clean(machine.Path(machine.settings.Projects)), nil
}

// ---------------------------------------------------------------------------
// Files, over SFTP.

func (machine *Machine) ReadFile(ctx context.Context, name string) ([]byte, error) {
	files, err := machine.files(ctx)
	if err != nil {
		return nil, err
	}
	file, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, 64<<20))
}

// ReadPrefix is the start of a file, at most limit bytes.
func (machine *Machine) ReadPrefix(ctx context.Context, name string, limit int64) ([]byte, error) {
	files, err := machine.files(ctx)
	if err != nil {
		return nil, err
	}
	file, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}

// WriteFile replaces a file's content, or creates it when create (and
// fails then if it exists). An existing file keeps its permissions.
func (machine *Machine) WriteFile(ctx context.Context, name string, data []byte, create bool) error {
	files, err := machine.files(ctx)
	if err != nil {
		return err
	}
	flags := os.O_WRONLY | os.O_TRUNC
	if create {
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	file, err := files.OpenFile(name, flags)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func (machine *Machine) Remove(ctx context.Context, name string) error {
	files, err := machine.files(ctx)
	if err != nil {
		return err
	}
	return files.Remove(name)
}

func (machine *Machine) MkdirAll(ctx context.Context, name string) error {
	files, err := machine.files(ctx)
	if err != nil {
		return err
	}
	return files.MkdirAll(name)
}

func (machine *Machine) ReadDir(ctx context.Context, name string) ([]fs.FileInfo, error) {
	files, err := machine.files(ctx)
	if err != nil {
		return nil, err
	}
	return files.ReadDir(name)
}

func (machine *Machine) Lstat(ctx context.Context, name string) (fs.FileInfo, error) {
	files, err := machine.files(ctx)
	if err != nil {
		return nil, err
	}
	return files.Lstat(name)
}

// RealPath is an existing path with its links resolved, by the machine.
func (machine *Machine) RealPath(ctx context.Context, name string) (string, error) {
	files, err := machine.files(ctx)
	if err != nil {
		return "", err
	}
	if _, err := files.Stat(name); err != nil {
		return "", err
	}
	return files.RealPath(name)
}

// ---------------------------------------------------------------------------
// Commands.

// quote is a word for a POSIX shell.
func quote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// commandScript runs command in dir with bash (else sh), in its own process
// group (setsid, else the shell's job control), its input empty. The
// session's input stays open while 1loop waits: when 1loop closes it (Stop,
// a time limit), the watcher ends the whole group, as closing a session
// alone leaves the command running. The watcher reads that input from fd 3:
// a background list without job control would get /dev/null instead.
func commandScript(dir, command string, env ...string) string {
	return "exec 3<&0\n" +
		"cd " + quote(dir) + " || exit 1\n" +
		strings.Join(env, "") +
		"export PAGER=cat GIT_PAGER=cat GIT_TERMINAL_PROMPT=0 TERM=dumb\n" +
		"shell=sh; command -v bash >/dev/null 2>&1 && shell=bash\n" +
		"if command -v setsid >/dev/null 2>&1; then setsid $shell -c " + quote(command) + " </dev/null &\n" +
		"else set -m 2>/dev/null; $shell -c " + quote(command) + " </dev/null & fi\n" +
		"pid=$!\n" +
		"set +m 2>/dev/null\n" +
		"(while read -r line; do :; done; kill -TERM -$pid 2>/dev/null || kill -TERM $pid 2>/dev/null; sleep 2; kill -KILL -$pid 2>/dev/null || kill -KILL $pid 2>/dev/null) <&3 >/dev/null 2>&1 &\n" +
		"watcher=$!\n" +
		"exec 3<&-\n" +
		"wait $pid\n" +
		"status=$?\n" +
		"kill $watcher 2>/dev/null\n" + // not waited for: Android's shell would then end by the same signal
		"exit $status\n"
}

// CommandScript is commandScript, for a shell reached another way than a
// machine's (internal/testenv): its input must stay open while it runs.
func CommandScript(dir, command string, env ...string) string {
	return commandScript(dir, command, env...)
}

// Exec runs a command line as the machine's own shell reads it, whatever
// that shell is (PowerShell, cmd), in the user's home folder. A nil input
// stays open until the command ends; cancelling ctx closes it, then the
// session, which may leave what the command started.
func (machine *Machine) Exec(ctx context.Context, line string, input io.Reader, stdout, stderr io.Writer) (func() (int, error), error) {
	session, err := machine.session(ctx)
	if err != nil {
		return nil, err
	}
	session.Stdout, session.Stderr = stdout, stderr
	pipe, err := session.StdinPipe()
	if err == nil {
		err = session.Start(line)
	}
	if err != nil {
		session.Close()
		return nil, err
	}
	if input != nil {
		go func() {
			_, _ = io.Copy(pipe, input)
			_ = pipe.Close()
		}()
	}
	return waitSession(ctx, session, pipe), nil
}

// Put sends a file or a folder of this computer to the machine, over what
// is already there. Links and special files of a folder are left out.
func (machine *Machine) Put(ctx context.Context, local, remote string) error {
	files, err := machine.files(ctx)
	if err != nil {
		return err
	}
	return filepath.WalkDir(local, func(name string, entry fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		inside, err := filepath.Rel(local, name)
		if err != nil {
			return err
		}
		target := path.Join(remote, filepath.ToSlash(inside))
		if entry.IsDir() {
			return makeFolder(files, target)
		}
		info, err := os.Stat(name)
		if name != local && !entry.Type().IsRegular() {
			return nil
		}
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file nor a folder (%v)", name, err)
		}
		source, err := os.Open(name)
		if err != nil {
			return err
		}
		defer source.Close()
		if name == local {
			if err := makeFolder(files, path.Dir(target)); err != nil {
				return err
			}
		}
		file, err := files.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			return fmt.Errorf("%s: %w", target, err)
		}
		stop := context.AfterFunc(ctx, func() { file.Close() })
		defer stop()
		_, err = file.ReadFrom(source)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err == nil && info.Mode()&0o111 != 0 {
			_ = files.Chmod(target, 0o755) // a program stays one; Windows has no such mode
		}
		return err
	})
}

// makeFolder is MkdirAll that stops at the first parent that exists: on
// Windows, asking about the ones above it (/, /C:) can fail.
func makeFolder(files *sftp.Client, name string) error {
	if info, err := files.Stat(name); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s is a file", name)
		}
		return nil
	}
	if parent := path.Dir(name); parent != name {
		if err := makeFolder(files, parent); err != nil {
			return err
		}
	}
	if err := files.Mkdir(name); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Get copies a file or a folder of the machine to this computer. Links and
// special files of a folder are left out.
func (machine *Machine) Get(ctx context.Context, remote, local string) error {
	files, err := machine.files(ctx)
	if err != nil {
		return err
	}
	info, err := files.Stat(remote)
	if err != nil {
		return fmt.Errorf("%s: %w", remote, err)
	}
	return getTree(ctx, files, remote, local, info)
}

func getTree(ctx context.Context, files *sftp.Client, remote, local string, info fs.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.MkdirAll(local, 0o755); err != nil {
			return err
		}
		entries, err := files.ReadDir(remote)
		if err != nil {
			return fmt.Errorf("%s: %w", remote, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || !entry.IsDir() && !entry.Mode().IsRegular() {
				continue // the machine names them: none may lead elsewhere
			}
			if err := getTree(ctx, files, path.Join(remote, name), filepath.Join(local, name), entry); err != nil {
				return err
			}
		}
		return nil
	}
	source, err := files.Open(remote)
	if err != nil {
		return fmt.Errorf("%s: %w", remote, err)
	}
	defer source.Close()
	stop := context.AfterFunc(ctx, func() { source.Close() })
	defer stop()
	file, err := os.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = source.WriteTo(file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

// Start runs a command in dir; output receives stdout and stderr. Cancelling
// ctx stops the command and what it started. wait returns its exit code.
func (machine *Machine) Start(ctx context.Context, dir, command string, output io.Writer) (func() (int, error), error) {
	return machine.StartStreams(ctx, dir, command, output, output)
}

// StartStreams preserves stdout and stderr separately for structured tool results.
func (machine *Machine) StartStreams(ctx context.Context, dir, command string, stdout, stderr io.Writer) (func() (int, error), error) {
	session, err := machine.session(ctx)
	if err != nil {
		return nil, err
	}
	input, err := session.StdinPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	session.Stdout, session.Stderr = stdout, stderr
	if err := session.Start("sh -c " + quote(commandScript(dir, command, platform.ExportScript(ctx)))); err != nil {
		session.Close()
		return nil, err
	}
	return waitSession(ctx, session, input), nil
}

// waitSession is how a started session's command is waited for, and
// stopped with ctx.
func waitSession(ctx context.Context, session *ssh.Session, input io.Closer) func() (int, error) {
	stop := context.AfterFunc(ctx, func() {
		input.Close()
		// A machine that does not end the group still gets its session closed.
		time.AfterFunc(5*time.Second, func() { session.Close() })
	})
	return func() (int, error) {
		err := session.Wait()
		stop()
		session.Close()
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return exit.ExitStatus(), fmt.Errorf("exit status %d", exit.ExitStatus())
		}
		if err != nil {
			return -1, err
		}
		return 0, nil
	}
}

// Output runs a command and returns its output, for short ones.
func (machine *Machine) Output(ctx context.Context, dir, command string) (string, int, error) {
	var buffer strings.Builder
	var mu sync.Mutex
	wait, err := machine.Start(ctx, dir, command, writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buffer.Write(p)
	}))
	if err != nil {
		return "", -1, err
	}
	code, err := wait()
	mu.Lock()
	defer mu.Unlock()
	return buffer.String(), code, err
}

type writerFunc func([]byte) (int, error)

func (write writerFunc) Write(p []byte) (int, error) { return write(p) }

// ---------------------------------------------------------------------------
// Terminal: the user's login shell in a pseudo-terminal of the machine.

type sshTerminal struct {
	session *ssh.Session
	input   io.WriteCloser
	output  io.Reader
	once    sync.Once
}

func (machine *Machine) Terminal(ctx context.Context, dir string) (terminal.Process, error) {
	session, err := machine.session(ctx)
	if err != nil {
		return nil, err
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := session.RequestPty("xterm-256color", 30, 100, modes); err != nil {
		session.Close()
		return nil, err
	}
	input, err := session.StdinPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	output, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	session.Stderr = io.Discard // a pseudo-terminal sends both on one stream
	// The project's variables (#408) are exported before the login shell,
	// which inherits them.
	shell := `cd ` + quote(dir) + ` 2>/dev/null; export COLORTERM=truecolor; ` + platform.ExportScript(ctx) + `exec "${SHELL:-/bin/sh}" -l`
	if err := session.Start("sh -c " + quote(shell)); err != nil {
		session.Close()
		return nil, err
	}
	process := &sshTerminal{session: session, input: input, output: output}
	context.AfterFunc(ctx, func() { process.Close() })
	return process, nil
}

func (process *sshTerminal) Read(p []byte) (int, error)  { return process.output.Read(p) }
func (process *sshTerminal) Write(p []byte) (int, error) { return process.input.Write(p) }

func (process *sshTerminal) Close() error {
	process.once.Do(func() {
		process.input.Close()
		process.session.Close()
	})
	return nil
}

func (process *sshTerminal) Resize(columns, rows int) error {
	return process.session.WindowChange(rows, columns)
}

func (process *sshTerminal) Wait() int {
	err := process.session.Wait()
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return exit.ExitStatus()
	}
	if err != nil {
		return -1
	}
	return 0
}
