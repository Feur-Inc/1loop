// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/store"
)

// memoryEngine is a Local engine with its chats in memory, in one folder.
type memoryEngine struct {
	Local
	root  string
	chats map[string]Chat
}

func newEngine(t *testing.T, device string) *memoryEngine {
	engine := &memoryEngine{root: filepath.Join(t.TempDir(), "proj"), chats: map[string]Chat{}}
	engine.Local = Local{
		Device: device,
		Resolve: func(project string, create bool) (string, error) {
			if create {
				os.MkdirAll(engine.root, 0755)
			}
			if _, err := os.Stat(engine.root); err != nil {
				return "", err
			}
			return engine.root, nil
		},
		Chats: func(string) []Chat {
			var out []Chat
			for _, chat := range engine.chats {
				out = append(out, chat)
			}
			return out
		},
		AddChat: func(_ string, chat Chat, conflict bool) (string, error) {
			if conflict {
				chat.ID += "-copy"
				chat.Title += " (from the copy)"
			}
			engine.chats[chat.ID] = chat
			return chat.Title, nil
		},
	}
	return engine
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(path), 0755)
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func read(root, name string) string {
	data, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	return string(data)
}

func TestCopyBackAndForth(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // the trash
	ctx := context.Background()
	desktop, phone := newEngine(t, "Desktop"), newEngine(t, "Phone")
	os.MkdirAll(desktop.root, 0755)
	write(t, desktop.root, "main.go", "package main\n")
	write(t, desktop.root, "docs/notes.md", "notes\n")
	write(t, desktop.root, "node_modules/big/index.js", "heavy")
	desktop.chats["c1"] = Chat{ID: "c1", Title: "Fix main", Items: []agent.ChatItem{{Kind: "user", Text: "fix"}}}
	bases := testBases(t)

	// First copy: everything but the heavy folder.
	report, err := Copy(ctx, desktop, "proj", phone, "proj", bases, false)
	if err != nil {
		t.Fatal(err)
	}
	if read(phone.root, "main.go") != "package main\n" || read(phone.root, "docs/notes.md") != "notes\n" || phone.chats["c1"].Title != "Fix main" {
		t.Fatalf("first copy incomplete: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(phone.root, "node_modules")); err == nil {
		t.Fatal("heavy folders stay where they are")
	}

	// Nothing changed: nothing to send.
	if report, _ := Copy(ctx, desktop, "proj", phone, "proj", bases, true); !report.Plan.Empty() {
		t.Fatalf("an up to date copy sends nothing: %+v", report.Plan)
	}

	// Work continues on the phone; the copy back sends only that.
	write(t, phone.root, "main.go", "package main // phone\n")
	write(t, phone.root, "phone.txt", "new\n")
	chat := phone.chats["c1"]
	chat.Items = append(chat.Items, agent.ChatItem{Kind: "assistant", Text: "done on the phone"})
	phone.chats["c1"] = chat
	report, err = Copy(ctx, phone, "proj", desktop, "proj", bases, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(report.Plan.Copy, ",") != "main.go,phone.txt" || len(report.Plan.Chats) != 1 {
		t.Fatalf("only what changed goes back: %+v", report.Plan)
	}
	if read(desktop.root, "main.go") != "package main // phone\n" || len(desktop.chats["c1"].Items) != 2 {
		t.Fatal("the desktop has the phone's work")
	}

	// Both change the same file and the same chat: both versions are kept.
	write(t, desktop.root, "main.go", "desktop version\n")
	write(t, phone.root, "main.go", "phone version\n")
	dc := desktop.chats["c1"]
	dc.Title = "Renamed on the desktop"
	desktop.chats["c1"] = dc
	pc := phone.chats["c1"]
	pc.Title = "Renamed on the phone"
	phone.chats["c1"] = pc
	report, err = Copy(ctx, desktop, "proj", phone, "proj", bases, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Plan.Conflicts) != 1 || len(report.Plan.ChatConflicts) != 1 {
		t.Fatalf("changes on both sides are conflicts: %+v", report.Plan)
	}
	if read(phone.root, "main.go") != "desktop version\n" {
		t.Fatal("the copy's version takes the name")
	}
	asides, _ := filepath.Glob(filepath.Join(phone.root, "main (before copy from Desktop *).go"))
	if len(asides) != 1 || read(phone.root, filepath.Base(asides[0])) != "phone version\n" {
		t.Fatalf("the phone's own version is kept beside it: %v", asides)
	}
	if phone.chats["c1"].Title != "Renamed on the phone" || phone.chats["c1-copy"].Title != "Renamed on the desktop (from the copy)" {
		t.Fatal("the phone keeps its chat and receives the desktop's as a copy")
	}

	// Deleted on the desktop, untouched on the phone: to the phone's trash.
	os.Remove(filepath.Join(desktop.root, "docs/notes.md"))
	report, err = Copy(ctx, desktop, "proj", phone, "proj", bases, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Plan.Delete) != 1 || report.Result.Deleted != 1 {
		t.Fatalf("a deleted file is removed on the other side: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(phone.root, "docs/notes.md")); err == nil {
		t.Fatal("still on the phone")
	}
	trashed, _ := filepath.Glob(filepath.Join(TrashDir(), "*", "proj", "docs", "notes.md"))
	if len(trashed) != 1 {
		t.Fatal("the deleted file waits in the trash")
	}
}

func TestImportRefusesEscapes(t *testing.T) {
	root := t.TempDir()
	if _, err := inside(root, "../outside"); err == nil {
		t.Fatal("a path out of the project is refused")
	}
	os.Symlink(t.TempDir(), filepath.Join(root, "link"))
	if _, err := inside(root, "link/file"); err == nil {
		t.Fatal("a link on the way is refused")
	}
}

// The same copy between two engines over HTTPS, the certificate pinned.
func TestCopyOverHTTPS(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	desktop, phone := newEngine(t, "Desktop"), newEngine(t, "Phone")
	os.MkdirAll(desktop.root, 0755)
	write(t, desktop.root, "a.txt", "a\n")
	manifest, export, importing := desktop.Local.Routes()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/sync/manifest", manifest)
	mux.HandleFunc("POST /api/sync/export", export)
	mux.HandleFunc("POST /api/sync/import", importing)
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	sum := sha256.Sum256(server.Certificate().Raw)
	peer := &Peer{URL: server.URL, Token: "t", Fingerprint: hex.EncodeToString(sum[:])}
	bases := testBases(t)
	if _, err := Copy(context.Background(), peer, "proj", phone, "proj", bases, false); err != nil {
		t.Fatal(err)
	}
	if read(phone.root, "a.txt") != "a\n" {
		t.Fatal("pulled from the peer")
	}
	write(t, phone.root, "b.txt", "b\n")
	if _, err := Copy(context.Background(), phone, "proj", peer, "proj", bases, false); err != nil {
		t.Fatal(err)
	}
	if read(desktop.root, "b.txt") != "b\n" {
		t.Fatal("pushed to the peer")
	}
	wrong := &Peer{URL: server.URL, Token: "t", Fingerprint: strings.Repeat("0", 64)}
	if _, err := Copy(context.Background(), wrong, "proj", phone, "proj", bases, true); err == nil {
		t.Fatal("another certificate is refused")
	}
}

// A paired engine's certificate past its dates still connects: the server
// never renews it, since a new one would unpair every device (#517).
func TestPinnedPeerIgnoresDates(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().AddDate(-2, 0, 0), NotAfter: time.Now().AddDate(-1, 0, 0)}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}}
	server.StartTLS()
	defer server.Close()
	sum := sha256.Sum256(raw)
	peer := &Peer{URL: server.URL, Token: "t", Fingerprint: hex.EncodeToString(sum[:])}
	response, err := peer.request(context.Background(), "GET", "/", nil, "")
	if err != nil {
		t.Fatalf("expired pinned certificate: %v", err)
	}
	response.Body.Close()
	wrong := &Peer{URL: server.URL, Token: "t", Fingerprint: strings.Repeat("0", 64)}
	if _, err := wrong.request(context.Background(), "GET", "/", nil, ""); err == nil || !strings.Contains(err.Error(), "certificate changed") {
		t.Fatalf("another fingerprint: %v", err)
	}
}

// A project's own tool settings travel with it; credentials never do.
func TestScanKeepsProjectSettings(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".claude/settings.json", "{}")
	write(t, root, ".claude/hooks/check.sh", "exit 0")
	write(t, root, ".claude/.credentials.json", "secret")
	write(t, root, ".env", "KEY=secret")
	files, err := ScanFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{".claude/settings.json", ".claude/hooks/check.sh"} {
		if _, ok := files[kept]; !ok {
			t.Fatalf("%s is the project's and travels: %v", kept, files)
		}
	}
	for _, left := range []string{".claude/.credentials.json", ".env"} {
		if _, ok := files[left]; ok {
			t.Fatalf("%s stays on its device", left)
		}
	}
}

// An oversized conversation is refused before it is read into memory.
func TestImportRefusesHugeChats(t *testing.T) {
	var buf bytes.Buffer
	archive := tar.NewWriter(&buf)
	writeEntry(archive, "sync.json", 0600, []byte("{}"))
	// Only the header: the import must stop before reading the body.
	archive.WriteHeader(&tar.Header{Name: "chats/c.json", Mode: 0600, Size: maxChat + 1, Typeflag: tar.TypeReg})
	archive.Flush()
	added := 0
	_, err := Import(&buf, t.TempDir(), t.TempDir(), func(Chat, bool) (string, error) { added++; return "", nil })
	if err == nil || !strings.Contains(err.Error(), "larger than") || added != 0 {
		t.Fatalf("refused: err %v, %d added", err, added)
	}
}

func testBases(t *testing.T) *BaseStore {
	db, err := store.Open(filepath.Join(t.TempDir(), store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &BaseStore{DB: db, Path: filepath.Join(t.TempDir(), "sync-bases.json")}
}
