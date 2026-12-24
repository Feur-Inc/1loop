// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"1loop/internal/remoteapi"
)

func runGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", root, "-c", "user.name=a", "-c", "user.email=a@a", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func copyProject(t *testing.T, from, to Engine, bases *BaseStore) Report {
	t.Helper()
	report, err := Copy(context.Background(), from, "proj", to, "proj", bases, false)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func gitProject(t *testing.T) (desktop, phone *memoryEngine, bases *BaseStore) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	desktop, phone = newEngine(t, "Desktop"), newEngine(t, "My Phone")
	os.MkdirAll(desktop.root, 0755)
	runGit(t, desktop.root, "init", "-q", "-b", "main")
	write(t, desktop.root, "a.txt", "a\n")
	runGit(t, desktop.root, "add", "-A")
	runGit(t, desktop.root, "commit", "-q", "-m", "one")
	return desktop, phone, &BaseStore{Path: filepath.Join(t.TempDir(), "bases.json")}
}

// Committed files the copy leaves out come from the repository: the target's
// tree is clean, and a secret changed since the commit does not travel.
func TestCopyRestoresCommittedFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege")
	}
	desktop, phone, bases := gitProject(t)
	write(t, desktop.root, "certs/test.key", "fixture\n")
	write(t, desktop.root, ".env", "A=1\n")
	os.Symlink("a.txt", filepath.Join(desktop.root, "link"))
	runGit(t, desktop.root, "add", "-Af")
	runGit(t, desktop.root, "commit", "-q", "-m", "two")
	runGit(t, desktop.root, "branch", "token")
	write(t, desktop.root, ".env", "A=secret\n")
	copyProject(t, desktop, phone, bases)
	if status := runGit(t, phone.root, "status", "--short"); status != "" {
		t.Errorf("the copy is not clean:\n%s", status)
	}
	if data, _ := os.ReadFile(filepath.Join(phone.root, ".env")); string(data) != "A=1\n" {
		t.Errorf(".env = %q, want the committed one", data)
	}
	if link, _ := os.Readlink(filepath.Join(phone.root, "link")); link != "a.txt" {
		t.Errorf("link → %q", link)
	}
	runGit(t, phone.root, "rev-parse", "--verify", "token")

	// Deleted there: the next copy does not bring it back.
	os.Remove(filepath.Join(phone.root, ".env"))
	write(t, desktop.root, "b.txt", "b\n")
	runGit(t, desktop.root, "add", "b.txt")
	runGit(t, desktop.root, "commit", "-q", "-m", "three")
	copyProject(t, desktop, phone, bases)
	if _, err := os.Stat(filepath.Join(phone.root, ".env")); !os.IsNotExist(err) {
		t.Errorf("a file deleted on the target came back: %v", err)
	}
}

// Commits made on both sides: the source's branch arrives, the target's
// stays under another name, and the repository is sound.
func TestCopyKeepsCommitsOfBothSides(t *testing.T) {
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed=%v", packed), func(t *testing.T) {
			desktop, phone, bases := gitProject(t)
			copyProject(t, desktop, phone, bases)
			for _, side := range []*memoryEngine{desktop, phone} {
				name := strings.Fields(strings.ToLower(side.Device))[0]
				write(t, side.root, name+".txt", name)
				runGit(t, side.root, "add", name+".txt")
				runGit(t, side.root, "commit", "-q", "-m", name)
				runGit(t, side.root, "branch", "only-"+name)
				if packed {
					runGit(t, side.root, "pack-refs", "--all")
				}
			}
			work := runGit(t, phone.root, "rev-parse", "HEAD")
			copyProject(t, desktop, phone, bases)
			if got, want := runGit(t, phone.root, "rev-parse", "main"), runGit(t, desktop.root, "rev-parse", "main"); got != want {
				t.Errorf("main = %s, want the source's %s", got, want)
			}
			runGit(t, phone.root, "log", "--all", "--oneline")
			if out := runGit(t, phone.root, "fsck"); strings.Contains(out, "bad") || strings.Contains(out, "error") {
				t.Errorf("fsck: %s", out)
			}
			branches := runGit(t, phone.root, "branch", "--contains", work)
			if !strings.Contains(branches, "main-before-copy-from-desktop-") || !strings.Contains(branches, "only-my") {
				t.Errorf("the target's commit is on %q", branches)
			}
			runGit(t, phone.root, "rev-parse", "--verify", "only-desktop")
		})
	}
}

// Only the executable bit changed: it is copied, whichever side it was on.
func TestCopyExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	desktop, phone := newEngine(t, "Desktop"), newEngine(t, "Phone")
	bases := &BaseStore{Path: filepath.Join(t.TempDir(), "bases.json")}
	write(t, desktop.root, "run.sh", "#!/bin/sh\n")
	copyProject(t, desktop, phone, bases)
	exec := func(engine *memoryEngine) bool {
		info, err := os.Stat(filepath.Join(engine.root, "run.sh"))
		return err == nil && info.Mode()&0100 != 0
	}
	os.Chmod(filepath.Join(desktop.root, "run.sh"), 0755)
	copyProject(t, phone, desktop, bases)
	if !exec(desktop) {
		t.Fatal("the copy undid a change of its target")
	}
	copyProject(t, desktop, phone, bases)
	if !exec(phone) {
		t.Fatal("the executable bit was not copied")
	}
	if report := copyProject(t, desktop, phone, bases); !report.Plan.Empty() {
		t.Fatalf("copied again: %+v", report.Plan)
	}
}

// A plan and a checkpoint name every file: over 2 MiB for a large project.
func TestCopyLargeProject(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	desktop, phone := newEngine(t, "Desktop"), newEngine(t, "Phone")
	folder := strings.Repeat("a_long_folder_name/", 12)
	for i := range 6000 {
		write(t, desktop.root, fmt.Sprintf("%sfile_%05d.go", folder, i), "x")
	}
	manifest, export, importing := phone.Local.Routes()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/sync/manifest", manifest)
	mux.HandleFunc("POST /api/sync/export", export)
	mux.HandleFunc("POST /api/sync/import", importing)
	mux.HandleFunc("/api/sync/base", phone.Local.BaseRoute)
	server := httptest.NewTLSServer(remoteapi.Harden(mux)) // with the limits a real target has
	defer server.Close()
	sum := sha256.Sum256(server.Certificate().Raw)
	peer := &Peer{URL: server.URL, Token: "t", Fingerprint: hex.EncodeToString(sum[:])}
	report := copyProject(t, desktop, peer, &BaseStore{Path: filepath.Join(t.TempDir(), "a.json")})
	if body, _ := json.Marshal(report.Plan); len(body) <= remoteapi.MaxBody {
		t.Fatalf("the plan is only %d bytes: this test proves nothing", len(body))
	}
	back := newEngine(t, "Laptop")
	report = copyProject(t, peer, back, &BaseStore{Path: filepath.Join(t.TempDir(), "b.json")})
	if report.Result.Files != 6000 {
		t.Fatalf("%d files came back", report.Result.Files)
	}
}

func TestPruneTrash(t *testing.T) {
	trash, now := t.TempDir(), time.Now()
	for _, name := range []string{now.AddDate(0, 0, -40).Format("2006-01-02 15.04.05") + "-old", now.AddDate(0, 0, -5).Format("2006-01-02 15.04.05") + "-recent", "something of the user's"} {
		os.MkdirAll(filepath.Join(trash, name, "proj"), 0755)
	}
	pruneTrash(trash, now)
	entries, _ := os.ReadDir(trash)
	if len(entries) != 2 || strings.HasSuffix(entries[0].Name(), "-old") {
		t.Fatalf("left: %v", entries)
	}
}

// Each side packs its refs when it likes: whichever file a branch is in, only
// the side that moved it counts, and commits of both sides stay on a branch.
func TestCopyBranchesPackedOnOneSide(t *testing.T) {
	commit := func(name string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			write(t, root, name+".txt", name)
			runGit(t, root, "add", name+".txt")
			runGit(t, root, "commit", "-q", "-m", name)
		}
	}
	pack := func(t *testing.T, root string) { runGit(t, root, "pack-refs", "--all") }
	amend := func(t *testing.T, root string) { runGit(t, root, "commit", "-q", "--amend", "-m", "amended") }
	// A commit over a packed branch, then a rewrite of packed-refs, which
	// keeps the branch as it was before the commit.
	stale := func(name string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			commit(name+"0")(t, root)
			runGit(t, root, "branch", "gone-"+name)
			pack(t, root)
			commit(name)(t, root)
			runGit(t, root, "branch", "-D", "gone-"+name)
		}
	}
	type steps []func(*testing.T, string)
	for _, c := range []struct {
		name           string
		desktop, phone steps  // the source's, the target's
		main           string // whose
		aside          bool   // the target's commit goes to a branch of its own
	}{
		{"both moved, stale entries", steps{stale("d")}, steps{stale("p")}, "desktop", true},
		{"both moved, target packed", steps{commit("d")}, steps{commit("p"), pack}, "desktop", true},
		{"both moved, source packed", steps{commit("d"), pack}, steps{commit("p")}, "desktop", true},
		{"both moved, target amended and packed", steps{commit("d")}, steps{amend, pack}, "desktop", true},
		{"source moved, target packed", steps{commit("d")}, steps{pack}, "desktop", false},
		{"source amended, target packed", steps{amend}, steps{pack}, "desktop", false},
		{"source moved and packed", steps{commit("d"), pack}, nil, "desktop", false},
		{"target moved, source packed", steps{pack}, steps{commit("p")}, "phone", false},
		{"target amended, source packed", steps{pack}, steps{amend}, "phone", false},
		{"target moved and packed", nil, steps{commit("p"), pack}, "phone", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			desktop, phone, bases := gitProject(t)
			copyProject(t, desktop, phone, bases)
			for _, do := range c.desktop {
				do(t, desktop.root)
			}
			for _, do := range c.phone {
				do(t, phone.root)
			}
			mains := map[string]string{"desktop": runGit(t, desktop.root, "rev-parse", "main"), "phone": runGit(t, phone.root, "rev-parse", "main")}
			report := copyProject(t, desktop, phone, bases)
			if got := runGit(t, phone.root, "rev-parse", "main"); got != mains[c.main] {
				t.Errorf("main = %s, want the %s's: %v", got, c.main, mains)
			}
			var aside []string
			for _, conflict := range report.Result.Conflicts {
				if strings.HasPrefix(conflict, "Git heads/") {
					aside = append(aside, conflict)
				}
			}
			branches := runGit(t, phone.root, "branch", "--contains", mains["phone"])
			if c.aside && (len(aside) != 1 || !strings.Contains(branches, "main-before-copy-from-desktop-")) {
				t.Errorf("the target's commit is on %q, told %q", branches, aside)
			}
			if !c.aside && len(aside) > 0 {
				t.Errorf("a conflict where only one side moved: %q", aside)
			}
			if again := copyProject(t, desktop, phone, bases); len(again.Result.Conflicts) > 0 {
				t.Errorf("copied again: %q", again.Result.Conflicts)
			}
			if got := runGit(t, phone.root, "rev-parse", "main"); got != mains[c.main] {
				t.Errorf("copied again: main = %s", got)
			}
		})
	}
}
