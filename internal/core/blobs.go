// SPDX-License-Identifier: MPL-2.0

package core

import (
	"os"
	"path/filepath"
)

// BlobStore reads the pictures earlier versions kept beside state.json, in
// blobs/<sha256> (now in the database, internal/store): what a chat moved
// from such a file needs.
type BlobStore struct{ dir string }

// NewBlobStore returns the store in dir, or nil when dir is empty.
func NewBlobStore(dir string) *BlobStore {
	if dir == "" {
		return nil
	}
	return &BlobStore{dir: dir}
}

// Get reads the base64 payload stored under hash.
func (store *BlobStore) Get(hash string) (string, error) {
	if store == nil || !validBlobHash(hash) {
		return "", os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(store.dir, hash))
	return string(raw), err
}

// Hydrate puts the pictures back in images.
func (store *BlobStore) Hydrate(images []ImagePart) {
	if store == nil {
		return
	}
	for i := range images {
		if images[i].Data == "" && images[i].Blob != "" {
			if data, err := store.Get(images[i].Blob); err == nil {
				images[i].Data, images[i].Blob = data, ""
			}
		}
	}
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
