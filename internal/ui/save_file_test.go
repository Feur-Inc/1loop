// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/remoteapi"
)

// Copy path gives the whole path on the file's own system, whichever this
// computer runs.
func TestFullPath(t *testing.T) {
	for _, c := range [][3]string{
		{"/home/me/app", "src/main.go", "/home/me/app/src/main.go"},
		{"/home/me/app/", "src/main.go", "/home/me/app/src/main.go"},
		{"/", "etc/hosts", "/etc/hosts"},
		{"/home/me/app", "/tmp/a b/é.png", "/tmp/a b/é.png"},
		{"/home/me/app", "../other/x", "/home/me/other/x"},
		{"/home/me/app", `odd\name`, `/home/me/app/odd\name`},
		{`C:\Users\me\app`, "src/main.go", `C:\Users\me\app\src\main.go`},
		{`C:\`, "a.txt", `C:\a.txt`},
		{`C:\Users\me\app`, `D:/tmp/x.png`, `D:\tmp\x.png`},
		{`\\nas\share\app`, "src/main.go", `\\nas\share\app\src\main.go`},
		{"", "src/main.go", "src/main.go"},
	} {
		if got := fullPath(c[0], c[1]); got != c[2] {
			t.Errorf("fullPath(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestFileName(t *testing.T) {
	for file, want := range map[string]string{
		"src/main.go": "main.go", "/tmp/a b.png": "a b.png", `/tmp/odd\name`: `odd\name`,
		`C:\Temp\résumé 1.txt`: "résumé 1.txt", "C:/Temp/a.txt": "a.txt", `\\nas\share\a.txt`: "a.txt",
	} {
		if got := fileName(file); got != want {
			t.Errorf("fileName(%q) = %q, want %q", file, got, want)
		}
	}
}

func TestProjectFile(t *testing.T) {
	for _, c := range [][3]string{
		{"/srv/app", "/srv/app/src/a.go", "src/a.go"},
		{"/srv/app/", "/srv/app/src/a.go", "src/a.go"},
		{"/srv/app", "/srv/apple/a.go", "/srv/apple/a.go"},
		{"/srv/app", "/srv/app/../x", "/srv/app/../x"},
		{"/srv/app", "src/a.go", "src/a.go"},
		{"/", "/etc/hosts", "etc/hosts"},
		{`C:\app`, `c:\app\src\a.go`, "src/a.go"},
		{`C:\app`, `C:/app/src/a.go`, "src/a.go"},
		{"", "/tmp/a", "/tmp/a"},
	} {
		if got := projectFile(c[0], c[1]); got != c[2] {
			t.Errorf("projectFile(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestWindowsFileName(t *testing.T) {
	for name, want := range map[string]string{"10:30?.log": "10_30_.log", "été 1.png": "été 1.png", "end. ": "end", "..": "file"} {
		if got := windowsFileName(name); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}

type brokenReader struct{ sent bool }

func (reader *brokenReader) Read(p []byte) (int, error) {
	if reader.sent {
		return 0, errors.New("connection lost")
	}
	reader.sent = true
	return copy(p, "half"), nil
}

// A copy replaces the file the user agreed to replace, whole or not at all.
func TestWriteCopy(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "été 1.txt")
	is := func(want string) {
		t.Helper()
		data, err := os.ReadFile(target)
		if err != nil || string(data) != want {
			t.Errorf("got %q (%v), want %q", data, err, want)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Errorf("left behind: %v", entries)
		}
	}
	if err := writeCopy(target, &brokenReader{}); err == nil {
		t.Error("half a file was accepted")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a failed copy left %v", entries)
	}
	if err := writeCopy(target, strings.NewReader("first, longer")); err != nil {
		t.Fatal(err)
	}
	is("first, longer")
	if err := writeCopy(target, strings.NewReader("second")); err != nil {
		t.Fatal(err)
	}
	is("second")
	if err := writeCopy(target, &brokenReader{}); err == nil {
		t.Error("half a file was accepted")
	}
	is("second")
	itself, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer itself.Close()
	if err := writeCopy(target, itself); err != nil {
		t.Fatal(err)
	}
	is("second")
	if err := writeCopy(filepath.Join(dir, "missing", "a.txt"), strings.NewReader("x")); err == nil {
		t.Error("a folder that does not exist was accepted")
	}
}

// fakeChooser stands for the desktop's Save window: a zenity that answers
// with the file the test wants, or closes. It returns what it was asked.
func fakeChooser(t *testing.T, answer string) (asked func() string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the chooser is a zenity script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + dir + "/asked'\n"
	if answer == "" {
		script += "exit 1\n"
	} else {
		script += "printf '%s\\n' '" + answer + "'\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "zenity"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+dir+"/no-bus")
	return func() string {
		data, _ := os.ReadFile(filepath.Join(dir, "asked"))
		return string(data)
	}
}

// frenchHome is a home folder whose downloads folder is ~/Téléchargements.
func frenchHome(t *testing.T) (home, downloads string) {
	t.Helper()
	home = t.TempDir()
	downloads = filepath.Join(home, "Téléchargements")
	os.MkdirAll(filepath.Join(home, ".config"), 0o755)
	os.Mkdir(downloads, 0o755)
	os.WriteFile(filepath.Join(home, ".config", "user-dirs.dirs"), []byte("XDG_DOWNLOAD_DIR=\"$HOME/Téléchargements\"\n"), 0o644)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("HOST_XDG_CONFIG_HOME", "")
	return home, downloads
}

func runFileAction(t *testing.T, browser *fileBrowser, label, file string) {
	t.Helper()
	for _, action := range browser.actions {
		if action.label == label {
			action.run(remoteapi.FileEntry{Name: filepath.Base(file), Path: file})
			return
		}
	}
	t.Fatalf("no %s button", label)
}

func noticeShown(ui *desktopUI) bool { return ui.window.Canvas().Overlays().Top() != nil }

// Download asks where, starting in the desktop's own downloads folder, and
// never makes a ~/Downloads; closing the window saves nothing. The file can
// be a temporary one, outside the project.
func TestDownloadAsksWhere(t *testing.T) {
	home, downloads := frenchHome(t)
	ui := addProjectUI(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	ui.ctx = context.Background()
	ui.cfg.MachineID = ""
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a+b é.txt"), []byte("inside"), 0o644)
	temporary := filepath.Join(t.TempDir(), "drawn.png")
	os.WriteFile(temporary, []byte("outside"), 0o644)
	panel := &toolPanel{ui: ui}
	browser := panel.filesTab(root, "").files

	closed := fakeChooser(t, "")
	runFileAction(t, browser, "Download", "a+b é.txt")
	untilDrained(t, "the Save window", func() bool { return closed() != "" })
	test.Drain()
	if asked := closed(); !strings.Contains(asked, "--save") || !strings.Contains(asked, "--filename="+filepath.Join(downloads, "a+b é.txt")) {
		t.Errorf("asked %q", asked)
	}
	if entries, _ := os.ReadDir(downloads); len(entries) != 0 || noticeShown(ui) {
		t.Errorf("closing the window saved %v", entries)
	}

	for file, want := range map[string]string{"a+b é.txt": "inside", temporary: "outside"} {
		target := filepath.Join(downloads, "chosen "+want)
		fakeChooser(t, target)
		runFileAction(t, browser, "Download", file)
		untilDrained(t, "the copy", func() bool { return noticeShown(ui) })
		ui.window.Canvas().Overlays().Remove(ui.window.Canvas().Overlays().Top())
		if data, err := os.ReadFile(target); err != nil || string(data) != want {
			t.Errorf("%s: got %q, %v", file, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "Downloads")); err == nil {
		t.Error("made a ~/Downloads")
	}
}

// A server's file goes where the user says too, and its path is the
// server's.
func TestServerDownloadAndPath(t *testing.T) {
	home, downloads := frenchHome(t)
	ui := addProjectUI(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/files/download" && r.URL.Query().Get("path") == "out/a b.txt" && r.URL.Query().Get("workspace") == "/srv/api" {
			io.WriteString(w, "from the server")
			return
		}
		w.Write([]byte("{}"))
	}))
	defer server.Close()
	client := &remoteClient{http: server.Client(), address: serverAddress{URL: server.URL, Token: "t"}, traffic: &remoteTraffic{}}
	remote := &remoteDesktop{parent: ui, client: client, ctx: context.Background()}
	target := filepath.Join(downloads, "a b.txt")
	asked := fakeChooser(t, target)
	remote.download("workspace=%2Fsrv%2Fapi&path=out%2Fa+b.txt", "a b.txt")
	untilDrained(t, "the copy", func() bool { return noticeShown(ui) })
	if data, err := os.ReadFile(target); err != nil || string(data) != "from the server" {
		t.Errorf("got %q, %v; asked %q", data, err, asked())
	}
	if _, err := os.Stat(filepath.Join(home, "Downloads")); err == nil {
		t.Error("made a ~/Downloads")
	}
}

// Copy path is the whole path, from /.
func TestCopyPathIsWhole(t *testing.T) {
	ui := addProjectUI(t)
	ui.ctx = context.Background()
	ui.cfg.MachineID = ""
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main"), 0o644)
	panel := &toolPanel{ui: ui}
	browser := panel.filesTab(root, "").files
	runFileAction(t, browser, "Copy path", "src/main.go")
	if got, want := fyne.CurrentApp().Clipboard().Content(), filepath.Join(root, "src", "main.go"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A file the model names by its full path is shown, in the project or not.
func TestCitedFile(t *testing.T) {
	ui := &desktopUI{}
	root, temporary := t.TempDir(), filepath.Join(t.TempDir(), "note.txt")
	os.Mkdir(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a"), 0o644)
	os.WriteFile(temporary, []byte("hello"), 0o644)
	for file, want := range map[string]string{filepath.Join(root, "src", "a.go"): "package a", "src/a.go": "package a", temporary: "hello"} {
		if preview, err := localPreview(root, ui.citedFile(root, file)); err != nil || preview.Text != want {
			t.Errorf("%s: %q, %v", file, preview.Text, err)
		}
	}
	if runtime.GOOS != "windows" {
		if got := ui.citedFile(root, "/src/a.go"); got != "src/a.go" {
			t.Errorf("the project's /src/a.go: %q", got)
		}
	}
	if _, err := localPreview(root, "../"+filepath.Base(filepath.Dir(temporary))+"/note.txt"); err == nil {
		t.Error("a relative path left the project")
	}
}
