// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"1loop/internal/core"
)

// tryLink does everything a turn does on a real environment, and checks
// that nothing of it stays.
func tryLink(t *testing.T, env Environment, secrets Secrets) {
	t.Helper()
	open := func() link {
		reach, err := openLink(env, secrets)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(reach.close)
		return reach
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	began := time.Now()
	must := func(what string, err error) {
		t.Helper()
		t.Logf("%5.1fs %s", time.Since(began).Seconds(), what)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	turn := turnPrefix + core.Identifier()[:10]
	reach := open()
	system, err := reach.connect(ctx)
	must("connect", err)
	windows, android := system == "Windows", system == "Android"
	t.Logf("%s answers: %s", env.Name, system)

	me := "instance " + turn + " 1loop on test"
	holder, err := reach.lock(ctx, me, "")
	must("lock", err)
	if holder != "" {
		t.Fatalf("held by %s", holder)
	}
	defer reach.unlock(context.WithoutCancel(ctx), me)
	before, err := reach.prepare(ctx, turn)
	must("prepare", err)
	defer reach.clean(context.WithoutCancel(ctx), turn, before)
	if kept, err := reach.beat(ctx, me, 1); err != nil || !kept {
		t.Fatalf("beat: %v %v", kept, err)
	}
	fresh := env.Kind == Docker && env.Container == ""
	if !fresh {
		other := open()
		_, err := other.connect(ctx)
		must("second connection", err)
		holder, err := other.lock(ctx, "another x 1loop", "")
		must("second lock", err)
		if holder != me+"|1" {
			t.Fatalf("the lock says %q", holder)
		}
		if kept, err := other.beat(ctx, "another x 1loop", 1); err != nil || kept {
			t.Fatalf("a beat without the lock: %v %v", kept, err)
		}
		holder, err = other.lock(ctx, "another x 1loop", "wrong|1")
		must("wrong takeover", err)
		if holder != me+"|1" {
			t.Fatal("a lock was taken over although it moved")
		}
		holder, err = other.lock(ctx, "another x 1loop", me+"|1")
		must("takeover", err)
		if holder != "" {
			t.Fatalf("not taken over: %q", holder)
		}
		if kept, _ := reach.beat(ctx, me, 2); kept {
			t.Fatal("the old owner believes it still has it")
		}
		must("unlock", other.unlock(ctx, "another x 1loop"))
		_, err = reach.lock(ctx, me, "")
		must("lock again", err)
	}

	run := func(ctx context.Context, command string) (string, int, error) {
		t.Helper()
		var out lockedBuffer
		wait, err := reach.start(ctx, turn, command, &out, &out)
		must(command, err)
		code, err := wait()
		t.Logf("%5.1fs %s: %d", time.Since(began).Seconds(), command, code)
		return strings.TrimSpace(strings.ReplaceAll(out.String(), "\r\n", "\n")), code, err
	}
	hello, where, fail, forever, stray := `echo "héllo '$((40+2))'"`, "pwd", "exit 7", "sleep 300 & sleep 300", "setsid nohup sleep 300 >/dev/null 2>&1 </dev/null & echo started"
	if windows {
		hello, where, forever = `"héllo '$(40+2)'"`, "(Get-Location).Path", "cmd /c ping -n 300 127.0.0.1"
		stray = "Copy-Item C:\\Windows\\System32\\PING.EXE stray.exe; Start-Process -WindowStyle Hidden -FilePath (Resolve-Path .\\stray.exe) -ArgumentList '-n','300','127.0.0.1'; 'started'"
	}
	if out, code, err := run(ctx, hello); err != nil || code != 0 || out != "héllo '42'" {
		t.Fatalf("hello: %q %d %v", out, code, err)
	}
	if out, _, err := run(ctx, where); err != nil || !strings.HasSuffix(out, turn) {
		t.Fatalf("it runs in %q, not in the turn's folder (%v)", out, err)
	}
	if _, code, err := run(ctx, fail); code != 7 || err == nil {
		t.Fatalf("exit 7: %d %v", code, err)
	}

	// Files, both ways, with names a shell would mangle.
	local := t.TempDir()
	tree := map[string]string{"a file.txt": "one\n", "it's/$HOME/deep.bin": string([]byte{0, 1, 2, 255, '\r', '\n'}), "empty/.keep": ""}
	if windows {
		tree = map[string]string{"a file.txt": "one\n", "it's/$HOME/deep.bin": string([]byte{0, 1, 2, 255, '\r', '\n'}), "empty/keep": ""}
	}
	for name, content := range tree {
		must("local folder", os.MkdirAll(filepath.Dir(filepath.Join(local, "tree", name)), 0o755))
		must("local file", os.WriteFile(filepath.Join(local, "tree", name), []byte(content), 0o644))
	}
	ticket := &ticket{ID: turn, env: env, link: reach}
	ticket.env.System = system
	for range 2 { // the second time over the first
		must("send a folder", reach.put(ctx, filepath.Join(local, "tree"), ticket.remotePath("sent tree")))
	}
	must("fetch a folder", reach.get(ctx, ticket.remotePath("sent tree"), filepath.Join(local, "back")))
	for name, content := range tree {
		if data, err := os.ReadFile(filepath.Join(local, "back", name)); err != nil || string(data) != content {
			t.Errorf("%s came back as %q (%v)", name, data, err)
		}
	}
	must("send a file", reach.put(ctx, filepath.Join(local, "tree", "a file.txt"), ticket.remotePath("new/one.txt")))
	must("fetch a file", reach.get(ctx, ticket.remotePath("new/one.txt"), filepath.Join(local, "one.txt")))
	if data, _ := os.ReadFile(filepath.Join(local, "one.txt")); string(data) != "one\n" {
		t.Errorf("one.txt came back as %q", data)
	}
	if err := reach.get(ctx, ticket.remotePath("nothing"), filepath.Join(local, "nothing")); err == nil {
		t.Error("fetched a file that does not exist")
	}
	if runtime.GOOS != "windows" && !windows && !android {
		script := filepath.Join(local, "program")
		must("program", os.WriteFile(script, []byte("#!/bin/sh\necho ran\n"), 0o755))
		must("send a program", reach.put(ctx, script, ticket.remotePath("program")))
		if out, _, err := run(ctx, "./program"); out != "ran" {
			t.Errorf("the program sent: %q %v", out, err)
		}
	}

	// A command stops with its context.
	stopped, stop := context.WithTimeout(ctx, 3*time.Second)
	begun := time.Now()
	_, _, err = run(stopped, forever)
	stop()
	if err == nil || time.Since(begun) > 20*time.Second {
		t.Fatalf("not stopped: %v after %v", err, time.Since(begun))
	}

	if out, _, err := run(ctx, stray); err != nil || !strings.HasSuffix(out, "started") {
		t.Fatalf("stray: %q %v", out, err)
	}
	if device, ok := reach.(adbLink); ok {
		var out lockedBuffer
		if _, err := device.adb(ctx, []string{"reverse", "tcp:47999", "tcp:47999"}, &out, &out); err != nil {
			t.Fatalf("adb reverse: %s %v", out.String(), err)
		}
		for _, forbidden := range [][]string{{"kill-server"}, {"disconnect"}, {"-s", "x", "shell"}, {"reverse", "--remove-all"}} {
			if _, err := device.adb(ctx, forbidden, io.Discard, io.Discard); err == nil {
				t.Errorf("adb %v is allowed", forbidden)
			}
		}
	}
	must("clean", reach.clean(ctx, turn, before))
	if device, ok := reach.(*androidLink); ok {
		if present, err := device.present(ctx); err != nil || fmt.Sprint(present) != fmt.Sprint(before) {
			t.Errorf("before %v, after %v (%v)", before, present, err)
		}
	}
	if !fresh {
		count, probe := "", `n=0; for p in /proc/[0-9]*; do tr '\0' '\n' < $p/environ 2>/dev/null | grep -q '^ONELOOP_TURN='"$id"'$' && n=$((n+1)); done; ls -d "$b/$id" 2>/dev/null; echo "1loop-count $n"`
		var out string
		switch system := reach.(type) {
		case *sshLink:
			if inner, ok := system.link.(*windowsLink); ok {
				out, _ = inner.script(ctx, "$n=@(Get-Process stray -ErrorAction SilentlyContinue).Count; if (Test-Path "+psQuote(inner.folder(turn))+") { $n = 99 }; \"1loop-count $n\"")
			} else {
				inner := system.link.(*posixLink)
				out, _ = inner.script(ctx, "id="+turn+"; b="+quote(inner.base)+"\n"+probe+"\n")
			}
		case *posixLink:
			out, _ = system.script(ctx, "id="+turn+"; b="+quote(system.base)+"\n"+probe+"\n")
		case *androidLink:
			out, _ = system.script(ctx, "id="+turn+"; b="+quote(system.base)+"\n"+probe+"\n")
		case *dockerLink:
			out, _ = system.script(ctx, "id="+turn+"; b="+quote(system.base)+"\n"+probe+"\n")
		}
		if count, _ = answer(out, "1loop-count "); count != "0" || strings.Contains(strings.TrimPrefix(out, "1loop-count"), turn) {
			t.Errorf("left behind: %q", out)
		}
	}
	must("clean twice", reach.clean(ctx, turn, before))
	must("unlock", reach.unlock(ctx, me))
}

func TestCommandLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	t.Setenv("HOME", t.TempDir())
	tryLink(t, Environment{Name: "Here", Kind: Command, Command: "env 'A=b c'"}, Secrets{})
}

// sshServer is a real OpenSSH server for the test's own user.
func sshServer(t *testing.T) (Environment, string) {
	t.Helper()
	server, err := exec.LookPath("sshd")
	if err != nil {
		server = "/usr/sbin/sshd"
		if _, err := os.Stat(server); err != nil {
			t.Skip("no OpenSSH server here")
		}
	}
	dir := t.TempDir()
	for _, name := range []string{"host", "user"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, name)).CombinedOutput(); err != nil {
			t.Skipf("ssh-keygen: %s", out)
		}
	}
	public, _ := os.ReadFile(filepath.Join(dir, "user.pub"))
	_ = os.WriteFile(filepath.Join(dir, "authorized"), public, 0o600)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	config := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s/host\nAuthorizedKeysFile %s/authorized\nPidFile none\nStrictModes no\nUsePAM no\nSetEnv HOME=%s\nSubsystem sftp internal-sftp\n", port, dir, dir, dir)
	_ = os.WriteFile(filepath.Join(dir, "config"), []byte(config), 0o600)
	var log lockedBuffer
	command := exec.Command(server, "-D", "-e", "-f", filepath.Join(dir, "config"))
	command.Stdout, command.Stderr = &log, &log
	if err := command.Start(); err != nil {
		t.Skipf("sshd: %v", err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	eventually(t, "sshd answers", func() bool {
		connection, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err == nil {
			connection.Close()
		}
		return err == nil
	})
	me, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	return Environment{Name: "Machine", Kind: SSH, Host: "127.0.0.1", Port: port, User: me.Username, Auth: "key", KeyPath: filepath.Join(dir, "user")}, dir
}

func TestSSHLink(t *testing.T) {
	env, _ := sshServer(t)
	manager := Open("")
	defer manager.Close()
	result, err := manager.Test(t.Context(), env, Secrets{}, false)
	if err != nil || !strings.Contains(result.HostKey, "SHA256:") {
		t.Fatalf("a machine never met: %+v %v", result, err)
	}
	reach, _ := openLink(env, Secrets{})
	defer reach.close()
	var unknown *UnknownHostKey
	if _, err := reach.connect(t.Context()); !errors.As(err, &unknown) {
		t.Fatalf("connected to a machine nobody trusted: %v", err)
	}
	env.HostKey = result.HostKey
	if result, err = manager.Test(t.Context(), env, Secrets{}, false); err != nil || result.System == "" {
		t.Fatalf("%+v %v", result, err)
	}
	tryLink(t, env, Secrets{})
}

// TestRealEnvironments tries the environments listed in the file
// ONELOOP_TEST_ENVIRONMENTS names: a JSON list of what the settings save,
// each with its password if it has one. For a machine one has at hand, and
// for whoever adds a kind.
func TestRealEnvironments(t *testing.T) {
	path := os.Getenv("ONELOOP_TEST_ENVIRONMENTS")
	if path == "" {
		t.Skip("ONELOOP_TEST_ENVIRONMENTS is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Environment
		Secrets
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	for _, one := range list {
		t.Run(one.Name, func(t *testing.T) {
			if err := one.Environment.Check(); err != nil {
				t.Fatal(err)
			}
			if one.Kind == SSH && one.HostKey == "" {
				reach, _ := openLink(one.Environment, one.Secrets)
				defer reach.close()
				var unknown *UnknownHostKey
				if _, err := reach.connect(t.Context()); errors.As(err, &unknown) { // else ssh already knows it
					one.HostKey = unknown.Key
				}
			}
			tryLink(t, one.Environment, one.Secrets)
		})
	}
}

func TestCheckAndWords(t *testing.T) {
	for _, bad := range []Environment{
		{Kind: SSH}, {Name: "x"}, {Name: "x", Kind: "vnc"}, {Name: "a\nb", Kind: Android, Serial: "x"},
		{Name: "x", Kind: Android, Serial: "-s y"}, {Name: "x", Kind: Android},
		{Name: "x", Kind: Docker}, {Name: "x", Kind: Docker, Image: "--privileged"}, {Name: "x", Kind: Docker, Image: "a", Options: "'open"},
		{Name: "x", Kind: Command}, {Name: "x", Kind: Android, Serial: "x", Minutes: 50, MaxMinutes: 40}, {Name: "x", Kind: SSH, Host: "h"},
	} {
		if bad.tidy().Check() == nil {
			t.Errorf("accepted: %+v", bad)
		}
	}
	words, err := splitWords(`docker exec -e 'A=b c' "d \"e\"" ''`)
	if err != nil || strings.Join(words, "|") != `docker|exec|-e|A=b c|d "e"|` {
		t.Errorf("%q %v", words, err)
	}
	secret := Environment{Name: "Box", Kind: SSH, Host: "10.0.0.9", Port: 2222, User: "bob"}
	if text := secret.redact(Secrets{Password: "pass word"}, "ssh bob@10.0.0.9: 10.0.0.9:2222 refused bob with pass word"); strings.Contains(text, "10.0.0.9") || strings.Contains(text, "bob") || strings.Contains(text, "pass word") {
		t.Errorf("not hidden: %s", text)
	}
	named := Environment{Name: "Box", Kind: SSH, Host: "box.example", Port: 2222, User: "bob"}
	for from, to := range map[string]string{
		"dial tcp 10.0.0.9:2222: connect: connection refused": "dial tcp Box: connect: connection refused",
		"dial tcp [fe80::1%eth0]:2222: i/o timeout":           "dial tcp Box: i/o timeout",
		"lookup box.example: no such host":                    "lookup Box: no such host",
		"tar: a[1]: version 1.2.3":                            "tar: a[1]: version 1.2.3",
	} {
		if text := named.redact(Secrets{}, from); text != to {
			t.Errorf("%q became %q", from, text)
		}
	}
	var said strings.Builder
	phone := Environment{Name: "Pixel", Kind: Android, Serial: "10.0.0.9:5555"}
	if n, err := phone.saying(&said).Write([]byte("adb: device '10.0.0.9:5555' not found\n")); err != nil || n != 38 || said.String() != "adb: device 'Pixel' not found\n" {
		t.Errorf("%d %v %q", n, err, said.String())
	}
}
