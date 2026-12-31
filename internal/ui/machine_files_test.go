// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"1loop/internal/sshmachine"
)

// linkedFiles are this computer's, to read. A path is given back with its
// links followed, as OpenSSH does (the library's own server does not).
type linkedFiles struct{ home string }

type infos []os.FileInfo

func (list infos) ListAt(out []os.FileInfo, from int64) (int, error) {
	if from >= int64(len(list)) {
		return 0, io.EOF
	}
	n := copy(out, list[from:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

func (linkedFiles) Fileread(request *sftp.Request) (io.ReaderAt, error) {
	return os.Open(request.Filepath)
}

func (linkedFiles) Filelist(request *sftp.Request) (sftp.ListerAt, error) {
	if request.Method != "List" {
		info, err := os.Stat(request.Filepath)
		return infos{info}, err
	}
	entries, err := os.ReadDir(request.Filepath)
	var list infos
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			list = append(list, info)
		}
	}
	return list, err
}

func (linkedFiles) Lstat(request *sftp.Request) (sftp.ListerAt, error) {
	info, err := os.Lstat(request.Filepath)
	return infos{info}, err
}

func (files linkedFiles) RealPath(name string) (string, error) {
	if !filepath.IsAbs(name) { // "." is where the session starts
		name = filepath.Join(files.home, name)
	}
	return filepath.EvalSymlinks(name)
}

// sftpMachine is an SSH machine that only gives this computer's files.
func sftpMachine(t *testing.T, home string) *sshmachine.Machine {
	t.Helper()
	sshmachine.KnownHostsFile = filepath.Join(t.TempDir(), "known_hosts")
	t.Cleanup(func() { sshmachine.KnownHostsFile = "" })
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	serve := func(conn net.Conn) {
		defer conn.Close()
		_, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for offered := range channels {
			channel, requests, err := offered.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer channel.Close()
				for request := range requests {
					if request.WantReply {
						request.Reply(request.Type == "subsystem", nil)
					}
					if request.Type != "subsystem" {
						continue
					}
					files := linkedFiles{home}
					_ = sftp.NewRequestServer(channel, sftp.Handlers{FileGet: files, FileList: files}, sftp.WithStartDirectory(home)).Serve()
					return
				}
			}()
		}
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	address := listener.Addr().(*net.TCPAddr)
	machine := sshmachine.New(sshmachine.Settings{ID: "m", Host: "127.0.0.1", Port: address.Port, User: "ana", Auth: "password"}, sshmachine.Secrets{Password: "x"}, func(context.Context, string, string, string, string) bool { return true })
	t.Cleanup(machine.Close)
	return machine
}

// A project reached through a link (/var/www/shop, or /tmp on macOS) gives
// its files by their place in it, not by where they really are.
func TestMachineProjectBehindALink(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(home, "really", "shop"), filepath.Join(home, "shop")
	if err := os.MkdirAll(filepath.Join(real, "site"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "site", "index.html"), []byte("page"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	source := (&desktopUI{}).machineFiles(sftpMachine(t, home), filepath.ToSlash(link))
	entries, err := source.list(t.Context(), "site")
	if err != nil || len(entries) != 1 || entries[0].Path != "site/index.html" {
		t.Fatalf("listed %+v, %v", entries, err)
	}
	content, err := source.open(t.Context(), "site/index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	if data, _ := io.ReadAll(content); string(data) != "page" || content.Path != "site/index.html" {
		t.Errorf("%q at %q", data, content.Path)
	}
	if scope := source.scope("site/index.html"); scope != "" {
		t.Errorf("the page of a project of its own reads %q only", scope)
	}
	// The home folder behind a link is still the home folder.
	alias := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, alias); err != nil {
		t.Skip(err)
	}
	source = (&desktopUI{}).machineFiles(sftpMachine(t, home), filepath.ToSlash(alias))
	if _, err := source.list(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if scope := source.scope("really/shop/index.html"); scope != "really/shop" {
		t.Errorf("a page of the home folder reads %q", scope)
	}
}
