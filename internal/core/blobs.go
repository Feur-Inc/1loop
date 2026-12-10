// SPDX-License-Identifier: MPL-2.0

package core

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// blobThreshold is the minimum base64 payload size (bytes) externalized into
// a content-addressed blob file. Smaller payloads stay inline.
const blobThreshold = 1024

// BlobStore persists deduplicated base64 image payloads as content-addressed
// SHA-256 files inside dir (e.g. ~/.config/1loop/blobs/<sha256>).
type BlobStore struct {
	dir string
	mu  sync.Mutex
}

// NewBlobStore returns a store rooted at dir, or nil when dir is empty.
func NewBlobStore(dir string) *BlobStore {
	if dir == "" {
		return nil
	}
	return &BlobStore{dir: dir}
}

// BlobPass tracks blob hashes referenced during a single full-state save so
// unreferenced blobs from deleted chats/versions can be pruned safely once
// the state file itself has been written and renamed.
type BlobPass struct {
	store  *BlobStore
	kept   map[string]bool
	failed bool
}

// BeginPass starts tracking blobs written during a full save.
func (store *BlobStore) BeginPass() *BlobPass {
	if store == nil {
		return nil
	}
	return &BlobPass{store: store, kept: map[string]bool{}}
}

// Put writes data under its SHA-256 hex key if not already present on disk.
func (store *BlobStore) Put(data string) (string, error) {
	hash := blobHash(data)
	path := filepath.Join(store.dir, hash)
	store.mu.Lock()
	defer store.mu.Unlock()
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		return hash, nil
	}
	if err := WriteFileSafely(path, 0600, false, []byte(data)); err != nil {
		return "", err
	}
	return hash, nil
}

// Get reads the base64 payload stored under hash.
func (store *BlobStore) Get(hash string) (string, error) {
	if store == nil || !validBlobHash(hash) {
		return "", os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(store.dir, hash))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// Externalize returns a slice of ImagePart where payloads >= blobThreshold are
// stored once on disk and replaced with their SHA-256 Blob reference. If a
// write fails, the original inline Data is preserved and pruning is skipped.
func (pass *BlobPass) Externalize(images []ImagePart) []ImagePart {
	if pass == nil || pass.store == nil || len(images) == 0 {
		return images
	}
	out := make([]ImagePart, len(images))
	for i, img := range images {
		if img.Data == "" && validBlobHash(img.Blob) {
			pass.kept[img.Blob] = true
			out[i] = img
			continue
		}
		if len(img.Data) < blobThreshold {
			out[i] = img
			continue
		}
		hash, err := pass.store.Put(img.Data)
		if err != nil {
			pass.failed = true
			out[i] = img
			continue
		}
		pass.kept[hash] = true
		out[i] = ImagePart{Mime: img.Mime, Blob: hash}
	}
	return out
}

// Prune removes unreferenced blob files from the store directory after a
// complete save succeeded with no externalization errors.
func (pass *BlobPass) Prune() int {
	if pass == nil || pass.store == nil || pass.failed {
		return 0
	}
	pass.store.mu.Lock()
	defer pass.store.mu.Unlock()
	entries, err := os.ReadDir(pass.store.dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !validBlobHash(name) || pass.kept[name] {
			continue
		}
		if os.Remove(filepath.Join(pass.store.dir, name)) == nil {
			removed++
		}
	}
	return removed
}

// Hydrate loads any externalized Blob references back into ImagePart.Data and
// clears Blob so in-memory consumers always see plain base64 Data.
func (store *BlobStore) Hydrate(images []ImagePart, share func(*string)) {
	if store == nil || len(images) == 0 {
		return
	}
	for i := range images {
		if images[i].Data == "" && images[i].Blob != "" {
			if data, err := store.Get(images[i].Blob); err == nil {
				images[i].Data = data
				images[i].Blob = ""
			}
		}
		if share != nil && images[i].Data != "" {
			share(&images[i].Data)
		}
	}
}

func blobHash(data string) string {
	sum := sha256.New()
	_, _ = io.WriteString(sum, data)
	return hex.EncodeToString(sum.Sum(nil))
}

func validBlobHash(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
