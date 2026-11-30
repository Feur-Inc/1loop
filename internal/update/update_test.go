// SPDX-License-Identifier: MPL-2.0

package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}))
}

func sign(t *testing.T, key *ecdsa.PrivateKey, manifest Manifest) []byte {
	payload, _ := json.Marshal(manifest)
	digest := sha256.Sum256(payload)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(signed{Payload: base64.StdEncoding.EncodeToString(payload), Signature: base64.StdEncoding.EncodeToString(signature)})
	return data
}

func TestCode(t *testing.T) {
	for version, code := range map[string]int{"0.2.0": 200, "v1.2.3": 10203, "10.0.1": 100001, "dev": 0, "1.2": 0, "1.100.0": 0,
		"0.3.2-alpha.199.a2e2d63": 302, "0.3.2-": 302, "-alpha.1": 0} {
		if Code(version) != code {
			t.Errorf("Code(%q) = %d, want %d", version, Code(version), code)
		}
	}
}

func TestRankAndAndroidCode(t *testing.T) {
	for version, want := range map[string][2]int{"0.4.0": {999, 400999}, "0.4.0-beta.1": {1, 400001}, "0.4.0-beta.12": {12, 400012},
		"0.4.0-beta.5000": {998, 400998}, "0.4.0-alpha.3": {0, 400000}, "0.3.2-alpha.199.a2e2d63": {0, 302000},
		"0.4.0-beta.0": {0, 400000}, "0.4.0-beta.x": {0, 400000}, "dev": {999, 0}} {
		if rank, code := Rank(version), AndroidCode(version); rank != want[0] || code != want[1] {
			t.Errorf("%q: Rank %d, AndroidCode %d, want %v", version, rank, code, want)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		version, current string
		newer            bool
	}{
		{"0.4.0", "0.3.2", true},
		{"0.3.2", "0.4.0-beta.1", false},
		{"0.4.0-beta.2", "0.4.0-beta.1", true}, // the next beta
		{"0.4.0", "0.4.0-beta.2", true},        // then the stable release
		{"0.4.1", "0.4.0-beta.2", true},
		{"0.4.0-beta.1", "0.4.0-beta.2", false},
		{"0.4.0-beta.1", "0.4.0", false},
		{"0.4.0", "0.4.0", false},
		{"0.4.0", "0.4.0-alpha.3", false}, // alphas only move with the code, as before
		{"0.3.2", "0.3.2-alpha.199.a2e2d63", false},
	} {
		if Newer(c.version, c.current) != c.newer {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.version, c.current, !c.newer, c.newer)
		}
	}
}

func TestBetasReadTheBetaManifest(t *testing.T) {
	t.Setenv("ONELOOP_UPDATE_URL", "")
	defer func(version string) { Version = version }(Version)
	for version, url := range map[string]string{"0.4.0-beta.1": BetaManifestURL, "0.4.0": ManifestURL, "0.4.0-alpha.2": ManifestURL} {
		if Version = version; manifestURL() != url {
			t.Errorf("%s reads %s, want %s", version, manifestURL(), url)
		}
	}
}

func TestVerify(t *testing.T) {
	key, public := testKey(t)
	manifest := Manifest{Version: "0.2.1", Code: 201, Files: map[string]File{"android": {URL: "https://x/a.apk", SHA256: "00", Size: 1}}}
	got, err := Verify(sign(t, key, manifest), public)
	if err != nil || got.Version != "0.2.1" || got.Files["android"].URL != "https://x/a.apk" {
		t.Fatalf("a signed manifest verifies: %v %+v", err, got)
	}
	other, _ := testKey(t)
	if _, err := Verify(sign(t, other, manifest), public); err == nil {
		t.Fatal("a manifest signed by another key is refused")
	}
	data := sign(t, key, manifest)
	var envelope signed
	json.Unmarshal(data, &envelope)
	payload, _ := base64.StdEncoding.DecodeString(envelope.Payload)
	tampered := append([]byte{}, payload...)
	tampered[len(tampered)-2] ^= 1
	envelope.Payload = base64.StdEncoding.EncodeToString(tampered)
	data, _ = json.Marshal(envelope)
	if _, err := Verify(data, public); err == nil {
		t.Fatal("a changed manifest is refused")
	}
	if _, err := Verify(sign(t, key, Manifest{Version: "0.2.1", Code: 999}), public); err == nil {
		t.Fatal("a code that does not match the version is refused")
	}
	if _, err := Verify(sign(t, key, Manifest{Version: "0.4.0-beta.1", Code: 400, AndroidCode: 400999}), public); err == nil {
		t.Fatal("an Android code that does not match the version is refused")
	}
	if got, err := Verify(sign(t, key, Manifest{Version: "0.4.0-beta.1", Code: 400, AndroidCode: 400001}), public); err != nil || got.AndroidCode != 400001 {
		t.Fatalf("a beta's manifest verifies: %v %+v", err, got)
	}
}

// The embedded key must be a real key, not the placeholder.
func TestEmbeddedKey(t *testing.T) {
	block, _ := pem.Decode([]byte(publicKey))
	if block == nil {
		t.Fatal("no release key in this build")
	}
	if _, err := x509.ParsePKIXPublicKey(block.Bytes); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadChecksTheFile(t *testing.T) {
	content := []byte("the new 1loop")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(content) }))
	defer server.Close()
	sum := sha256.Sum256(content)
	destination := filepath.Join(t.TempDir(), "file")
	if err := Download(context.Background(), File{URL: server.URL, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content))}, destination); err != nil {
		t.Fatal(err)
	}
	if err := Download(context.Background(), File{URL: server.URL, SHA256: "00", Size: int64(len(content))}, destination); err == nil {
		t.Fatal("a file that does not match the release is refused")
	}
	if _, err := os.Stat(destination); err == nil {
		t.Fatal("a refused download is not kept")
	}
}

func TestUnpackAndReplace(t *testing.T) {
	dir, staging := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(dir, "1loop"), []byte("old"), 0755)
	// A tar.gz with a file, a nested one and an entry trying to leave.
	archive := filepath.Join(t.TempDir(), "a.tar.gz")
	out, _ := os.Create(archive)
	zipped := gzip.NewWriter(out)
	writer := tar.NewWriter(zipped)
	for name, text := range map[string]string{"1loop": "new", "software/x": "nested"} {
		writer.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(text)), Typeflag: tar.TypeReg})
		writer.Write([]byte(text))
	}
	writer.Close()
	zipped.Close()
	out.Close()
	if err := extractTar(archive, staging); err != nil {
		t.Fatal(err)
	}
	if err := replace(staging, dir); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "1loop")); string(data) != "new" {
		t.Fatal("the binary is replaced")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "1loop.old")); string(data) != "old" {
		t.Fatal("the previous binary is kept as .old")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "software", "x")); string(data) != "nested" {
		t.Fatal("nested files are installed")
	}
	// A zip entry that tries to leave the folder is refused.
	evil := filepath.Join(t.TempDir(), "evil.zip")
	file, _ := os.Create(evil)
	zw := zip.NewWriter(file)
	w, _ := zw.Create("../outside")
	w.Write([]byte("x"))
	zw.Close()
	file.Close()
	if err := extractZip(evil, t.TempDir()); err == nil {
		t.Fatal("an entry outside the folder is refused")
	}
}

func TestPackagedBuildsDoNotReplaceThemselves(t *testing.T) {
	Packaged = "deb"
	defer func() { Packaged = "" }()
	_, err := Install(context.Background(), Manifest{Files: map[string]File{Platform("desktop"): {URL: "http://127.0.0.1:1/x.tar.gz"}}}, "desktop")
	if err == nil || !strings.Contains(err.Error(), "deb package") {
		t.Fatalf("Install from a package: got %v", err)
	}
}
