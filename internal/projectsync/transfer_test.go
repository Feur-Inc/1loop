// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/testhome"
)

func TestMain(m *testing.M) {
	firstWait = 5 * time.Millisecond
	os.Exit(testhome.Run(m))
}

// memoryHost is a program that holds projects and chats, saved in a file
// each time it says so: a device can be stopped and started again.
type memoryHost struct {
	mu       sync.Mutex
	base     string
	Projects []string
	Chats    map[string]*memoryChat
	Env      map[string]map[string]string
	Sidebar  remoteapi.SidebarOrder
	accounts []agent.TravelAccount
	sessions string
	steps    int // how many times a working chat is asked before it pauses
	refuse   error
}

type memoryChat struct {
	Chat    Chat
	Running bool
	Stay
	Told []string // what its agent was told when it went on
}

func (host *memoryHost) save() error {
	data, err := json.Marshal(host)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(host.base, "..", "host.json"), data, 0600)
}

func (host *memoryHost) Find(project string) (string, error) {
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, folder := range host.Projects {
		if folder == project || filepath.Base(folder) == project {
			return folder, nil
		}
	}
	return "", os.ErrNotExist
}

func (host *memoryHost) Scratch(string) bool { return false }
func (host *memoryHost) Ready() error        { return nil }

func (host *memoryHost) Place(name string, _ bool) (string, error) {
	for i := 1; ; i++ {
		folder := filepath.Join(host.base, name)
		if i > 1 {
			folder += fmt.Sprint(" ", i)
		}
		if Vacant(folder) {
			return folder, nil
		}
	}
}

func (host *memoryHost) Register(folder string, _ []Worktree, settings Settings) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	if !slices.Contains(host.Projects, folder) {
		host.Projects = append(host.Projects, folder)
	}
	if settings.Env != nil {
		host.Env = map[string]map[string]string{folder: settings.Env}
	}
	settings.PlaceIn(&host.Sidebar, folder)
	return host.save()
}

func (host *memoryHost) SettingsOf(folder string, chats []string) Settings {
	settings := PlacesOf(host.Sidebar.Rank, folder, chats)
	settings.Env = host.Env[folder]
	return settings
}

func (host *memoryHost) Passengers(folders, ids []string) []Passenger {
	host.mu.Lock()
	defer host.mu.Unlock()
	var list []Passenger
	for _, id := range slices.Sorted(maps.Keys(host.Chats)) {
		chat := host.Chats[id]
		if slices.Contains(ids, id) || slices.Contains(folders, chat.Chat.Config.Workspace) {
			list = append(list, Passenger{Chat: chat.Chat, Running: chat.Running, Stay: Stay{chat.Away.Copy(), chat.Twin.Copy()}})
		}
	}
	return list
}

func (host *memoryHost) Pause(transfer, device string, ids []string, how string) (busy []string, err error) {
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, id := range ids {
		chat := host.Chats[id]
		if chat.Away == nil {
			chat.Away = &Away{Transfer: transfer, Device: device, State: Leaving, Working: chat.Running}
		}
		if chat.Running {
			if host.steps--; host.steps > 0 && how != PauseNow {
				busy = append(busy, chat.Chat.Title)
				continue
			}
			chat.Running, chat.Away.Cut = false, how == PauseNow
			chat.Chat.History = append(chat.Chat.History, agent.Message{Role: "assistant", Content: "the last step"})
		}
	}
	return busy, host.save()
}

func (host *memoryHost) Mark(state map[string]Stay) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.refuse != nil {
		return host.refuse
	}
	for id, stay := range state {
		if host.Chats[id] != nil {
			host.Chats[id].Stay = stay
		}
	}
	return host.save()
}

func (host *memoryHost) Resume(id string, message func(Away) agent.Message) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	chat := host.Chats[id]
	if chat == nil || chat.Away == nil {
		return nil
	}
	if chat.Away.Working {
		chat.Running = true
		chat.Told = append(chat.Told, message(*chat.Away).Content)
	}
	chat.Away = nil
	return host.save()
}

func (host *memoryHost) Arrive(chats []Arrival) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, chat := range chats {
		chat.Chat.Config.Workspace = chat.Folder
		if chat.Session != nil {
			chat.Chat.Config.Session, chat.Chat.Config.SessionMark = chat.Session.ID, chat.Session.Mark
		}
		host.Chats[chat.ID] = &memoryChat{Chat: chat.Chat, Stay: Stay{Away: chat.Away}}
	}
	return host.save()
}

func (host *memoryHost) Forget(folder string, _ []Worktree, ids []string) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, id := range ids {
		delete(host.Chats, id)
	}
	host.Projects = slices.DeleteFunc(host.Projects, func(known string) bool { return known == folder })
	return host.save()
}

func (host *memoryHost) Removable(string) error { return nil }

func (host *memoryHost) SessionFolder(session *agent.TravelSession, workspace string) string {
	if host.sessions == "" || session == nil {
		return ""
	}
	return filepath.Join(host.sessions, filepath.Base(workspace))
}

func (host *memoryHost) Accounts() []agent.TravelAccount { return host.accounts }

// device is a computer of a test.
type device struct {
	*Local
	host *memoryHost
	dir  string
}

func newDevice(t *testing.T, name string) *device {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	made := &device{dir: dir, host: &memoryHost{base: filepath.Join(dir, "projects"), Chats: map[string]*memoryChat{}}}
	if err := os.MkdirAll(made.host.base, 0755); err != nil {
		t.Fatal(err)
	}
	made.boot(name)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	return made
}

func (d *device) boot(name string) {
	d.Local = &Local{Identity: name, Device: name, Host: d.host, Transfers: &Transfers{Path: filepath.Join(d.dir, "transfers.json")}, Bases: &BaseStore{Path: filepath.Join(d.dir, "bases.json")}}
}

// restart stops the device, its agents with it, and starts it again from
// its disk.
func (d *device) restart(t *testing.T) {
	t.Helper()
	fresh := &memoryHost{base: d.host.base, sessions: d.host.sessions, accounts: d.host.accounts}
	if data, err := os.ReadFile(filepath.Join(d.dir, "host.json")); err == nil {
		if err := json.Unmarshal(data, fresh); err != nil {
			t.Fatal(err)
		}
	}
	d.host = fresh
	d.boot(d.Identity)
}

func (d *device) project(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	root := filepath.Join(d.host.base, name)
	fill(t, root, files)
	d.host.Projects = append(d.host.Projects, root)
	return root
}

func (d *device) chat(id, title, workspace string, running bool) *memoryChat {
	chat := &memoryChat{Running: running, Chat: Chat{ID: id, Title: title, Config: agent.Config{Provider: "openai", Model: "m", Workspace: workspace},
		History: []agent.Message{{Role: "user", Content: "hello " + title}}, Items: []agent.ChatItem{{Kind: "user", Text: "hello " + title}}}}
	d.host.Chats[id] = chat
	d.host.save()
	return chat
}

func fill(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func content(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func git(t *testing.T, folder string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", folder, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// send is a transfer from one device to another, led by the source.
func send(from, to *device, project string, chats []string, keep bool) *Transfer {
	return &Transfer{Local: from.Local, Name: from.Identity, PeerName: to.Identity, Push: true, Project: project, Chats: chats, Keep: keep, Title: "test", remote: to.Local}
}

func run(t *testing.T, transfer *Transfer) {
	t.Helper()
	if err := transfer.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state := transfer.Progress(); state.Phase != PhaseDone {
		t.Fatalf("not done: %+v", state)
	}
	if n := len(transfer.Local.Transfers.errands); n != 0 {
		t.Fatalf("%d errands left", n)
	}
}

func TestTransferAWorkingChatAndBack(t *testing.T) {
	a, b := newDevice(t, "Desktop"), newDevice(t, "Server")
	root := a.project(t, "game", map[string]string{"main.go": "package main", "src/a.txt": "a", ".env": "SECRET=1", "node_modules/x/i.js": "x"})
	a.chat("chat-1", "Fix", root, true)
	a.chat("chat-2", "Idle", root, false)
	a.host.steps = 3

	run(t, send(a, b, root, []string{"chat-1"}, true))
	there := filepath.Join(b.host.base, "game")
	if content(t, there, "main.go") != "package main" || content(t, there, "src/a.txt") != "a" {
		t.Fatal("files did not arrive")
	}
	if exists(filepath.Join(there, ".env")) || exists(filepath.Join(there, "node_modules")) || exists(filepath.Join(there, transferFolder)) {
		t.Fatal("something came that should not have")
	}
	moved := b.host.Chats["chat-1"]
	if moved == nil || !moved.Running || moved.Away != nil || len(moved.Told) != 1 || !strings.Contains(moved.Told[0], "Desktop") {
		t.Fatalf("the agent does not go on: %+v", moved)
	}
	if last := moved.Chat.History[len(moved.Chat.History)-1].Content; last != "the last step" {
		t.Fatalf("it lost its last step: %q", last)
	}
	if chat := a.host.Chats["chat-1"]; chat.Away != nil || chat.Twin == nil || chat.Twin.Device != "Server" || chat.Twin.Folder != there || chat.Running {
		t.Fatalf("it still works on the source: %+v", chat)
	}
	if b.host.Chats["chat-2"] != nil || a.host.Chats["chat-2"].Away != nil {
		t.Fatal("the other chat moved")
	}

	// It works there, then comes back to where it was.
	fill(t, there, map[string]string{"main.go": "package main // done", "new.txt": "n"})
	os.RemoveAll(filepath.Join(there, "src"))
	moved.Running = false
	moved.Chat.History = append(moved.Chat.History, agent.Message{Role: "assistant", Content: "finished"})
	run(t, &Transfer{Local: a.Local, Name: "Desktop", PeerName: "Server", Project: there, Chats: []string{"chat-1"}, Keep: true, remote: b.Local})
	if content(t, root, "main.go") != "package main // done" || content(t, root, "new.txt") != "n" || exists(filepath.Join(root, "src")) {
		out, _ := exec.Command("find", a.host.base).CombinedOutput()
		t.Fatalf("the work did not come back: %s\n%s", out, content(t, root, "main.go"))
	}
	if content(t, root, ".env") != "SECRET=1" {
		t.Fatal("what does not travel was lost")
	}
	back := a.host.Chats["chat-1"]
	if back.Away != nil || back.Running || back.Chat.History[len(back.Chat.History)-1].Content != "finished" || len(a.host.Chats) != 2 {
		t.Fatalf("the chat did not come back: %+v", back)
	}
}

func TestTransferAProjectForGood(t *testing.T) {
	a, b := newDevice(t, "Laptop"), newDevice(t, "Server")
	large := strings.Repeat("0123456789abcdef", (2*chunk+5000)/16)
	root := a.project(t, "site", map[string]string{"index.html": "hi", ".gitignore": "secret.txt\nout\n", "secret.txt": "s", "out/big.bin": large, "copy.bin": large, "node_modules/x": "x"})
	git(t, root, "init")
	git(t, root, "add", ".gitignore", "index.html")
	git(t, root, "commit", "-m", "one")
	outside := filepath.Join(a.dir, "elsewhere", "feature")
	git(t, root, "worktree", "add", "-b", "feature", outside)
	fill(t, outside, map[string]string{"feature.txt": "f"})
	if err := os.MkdirAll(filepath.Join(root, "empty", "deep"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("index.html", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(root, "index.html"), 0755)
	at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(filepath.Join(root, "index.html"), at, at)
	a.host.Env = map[string]map[string]string{root: {"KEY": "v"}}
	a.chat("chat-1", "One", root, true)
	a.chat("chat-2", "Two", outside, false)
	elsewhere := a.project(t, "other", map[string]string{"stay": "1"})
	a.chat("chat-3", "Three", elsewhere, false)

	transfer := send(a, b, root, nil, false)
	preview, err := transfer.Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !preview.New || len(preview.Chats) != 2 || len(preview.Working) != 1 || preview.Left["node_modules"] != 1 || preview.Problem != "" {
		t.Fatalf("preview: %+v", preview)
	}
	if exists(preview.Folder) {
		t.Fatal("a preview wrote on the target")
	}
	run(t, transfer)

	there := filepath.Join(b.host.base, "site")
	for name, want := range map[string]string{"index.html": "hi", "secret.txt": "s", "out/big.bin": large, "copy.bin": large, ".worktrees/feature/feature.txt": "f"} {
		if content(t, there, name) != want {
			t.Fatalf("%s is not what was sent", name)
		}
	}
	if link, _ := os.Readlink(filepath.Join(there, "link")); link != "index.html" {
		t.Fatalf("link: %q", link)
	}
	info, _ := os.Stat(filepath.Join(there, "index.html"))
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0755 || !info.ModTime().Equal(at) {
		t.Fatalf("mode or date: %v %v", info.Mode(), info.ModTime())
	}
	if info, err := os.Stat(filepath.Join(there, "empty", "deep")); err != nil || !info.IsDir() {
		t.Fatal("the empty folder is missing")
	}
	changed := "M index.html\n?? copy.bin\n?? link" // its mode, since the commit
	if runtime.GOOS == "windows" {
		changed = "?? copy.bin\n?? link"
	}
	if status := git(t, there, "status", "--porcelain"); status != changed {
		t.Fatalf("git sees changes: %q", status)
	}
	if status := git(t, filepath.Join(there, ".worktrees", "feature"), "status", "--porcelain", "--branch"); status != "## feature\n?? feature.txt" {
		t.Fatalf("the worktree: %q", status)
	}
	if b.host.Env[there]["KEY"] != "v" || !b.host.Chats["chat-1"].Running || b.host.Chats["chat-2"].Chat.Config.Workspace != filepath.Join(there, ".worktrees", "feature") {
		t.Fatalf("settings or chats: %+v", b.host)
	}
	if exists(root) || exists(outside) || len(a.host.Chats) != 1 || !slices.Equal(a.host.Projects, []string{elsewhere}) {
		t.Fatalf("the source was not freed: %v %v", a.host.Projects, a.host.Chats)
	}
	if left, _ := filepath.Glob(filepath.Join(a.host.base, ".1loop-removed*")); len(left) > 0 {
		t.Fatal(left)
	}
	if exists(filepath.Join(elsewhere, "stay")) == false {
		t.Fatal("another project was touched")
	}
}

func TestTransferKeepsWhatDidNotLeave(t *testing.T) {
	a, b := newDevice(t, "Laptop"), newDevice(t, "Server")
	root := a.project(t, "p", map[string]string{"a": "1", "b": "2"})
	a.chat("chat-1", "One", root, false)
	late := &lateWriter{End: b.Local, change: func() { fill(t, root, map[string]string{"a": "changed at the last moment"}) }}
	transfer := send(a, b, root, nil, false)
	transfer.remote = late
	run(t, transfer)
	if content(t, root, "a") != "changed at the last moment" {
		t.Fatal("a change was lost")
	}
	if report := transfer.Progress().Report; !strings.Contains(report, "stays on Laptop") {
		t.Fatalf("report: %s", report)
	}
	if !b.host.Chats["chat-1"].Running && b.host.Chats["chat-1"].Away != nil {
		t.Fatal("the chat did not arrive")
	}
	// What stays is a copy that can be used, as if it had been asked for.
	if chat := a.host.Chats["chat-1"]; chat.Away != nil || chat.Twin == nil || chat.Twin.Device != "Server" {
		t.Fatalf("the copy that stays: %+v", chat.Stay)
	}
}

// lateWriter changes the project once the target checked it.
type lateWriter struct {
	End
	change func()
}

func (late *lateWriter) Verify(ctx context.Context, id string, expected map[string]string) ([]string, error) {
	defer late.change()
	return late.End.Verify(ctx, id, expected)
}

// flaky loses an answer, or a request, now and then.
type flaky struct {
	End
	mu     sync.Mutex
	calls  int
	every  int
	before bool // the request is lost, not the answer
	dead   map[string]bool
	seen   map[string]int
}

var errNetwork = errors.Join(errCut, errors.New("test"))

func (f *flaky) lost(step string, do func() error) error {
	f.mu.Lock()
	f.calls++
	if f.seen == nil {
		f.seen = map[string]int{}
	}
	f.seen[step]++
	fail := f.every > 0 && f.calls%f.every == 0 || f.dead[step]
	f.mu.Unlock()
	if fail && f.before {
		return errNetwork
	}
	err := do()
	if fail {
		return errNetwork
	}
	return err
}

func (f *flaky) Open(ctx context.Context, opening Opening) (out Opened, err error) {
	err = f.lost("open", func() (err error) { out, err = f.End.Open(ctx, opening); return })
	return
}
func (f *flaky) Fetch(ctx context.Context, id string, wants []Want, w io.Writer) error {
	return f.lost("fetch", func() error { return f.End.Fetch(ctx, id, wants, w) })
}
func (f *flaky) Hold(ctx context.Context, id string, now bool) (busy []string, err error) {
	err = f.lost("hold", func() (err error) { busy, err = f.End.Hold(ctx, id, now); return })
	return
}
func (f *flaky) Pack(ctx context.Context, id string, accounts []agent.TravelAccount, there map[string]ChatState) (out Packed, err error) {
	err = f.lost("pack", func() (err error) { out, err = f.End.Pack(ctx, id, accounts, there); return })
	return
}
func (f *flaky) Release(ctx context.Context, id string, placed Placed, base Base) error {
	return f.lost("release", func() error { return f.End.Release(ctx, id, placed, base) })
}
func (f *flaky) Return(ctx context.Context, id, problem string) error {
	return f.lost("return", func() error { return f.End.Return(ctx, id, problem) })
}
func (f *flaky) Erase(ctx context.Context, id string) (out Erased, err error) {
	err = f.lost("erase", func() (err error) { out, err = f.End.Erase(ctx, id); return })
	return
}
func (f *flaky) Put(ctx context.Context, id string, r io.Reader) (out []string, err error) {
	err = f.lost("put", func() (err error) { out, err = f.End.Put(ctx, id, r); return })
	return
}
func (f *flaky) Commit(ctx context.Context, id string, order Order) (out Placed, err error) {
	err = f.lost("commit", func() (err error) { out, err = f.End.Commit(ctx, id, order); return })
	return
}
func (f *flaky) Verify(ctx context.Context, id string, expected map[string]string) (out []string, err error) {
	err = f.lost("verify", func() (err error) { out, err = f.End.Verify(ctx, id, expected); return })
	return
}
func (f *flaky) Start(ctx context.Context, id string) error {
	return f.lost("start", func() error { return f.End.Start(ctx, id) })
}
func (f *flaky) Drop(ctx context.Context, id string, forget bool) error {
	return f.lost("drop", func() error { return f.End.Drop(ctx, id, forget) })
}

func TestTransferThroughABadNetwork(t *testing.T) {
	for _, before := range []bool{false, true} {
		for _, push := range []bool{true, false} {
			t.Run(fmt.Sprint(before, push), func(t *testing.T) {
				a, b := newDevice(t, "A"), newDevice(t, "B")
				files := map[string]string{}
				for i := range 40 {
					files[fmt.Sprintf("d%d/f%d", i%7, i)] = strings.Repeat(fmt.Sprint(i), 100)
				}
				root := a.project(t, "p", files)
				a.chat("chat-1", "One", root, true)
				var transfer *Transfer
				if push {
					transfer = send(a, b, root, nil, false)
					transfer.remote = &flaky{End: b.Local, every: 2, before: before}
				} else {
					transfer = &Transfer{Local: b.Local, Name: "B", PeerName: "A", Project: root, remote: &flaky{End: a.Local, every: 2, before: before}}
				}
				run(t, transfer)
				there := filepath.Join(b.host.base, "p")
				for name, want := range files {
					if content(t, there, name) != want {
						t.Fatal(name)
					}
				}
				if chat := b.host.Chats["chat-1"]; !chat.Running || len(chat.Told) != 1 {
					t.Fatalf("it was started %d times", len(chat.Told))
				}
				if exists(root) {
					t.Fatal("not freed")
				}
			})
		}
	}
}

// A device that stops answering at each step: the work is on one device,
// never on both nor on none.
func TestTransferCutAtEachStep(t *testing.T) {
	defer func(was time.Duration) { patience = was }(patience)
	patience = 200 * time.Millisecond
	for _, push := range []bool{true, false} {
		steps := []string{"put", "commit", "verify", "start"}
		if !push {
			steps = []string{"fetch", "hold", "pack", "release", "erase"}
		}
		for _, step := range steps {
			for _, before := range []bool{true, false} {
				t.Run(fmt.Sprint(push, step, before), func(t *testing.T) {
					a, b := newDevice(t, "A"), newDevice(t, "B")
					root := a.project(t, "p", map[string]string{"f": "1"})
					a.chat("chat-1", "One", root, true)
					cut := &flaky{before: before, dead: map[string]bool{step: true}}
					lead, transfer := a, send(a, b, root, nil, false)
					if push {
						cut.End = b.Local
					} else {
						lead, cut.End = b, a.Local
						transfer = &Transfer{Local: b.Local, Name: "B", PeerName: "A", Project: root}
					}
					transfer.remote = cut
					ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
					defer cancel()
					err := transfer.Run(ctx)

					working := func() (here, there bool) {
						if chat := a.host.Chats["chat-1"]; chat != nil {
							here = chat.Running
						}
						if chat := b.host.Chats["chat-1"]; chat != nil {
							there = chat.Running
						}
						return
					}
					here, there := working()
					if here && there {
						t.Fatal("the agent works on both devices")
					}
					if err != nil && !here && len(lead.Transfers.errands) == 0 {
						t.Fatal("given up, but the agent does not work")
					}
					// The network is back, and the leading device was restarted.
					cancel()
					transfer.after.Wait()
					cut.dead = nil
					lead.restart(t)
					if push {
						if lead.host.Chats["chat-1"] != nil {
							lead.host.Chats["chat-1"].Running = false
						}
					}
					tasks := map[string]*errand{}
					lead.Local.recover()
					lead.Transfers.mu.Lock()
					maps.Copy(tasks, lead.Transfers.errands)
					lead.Transfers.mu.Unlock()
					for _, task := range tasks {
						again := &Transfer{Local: lead.Local, Name: transfer.Name, PeerName: transfer.PeerName, Push: push, Keep: false, id: task.ID, remote: cut}
						if err := again.finish(t.Context(), task, 5*time.Second); err != nil && !errors.Is(err, ErrReturned) {
							t.Fatal(err)
						}
					}
					if chat := b.host.Chats["chat-1"]; chat != nil {
						if chat.Away != nil {
							t.Fatalf("asleep on the target: %+v", chat.Away)
						}
						if a.host.Chats["chat-1"] != nil || exists(root) {
							t.Fatal("on both devices")
						}
					} else if a.host.Chats["chat-1"] == nil || a.host.Chats["chat-1"].Away != nil || content(t, root, "f") != "1" {
						t.Fatal("on neither device")
					}
					if len(lead.Transfers.errands) != 0 {
						t.Fatal("something is left to do")
					}
				})
			}
		}
	}
}

func TestTransferSurvivesAStopWhilePlacing(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"one": "new", "two": "new", "gone/x": "x"})
	there := b.project(t, "p", map[string]string{"one": "new", "two": "old", "gone/x": "x", "mine": "m"})
	run(t, send(a, b, root, []string{}, true)) // they now share a base
	fill(t, root, map[string]string{"one": "newer", "two": "newer", "three": "3"})
	os.RemoveAll(filepath.Join(root, "gone"))
	a.chat("chat-1", "One", root, false)

	transfer := send(a, b, root, []string{"chat-1"}, true)
	cut := &stopper{End: b.Local, device: b, t: t}
	transfer.remote = cut
	run(t, transfer)
	if !cut.stopped {
		t.Fatal("it was not stopped")
	}
	for name, want := range map[string]string{"one": "newer", "two": "newer", "three": "3", "mine": "m"} {
		if content(t, there, name) != want {
			t.Fatal(name)
		}
	}
	if exists(filepath.Join(there, "gone")) || exists(filepath.Join(there, transferFolder)) || b.host.Chats["chat-1"] == nil {
		t.Fatal("not finished")
	}
}

// stopper stops the target in the middle of its renames.
type stopper struct {
	End
	device  *device
	t       *testing.T
	stopped bool
}

func (s *stopper) Commit(ctx context.Context, id string, order Order) (Placed, error) {
	if s.stopped {
		return s.End.Commit(ctx, id, order)
	}
	s.stopped = true
	kept, err := s.device.Transfers.get(id)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.device.prepare(ctx, kept, order); err != nil {
		return Placed{}, err
	}
	s.device.Transfers.change(kept, func() { kept.State = statePlacing })
	// Two of the renames were made.
	full := filepath.Join(kept.Root, order.Files[0].Name)
	os.MkdirAll(filepath.Join(kept.bench(), "old"), 0700)
	os.Rename(full, filepath.Join(kept.bench(), "old", order.Files[0].Name))
	os.Rename(filepath.Join(kept.bench(), "ready", "0"), full)
	s.device.restart(s.t)
	s.device.Local.recover()
	s.End = s.device.Local
	return Placed{}, errNetwork
}

// A script that went through Windows, where files have no modes, still runs.
func TestTransferModesThroughWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs modes on one side")
	}
	a, b := newDevice(t, "Linux"), newDevice(t, "Windows")
	b.modeless = true
	root := a.project(t, "p", map[string]string{"run.sh": "#!/bin/sh", "notes": "1"})
	os.Chmod(filepath.Join(root, "run.sh"), 0755)
	mode := func(name string) fs.FileMode {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	there := filepath.Join(b.host.base, "p")
	for _, keep := range []bool{false, true, true} {
		run(t, send(a, b, root, nil, keep))
		for _, name := range []string{"run.sh", "notes"} { // a system without modes says anything
			os.Chmod(filepath.Join(there, name), 0666)
		}
		fill(t, there, map[string]string{"run.sh": "#!/bin/sh\n# changed " + strconv.FormatBool(exists(root)), "new": "n"})
		run(t, send(b, a, there, nil, true))
		if mode("run.sh") != 0755 || mode("notes") != 0644 || mode("new") != 0644 {
			t.Fatalf("modes: %v %v %v", mode("run.sh"), mode("notes"), mode("new"))
		}
	}
}

func TestTransferUndoesWhatAFileRefuses(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs folder permissions")
	}
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"a": "1", "locked/z": "1"})
	there := b.project(t, "p", map[string]string{})
	run(t, send(a, b, root, []string{}, true))
	fill(t, root, map[string]string{"a": "2", "locked/z": "2"})
	a.chat("chat-1", "One", root, true)
	os.Chmod(filepath.Join(there, "locked"), 0555)
	defer os.Chmod(filepath.Join(there, "locked"), 0755)
	err := send(a, b, root, []string{"chat-1"}, true).Run(t.Context())
	if err == nil {
		t.Fatal("it should fail")
	}
	if content(t, there, "a") != "1" || content(t, there, "locked/z") != "1" || b.host.Chats["chat-1"] != nil {
		t.Fatalf("the target was left half way (%v)", err)
	}
	if chat := a.host.Chats["chat-1"]; !chat.Running || chat.Away != nil || !strings.Contains(chat.Told[0], "not transferred") {
		t.Fatalf("the agent does not go on: %+v", chat)
	}
}

// What goes replaces what is there, whoever changed it; what was there is in
// the trash, and only files the source never had stay.
func TestTransferOverwrites(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"both": "1", "file": "1", "folder/x": "1", "there": "1", "gone": "1", "dropped": "1"})
	chat := a.chat("chat-1", "One", root, false)
	run(t, send(a, b, root, []string{"chat-1"}, true))
	there := filepath.Join(b.host.base, "p")
	a.host.Chats["chat-1"].Away = nil // "continue here"
	chat.Chat.History = append(chat.Chat.History, agent.Message{Role: "user", Content: "here"})
	b.host.Chats["chat-1"].Chat.History = append(b.host.Chats["chat-1"].Chat.History, agent.Message{Role: "user", Content: "there"})
	b.host.Chats["chat-1"].Chat.Items = append(b.host.Chats["chat-1"].Chat.Items, agent.ChatItem{Kind: "user", Text: "there"})
	fill(t, root, map[string]string{"both": "from a"})
	fill(t, there, map[string]string{"both": "from b", "folder/mine": "m", "newdir": "a file", "there": "from b", "dropped": "from b", "only there": "1"})
	os.Remove(filepath.Join(there, "gone"))
	os.Remove(filepath.Join(root, "dropped"))
	os.Remove(filepath.Join(root, "file"))
	os.RemoveAll(filepath.Join(root, "folder"))
	fill(t, root, map[string]string{"file/now": "a folder", "folder": "a file", "newdir/x": "x"})

	transfer := send(a, b, root, []string{"chat-1"}, true)
	preview, err := transfer.Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Join(preview.Lines("B", true), "\n"); !strings.Contains(lines, "Used since the last transfer on B: the chat “One” and 3 files.") {
		t.Fatalf("it does not say what is replaced: %s", lines)
	}
	run(t, transfer)
	if content(t, there, "there") != "1" || content(t, there, "gone") != "1" || exists(filepath.Join(there, "dropped")) || content(t, there, "only there") != "1" {
		t.Fatal("what only the target changed is not as on the source")
	}
	if content(t, there, "both") != "from a" || content(t, there, "file", "now") != "a folder" || content(t, there, "folder") != "a file" || content(t, there, "newdir", "x") != "x" {
		t.Fatal("the source's versions are not there")
	}
	kept := 0
	filepath.WalkDir(there, func(path string, entry os.DirEntry, _ error) error {
		if strings.Contains(entry.Name(), "before copy from A") {
			kept++
		}
		return nil
	})
	if kept != 0 {
		t.Fatalf("%d versions are still in the project", kept)
	}
	if len(b.host.Chats) != 1 || b.host.Chats["chat-1"].Chat.History[1].Content != "here" {
		t.Fatalf("chats: %+v", b.host.Chats)
	}
	trash := map[string]string{}
	filepath.WalkDir(TrashDir(), func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			name, _ := filepath.Rel(TrashDir(), path)
			_, name, _ = strings.Cut(filepath.ToSlash(name), "/p/")
			trash[name] = content(t, path)
		}
		return nil
	})
	for name, want := range map[string]string{"both": "from b", "there": "from b", "dropped": "from b", "newdir": "a file", "folder (folder)/mine": "m"} {
		if trash[name] != want {
			t.Errorf("%s is not in the trash: %v", name, trash)
		}
	}
	if chat, err := readWhole(strings.NewReader(trash["1loop chats/chat-1.json"])); err != nil || chat.History[1].Content != "there" {
		t.Errorf("the chat that was there is not in the trash: %v", err)
	}

	// A second time, nothing changed there: nothing to say.
	a.host.Chats["chat-1"].Away = nil
	if preview, err = send(a, b, root, nil, true).Preview(t.Context()); err != nil || preview.Replaced+len(preview.ReplacedChats)+preview.Files > 0 {
		t.Fatalf("%+v %v", preview, err)
	}
}

// Commits that only the target has keep a branch, under another name.
func TestTransferOverwritesABranch(t *testing.T) {
	for _, packed := range []bool{false, true} {
		a, b := newDevice(t, "A"), newDevice(t, "B")
		root := a.project(t, "p", map[string]string{"f": "1"})
		git(t, root, "init")
		git(t, root, "add", ".")
		git(t, root, "commit", "-m", "one")
		if packed {
			git(t, root, "pack-refs", "--all")
		}
		run(t, send(a, b, root, nil, true))
		there, was := filepath.Join(b.host.base, "p"), git(t, root, "rev-parse", "HEAD")
		git(t, there, "commit", "--allow-empty", "-m", "only there")
		theirs := git(t, there, "rev-parse", "HEAD")
		run(t, send(a, b, root, nil, true))
		if now := git(t, there, "rev-parse", "main"); now != was {
			t.Fatalf("packed %v: main is %s there, not the source's", packed, now)
		}
		if branches := git(t, there, "branch", "--contains", theirs); !strings.Contains(branches, "main-before-copy-from-a") {
			t.Fatalf("packed %v: the commit is lost: %q", packed, branches)
		}
	}
}

// What nobody changed there is not said to be replaced, even once the target
// stored it in its own way.
func TestTransferAgainUnchangedThere(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	a.chat("chat-1", "One", root, false)
	run(t, send(a, b, root, []string{"chat-1"}, true))
	a.host.Chats["chat-1"].Away = nil // "continue here"
	b.host.Chats["chat-1"].Chat.Todo = &agent.TodoState{}
	if err := json.Unmarshal([]byte("[]"), b.host.Chats["chat-1"].Chat.Todo); err != nil {
		t.Fatal(err)
	}
	preview, err := send(a, b, root, []string{"chat-1"}, true).Preview(t.Context())
	if err != nil || len(preview.ReplacedChats) != 0 || preview.Replaced != 0 {
		t.Fatalf("it says it replaces %v and %d files: %v", preview.ReplacedChats, preview.Replaced, err)
	}
}

// A chat at work on the target is stopped before it is replaced, and goes on
// when nothing comes.
func TestTransferStopsWhatItReplaces(t *testing.T) {
	for _, fails := range []bool{false, true} {
		a, b := newDevice(t, "A"), newDevice(t, "B")
		root := a.project(t, "p", map[string]string{"f": "1"})
		a.chat("chat-1", "One", root, false)
		run(t, send(a, b, root, []string{"chat-1"}, true))
		a.host.Chats["chat-1"].Away = nil
		b.host.Chats["chat-1"].Running = true
		transfer := send(a, b, root, []string{"chat-1"}, true)
		if preview, err := transfer.Preview(t.Context()); err != nil || !slices.Equal(preview.Stopped, []string{"One"}) {
			t.Fatalf("%+v %v", preview, err)
		}
		if !fails {
			run(t, transfer)
			if chat := b.host.Chats["chat-1"]; chat.Running || len(chat.Chat.History) != 1 {
				t.Fatalf("not replaced: %+v", chat)
			}
			continue
		}
		a.host.refuse = errors.New("the disk is full") // the source cannot let it go
		transfer.remote = &beforeCommit{b.Local, func() {
			os.RemoveAll(filepath.Join(b.host.base, "p"))
			os.WriteFile(filepath.Join(b.host.base, "p"), nil, 0600)
		}}
		if transfer.Run(t.Context()) == nil {
			t.Fatal("it went")
		}
		if chat := b.host.Chats["chat-1"]; !chat.Running || chat.Away != nil {
			t.Fatalf("it does not go on there: %+v", chat)
		}
	}
}

func TestTransferCancelAndHurry(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"a": "1"})
	a.chat("chat-1", "One", root, true)
	a.host.steps = 1 << 30
	transfer := send(a, b, root, nil, false)
	done := make(chan error, 1)
	go func() { done <- transfer.Run(t.Context()) }()
	waitFor(t, func() bool { return slices.Equal(transfer.Progress().Waiting, []string{"One"}) })
	transfer.Cancel()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatal(err)
	}
	if chat := a.host.Chats["chat-1"]; !chat.Running || chat.Away != nil || content(t, root, "a") != "1" {
		t.Fatal("the agent does not go on")
	}
	if len(b.host.Chats) != 0 || len(b.host.Projects) != 0 {
		t.Fatal("something is left on the target")
	}

	transfer = send(a, b, root, nil, false)
	go func() { done <- transfer.Run(t.Context()) }()
	waitFor(t, func() bool { return len(transfer.Progress().Waiting) == 1 })
	transfer.Hurry()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if told := b.host.Chats["chat-1"].Told; len(told) != 1 || !strings.Contains(told[0], "interrupted") {
		t.Fatal(told)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it did not happen")
}

func TestTransferLeaseGivesTheWorkBack(t *testing.T) {
	defer func(was time.Duration) { leaseLimit = was }(leaseLimit)
	leaseLimit = 200 * time.Millisecond
	a := newDevice(t, "A")
	root := a.project(t, "p", map[string]string{"a": "1"})
	a.chat("chat-1", "One", root, true)
	opening := Opening{ID: "transfer-1", Leaves: true, Project: root, Device: "B", Keep: true, Remote: true, Between: "a+b"}
	if _, err := a.Open(t.Context(), opening); err != nil {
		t.Fatal(err)
	}
	if busy, err := a.Hold(t.Context(), opening.ID, false); err != nil || len(busy) > 0 {
		t.Fatal(busy, err)
	}
	waitFor(t, func() bool {
		a.host.mu.Lock()
		defer a.host.mu.Unlock()
		return a.host.Chats["chat-1"].Running
	})
	if err := a.Release(t.Context(), opening.ID, Placed{}, Base{}); !errors.Is(err, ErrReturned) {
		t.Fatalf("released after it went on here: %v", err)
	}
}

func TestTransferSession(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"a": "1"})
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	fill(t, home, map[string]string{".claude.json": `{"oauthAccount":{"accountUuid":"u","organizationUuid":"o"}}`})
	const session = "0b8c1a52-1111-2222-3333-444455556666"
	chat := a.chat("chat-1", "One", root, false)
	chat.Chat.Config.Provider, chat.Chat.Config.Session, chat.Chat.Config.SessionMark = "claudecode", session, 1
	data := filepath.Join(home, "projects", regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(root, "-"))
	fill(t, data, map[string]string{session + ".jsonl": "{}\n", session + "/subagents/a.jsonl": "{}\n"})
	b.host.sessions = t.TempDir()
	b.host.accounts = agent.TravelAccounts([]agent.Connection{{ID: "c", Provider: "claudecode", Enabled: true}})
	if len(b.host.accounts) != 1 {
		t.Fatal("no account")
	}
	run(t, send(a, b, root, []string{"chat-1"}, true))
	if content(t, b.host.sessions, "p", session+".jsonl") != "{}\n" || content(t, b.host.sessions, "p", session, "subagents", "a.jsonl") != "{}\n" {
		t.Fatal("the session did not arrive")
	}
	if cfg := b.host.Chats["chat-1"].Chat.Config; cfg.Session != session || cfg.SessionMark != 1 {
		t.Fatalf("not attached: %+v", cfg)
	}
}

// The steps between two real servers, over HTTPS.
func TestTransferOverHTTPS(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	serve := func(d *device) Peer {
		mux := http.NewServeMux()
		mux.HandleFunc(TransferRoute, func(w http.ResponseWriter, r *http.Request) { d.ServeTransfer(w, r) })
		server := httptest.NewTLSServer(mux)
		t.Cleanup(server.Close)
		sum := sha256.Sum256(server.Certificate().Raw)
		return Peer{URL: server.URL, Token: "t", Fingerprint: hex.EncodeToString(sum[:])}
	}
	files := map[string]string{"big": strings.Repeat("abcdefgh", (chunk+100)/8)}
	for i := range 600 {
		files[fmt.Sprintf("s/%d/%d.txt", i%20, i)] = fmt.Sprint("file ", i)
	}
	root := a.project(t, "p", files)
	a.chat("chat-1", "One", root, true)
	push := &Transfer{Local: a.Local, Peer: serve(b), Name: "A", PeerName: "B", Push: true, Project: root}
	run(t, push)
	there := filepath.Join(b.host.base, "p")
	for name, want := range files {
		if content(t, there, name) != want {
			t.Fatal(name)
		}
	}
	if exists(root) || a.host.Chats["chat-1"] != nil {
		t.Fatal("not freed")
	}
	b.host.Chats["chat-1"].Running = false
	run(t, &Transfer{Local: a.Local, Peer: serve(b), Name: "A", PeerName: "B", Project: there, Chats: []string{"chat-1"}, Keep: true})
	if content(t, root, "s/3/3.txt") != "file 3" || a.host.Chats["chat-1"] == nil {
		t.Fatal("it did not come back")
	}
}

func TestUnusableNames(t *testing.T) {
	files := map[string]FileState{}
	for _, name := range []string{"ok/a.txt", "a:b", "aux.c", "x/com1", "end.", "Read.md", "README.md", "readme.md", "é"} {
		files[name] = FileState{}
	}
	if got := unusable(files, "windows"); !slices.Equal(got, []string{"a:b", "aux.c", "end.", "readme.md", "x/com1"}) {
		t.Fatal(got)
	}
	if got := unusable(files, "darwin"); !slices.Equal(got, []string{"readme.md"}) {
		t.Fatal(got)
	}
	if got := unusable(files, "linux"); got != nil {
		t.Fatal(got)
	}
}

// What an order may not do on the target, whoever sent it.
func TestOrderWritesNowhereElse(t *testing.T) {
	outside := t.TempDir()
	target := func(t *testing.T) (*device, string) {
		b := newDevice(t, "B")
		_, err := b.Open(t.Context(), Opening{ID: "transfer-1", Project: "p", Device: "A", Between: "a+b", Folder: "/a/p", Scope: Scope{All: true, Worktrees: []string{"wt"}}})
		if err != nil {
			t.Fatal(err)
		}
		return b, filepath.Join(b.host.base, "p")
	}
	link := func(name string) Item { return Item{Name: name, FileState: linkState(outside)} }
	file := Item{Name: "escape/keys", FileState: FileState{Hash: folderHash, Dir: true, Mode: 0755}}
	for name, order := range map[string]Order{
		"through a link":              {Files: []Item{link("escape"), file}},
		"through a link, before it":   {Files: []Item{file, link("escape")}},
		"a worktree that is a link":   {Files: []Item{link("escape")}, Worktrees: []Worktree{{Name: "wt", Prefix: "escape"}}},
		"a worktree under a link":     {Files: []Item{link("escape")}, Worktrees: []Worktree{{Name: "wt", Prefix: "escape/in"}}},
		"a repository that is a link": {Files: []Item{link(".git")}},
		"refs that are a link":        {Files: []Item{link(".git/refs")}},
		"above the project":           {Files: []Item{{Name: "../x", FileState: file.FileState}}},
		"a worktree above it":         {Worktrees: []Worktree{{Name: "wt", Prefix: "../x"}}},
	} {
		t.Run(name, func(t *testing.T) {
			b, root := target(t)
			if _, err := b.Commit(t.Context(), "transfer-1", order); err == nil {
				t.Fatal("it was accepted")
			}
			if entries, _ := os.ReadDir(outside); len(entries) > 0 || exists(filepath.Join(root, "escape")) || exists(filepath.Join(root, ".git")) {
				t.Fatal("it wrote")
			}
		})
	}
}

// A device that stopped between two writes of the same step.
func TestTransferStoppedBetweenTwoWrites(t *testing.T) {
	t.Run("they left, but the transfer does not say so", func(t *testing.T) {
		a, b := newDevice(t, "A"), newDevice(t, "B")
		root := a.project(t, "p", map[string]string{"f": "1"})
		a.chat("chat-1", "One", root, true)
		late := &lateWriter{End: b.Local, change: func() {}}
		transfer := send(a, b, root, nil, false)
		transfer.remote = late
		late.change = func() { // the chats are marked, then the power goes
			for _, chat := range a.host.Chats {
				chat.Away.State = Gone
			}
			a.host.save()
			a.restart(t)
			a.Local.recover()
			transfer.Local = a.Local
		}
		run(t, transfer)
		if chat := b.host.Chats["chat-1"]; chat == nil || !chat.Running {
			t.Fatal("it does not go on")
		}
	})
	t.Run("given back or started, but not saved with the chats", func(t *testing.T) {
		a := newDevice(t, "A")
		root := a.project(t, "p", nil)
		for id, away := range map[string]Away{"back": {Transfer: "transfer-1", State: Leaving, Working: true}, "beside": {Transfer: "transfer-2", State: Leaving, Working: true},
			"here": {Transfer: "transfer-3", State: Arriving, Working: true}, "there": {Transfer: "transfer-2", State: Gone}} {
			a.chat(id, id, root, false).Away = &away
		}
		a.Transfers.loadLocked()
		a.Transfers.records = map[string]*record{
			"transfer-1": {Opening: Opening{ID: "transfer-1", Leaves: true}, State: stateReturned, Seats: []string{"back"}, At: time.Now()},
			"transfer-2": {Opening: Opening{ID: "transfer-2", Leaves: true}, State: stateReleased, Seats: []string{"there"}, Beside: []string{"beside"}, At: time.Now()},
			"transfer-3": {Opening: Opening{ID: "transfer-3"}, State: stateStarted, Seats: []string{"here"}, At: time.Now()},
		}
		a.Local.recover()
		for _, id := range []string{"back", "beside", "here"} {
			if chat := a.host.Chats[id]; !chat.Running || chat.Away != nil {
				t.Errorf("%s sleeps for ever: %+v", id, chat)
			}
		}
		if chat := a.host.Chats["there"]; chat.Running || chat.Away == nil {
			t.Error("it works on both devices")
		}
	})
}

// A file refuses to be replaced after a restart: what was done before it is
// taken back too, and nothing of this device is lost.
func TestTransferUndoesAfterARestart(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs folder permissions")
	}
	b := newDevice(t, "B")
	before := map[string]string{"a": "old a", "both": "mine", "gone": "bye", "was/file": "deleted there", "folder": "a file", "z/locked": "old z"}
	root := b.project(t, "p", before)
	b.chat("chat-1", "One", root, false)
	outside := filepath.Join(t.TempDir(), "outside") // a worktree that is not in the project
	fill(t, outside, map[string]string{"x": "x was a file", "y": "y too", "keep": "k"})
	fill(t, root, map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/worktrees/out/gitdir": filepath.Join(outside, ".git") + "\n"})
	opened, err := b.Open(t.Context(), Opening{ID: "transfer-1", Project: "p", Device: "A", Between: "a+b", Folder: "/a/p", Scope: Scope{Worktrees: []string{"out"}}})
	if err != nil {
		t.Fatal(err)
	}
	order := Order{Plan: Plan{Conflicts: []string{"both"}, Delete: []string{"gone", "was/file", ".worktrees/out/x"}, TargetHashes: map[string]string{}}}
	for name, state := range opened.Inventory.Files {
		order.Plan.TargetHashes[name] = state.Hash
	}
	var archive bytes.Buffer
	pieces := tar.NewWriter(&archive)
	sent := map[string][]byte{}
	for _, name := range []string{"a", "both", "gone/deep/in", "folder/in", "folder/deep/1", "folder/deep/2", "was", ".worktrees/out/x/in", ".worktrees/out/y/in", "z/locked"} {
		data := []byte("new " + name)
		sum := sha256.Sum256(data)
		item := Item{Name: name, FileState: FileState{Hash: hex.EncodeToString(sum[:]), Mode: 0644, Size: int64(len(data))}}
		order.Files = append(order.Files, item)
		sent[name] = data
		pieces.WriteHeader(&tar.Header{Name: item.Hash, Size: item.Size, Mode: 0600, Typeflag: tar.TypeReg})
		pieces.Write(data)
	}
	pieces.Close()
	if _, err := b.Put(t.Context(), "transfer-1", &archive); err != nil {
		t.Fatal(err)
	}
	kept := b.Transfers.records["transfer-1"]
	if err := b.prepare(t.Context(), kept, order); err != nil {
		t.Fatal(err)
	}
	b.Transfers.change(kept, func() { kept.State = statePlacing })
	var written journal
	json.Unmarshal([]byte(content(t, kept.bench(), "order.json")), &written)
	os.Chmod(filepath.Join(root, "z"), 0555)
	defer os.Chmod(filepath.Join(root, "z"), 0755)
	if _, err := kept.install(written); err == nil { // stopped there
		t.Fatal("the locked file was replaced")
	}
	if content(t, root, "a") != "new a" || content(t, root, "folder", "in") != "new folder/in" {
		t.Fatal("nothing was done before the cut")
	}

	fill(t, root, map[string]string{"a": "written meanwhile"})
	b.restart(t)
	if _, err := b.Commit(t.Context(), "transfer-1", order); err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("it says: %v", err)
	}
	if content(t, outside, "x") != "x was a file" || content(t, outside, "y") != "y too" {
		t.Fatal("the worktree is not as it was")
	}
	now := map[string]string{}
	filepath.WalkDir(root, func(full string, entry fs.DirEntry, _ error) error {
		if entry.Name() == transferFolder || entry.Name() == ".git" {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(root, full)
			now[rel] = content(t, full)
		}
		return nil
	})
	edited := 0
	for name, text := range now {
		if text == "written meanwhile" && name != "a" {
			delete(now, name)
			edited++
		}
	}
	if edited != 1 || !maps.Equal(now, before) {
		t.Fatalf("not as it was: %v", now)
	}

	// The file lets go: only what was written to is asked again.
	os.Chmod(filepath.Join(root, "z"), 0755)
	if _, err := b.Commit(t.Context(), "transfer-1", order); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "(a)") {
		t.Fatalf("it says: %v", err)
	}
	if _, err := storeBlob(filepath.Join(kept.blobs(), order.Files[0].Hash), order.Files[0].Hash, bytes.NewReader(sent["a"])); err != nil {
		t.Fatal(err)
	}
	placed, err := b.Commit(t.Context(), "transfer-1", order)
	if err != nil {
		t.Fatal(err)
	}
	if content(t, root, "z/locked") != "new z/locked" || content(t, root, "both") != "new both" || content(t, root, "gone/deep/in") != "new gone/deep/in" || len(placed.Conflicts) != 0 {
		t.Fatalf("placed: %+v", placed)
	}
}

// The target's chat was written to while the source's came: it is replaced too.
func TestTransferReplacesAChatWrittenMeanwhile(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	a.chat("chat-1", "One", root, false)
	run(t, send(a, b, root, []string{"chat-1"}, true))
	a.host.Chats["chat-1"].Away = nil // the user went on there
	a.host.Chats["chat-1"].Chat.History = append(a.host.Chats["chat-1"].Chat.History, agent.Message{Role: "user", Content: "more"})
	fill(t, root, map[string]string{"f": "2"})

	transfer := send(a, b, root, []string{"chat-1"}, true)
	transfer.remote = &beforeCommit{b.Local, func() {
		b.host.mu.Lock()
		defer b.host.mu.Unlock()
		b.host.Chats["chat-1"].Chat.History = append(b.host.Chats["chat-1"].Chat.History, agent.Message{Role: "user", Content: "written there"})
	}}
	run(t, transfer)
	there := b.host.Chats["chat-1"].Chat.History
	if len(b.host.Chats) != 1 || there[len(there)-1].Content != "more" {
		t.Fatalf("not replaced: %+v", b.host.Chats)
	}
}

type beforeCommit struct {
	End
	change func()
}

func (before *beforeCommit) Commit(ctx context.Context, id string, order Order) (Placed, error) {
	before.change()
	return before.End.Commit(ctx, id, order)
}

// Stopped while the source is set aside, it is looked at again before
// anything is deleted: the user may have worked there since.
func TestTransferLooksAgainBeforeItDeletes(t *testing.T) {
	defer func(was time.Duration) { patience = was }(patience)
	patience = 200 * time.Millisecond
	for _, edited := range []bool{false, true} {
		a, b := newDevice(t, "A"), newDevice(t, "B")
		root := a.project(t, "p", map[string]string{"f": "1"})
		a.chat("chat-1", "One", root, false)
		transfer := send(a, b, root, nil, false)
		transfer.remote = &flaky{End: b.Local, dead: map[string]bool{"start": true}, before: true}
		ctx, stop := context.WithCancel(t.Context())
		transfer.Run(ctx)
		stop()
		transfer.after.Wait()
		id := transfer.ID()
		if state := a.Transfers.records[id].State; state != stateReleased {
			t.Fatalf("it should have left: %s", state)
		}
		if err := os.Rename(root, filepath.Join(filepath.Dir(root), ".1loop-removed-"+id+"-0")); err != nil {
			t.Fatal(err)
		}
		if edited {
			fill(t, filepath.Join(filepath.Dir(root), ".1loop-removed-"+id+"-0"), map[string]string{"f": "2"})
		}
		a.restart(t)
		erased, err := a.Erase(t.Context(), id)
		if err != nil || edited != (erased.Kept != "") || edited != exists(filepath.Join(root, "f")) {
			t.Fatalf("edited %v: %+v %v", edited, erased, err)
		}
	}
	folder := t.TempDir()
	fill(t, folder, map[string]string{"node_modules/x": "1", "f": "1"})
	os.Chtimes(filepath.Join(folder, "f"), time.Unix(1, 0), time.Unix(1, 0))
	moment := time.Unix(2, 0)
	if name := writtenSince(folder, moment); name != "" {
		t.Fatal(name)
	}
	fill(t, folder, map[string]string{"src/g": "1"})
	if name := writtenSince(folder, moment); name != "src/g" {
		t.Fatal(name)
	}
}

// A file the target deleted since the last time goes again, and a stalled
// connection is asked again.
func TestTransferForGoodAfterADeletion(t *testing.T) {
	defer func(was time.Duration) { stall = was }(stall)
	stall = 100 * time.Millisecond
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1", "g": "1"})
	a.chat("chat-1", "One", root, false)
	run(t, send(a, b, root, []string{"chat-1"}, true))
	os.Remove(filepath.Join(b.host.base, "p", "g"))
	fill(t, root, map[string]string{"f": "2"})
	a.host.Chats["chat-1"].Away = nil

	transfer := send(a, b, root, nil, false)
	transfer.remote = &stuckOnce{End: b.Local}
	run(t, transfer)
	if exists(root) || !exists(filepath.Join(b.host.base, "p", "g")) || content(t, b.host.base, "p", "f") != "2" {
		t.Fatalf("report: %s", transfer.Progress().Report)
	}
}

type stuckOnce struct {
	End
	once sync.Once
}

func (stuck *stuckOnce) Put(ctx context.Context, id string, r io.Reader) (out []string, err error) {
	stuck.once.Do(func() { <-ctx.Done(); err = ctx.Err() })
	if err != nil {
		return nil, err
	}
	return stuck.End.Put(ctx, id, r)
}

// The session's account is kept even when it no longer offers the model:
// what the agent has in mind is worth more than its model.
func TestArrivalChoosesItsAccount(t *testing.T) {
	claude := func(id string) agent.Connection {
		return agent.Connection{ID: id, Provider: "claudecode", Enabled: true}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fill(t, home, map[string]string{".claude.json": `{"oauthAccount":{"accountUuid":"u","organizationUuid":"o"}}`})
	key := agent.TravelAccounts([]agent.Connection{claude("own")})[0].Key
	arrival := Arrival{Chat: Chat{Config: agent.Config{Provider: "claudecode", Model: "opus"}}, Folder: "/p"}
	choices := map[string]agent.ModelChoice{
		"a": {Connection: claude("own"), ID: "haiku"},
		"b": {Connection: claude("own"), ID: "sonnet"},
		"c": {Connection: agent.Connection{ID: "other", Provider: "openrouter", Enabled: true}, ID: "opus"},
	}
	base := agent.Config{Model: "sonnet", ConnectionID: "other"}
	if best, _ := arrival.Choose(choices, base); best != nil {
		t.Fatalf("no session and not its model: %+v", best)
	}
	arrival.Session = &agent.TravelSession{Provider: "claudecode", ID: "0b0e7b0e-1111-4222-8333-444455556666", Account: key}
	if best, session := arrival.Choose(choices, base); best == nil || !session || best.ID != "sonnet" {
		t.Fatalf("%+v %v", best, session)
	}
	choices["d"] = agent.ModelChoice{Connection: claude("own"), ID: "opus"}
	if best, session := arrival.Choose(choices, base); best == nil || !session || best.ID != "opus" {
		t.Fatalf("%+v %v", best, session)
	}
}

// A subchat at work goes with the chats it works for, once.
func TestWorkingTakesTheParents(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	parent := Worker{ID: "parent", Title: "Parent", Folder: root}
	under := func(id string, above ...Worker) Worker {
		return Worker{ID: id, Title: id, Folder: root, Above: above}
	}
	work := Working([]Worker{under("one", parent), under("deep", under("two"), parent), parent, under("alone", Worker{ID: "x", Folder: elsewhere})})
	if len(work) != 1 || !slices.Equal(work[0].Chats, []string{"parent", "alone"}) {
		t.Fatalf("%+v", work)
	}
	loose := Worker{ID: "loose", Folder: elsewhere, Scratch: true}
	if work := Working([]Worker{loose, {ID: "sub", Folder: elsewhere, Scratch: true, Above: []Worker{loose}}}); len(work) != 1 || work[0].Chats != nil {
		t.Fatalf("%+v", work)
	}
}

// The phone keeps an engine alive while another device takes from it.
func TestTransfersActive(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	a.chat("chat-1", "One", root, false)
	seen := false
	transfer := send(a, b, root, nil, true)
	transfer.remote = &beforeCommit{End: b.Local, change: func() { seen = a.Transfers.Active() && b.Transfers.Active() }}
	if err := transfer.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !seen || a.Transfers.Active() || b.Transfers.Active() {
		t.Fatalf("during %v, after %v %v", seen, a.Transfers.Active(), b.Transfers.Active())
	}
	peer := Peer{Fingerprint: "AA:BB"}
	if away := (&Away{Between: between(a.ID(), peer.ID())}); away.Peer(a.Local) != "aabb" || !away.Is(a.Local, peer) || (&Away{}).Peer(a.Local) != "" {
		t.Fatalf("%q", away.Peer(a.Local))
	}
}
