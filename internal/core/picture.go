// SPDX-License-Identifier: MPL-2.0

package core

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
)

// PictureSource holds pictures by hash (internal/store), which are read when
// one is shown or sent rather than kept in memory for as long as 1loop runs.
type PictureSource interface {
	// Picture gives a picture's bytes, and the base64 it had when that is
	// not simply theirs.
	Picture(hash string) (data []byte, encoded string, err error)
}

// StoredPicture is a picture from keeps under hash, the SHA-256 of its
// base64.
func StoredPicture(mime, hash string, from PictureSource) ImagePart {
	return ImagePart{Mime: mime, Blob: hash, from: from}
}

// From is what keeps the picture, nil for one that is in memory.
func (part ImagePart) From() PictureSource { return part.from }

// Base64 is the picture in base64, empty when it cannot be read.
func (part ImagePart) Base64() string {
	if part.Data != "" || part.from == nil {
		return part.Data
	}
	data, encoded, err := part.from.Picture(part.Blob)
	if err != nil {
		return ""
	}
	if encoded != "" {
		return encoded
	}
	return base64.StdEncoding.EncodeToString(data)
}

// Bytes is the picture itself.
func (part ImagePart) Bytes() ([]byte, error) {
	if part.Data == "" && part.from != nil {
		data, encoded, err := part.from.Picture(part.Blob)
		if err != nil || encoded == "" {
			return data, err
		}
		return base64.StdEncoding.DecodeString(encoded)
	}
	return base64.StdEncoding.DecodeString(part.Data)
}

// Hash is the SHA-256 of the picture's base64, which tells pictures apart.
func (part ImagePart) Hash() (sum [sha256.Size]byte) {
	if part.Data == "" && part.Blob != "" {
		if n, err := hex.Decode(sum[:], []byte(part.Blob)); err == nil && n == len(sum) {
			return sum
		}
	}
	return sha256.Sum256([]byte(part.Data))
}

// SamePictures tells whether a and b show the same pictures, wherever each
// is kept.
func SamePictures(a, b []ImagePart) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Mime != b[i].Mime {
			return false
		}
		if a[i].Data != "" && b[i].Data != "" {
			if a[i].Data != b[i].Data {
				return false
			}
		} else if a[i].Hash() != b[i].Hash() {
			return false
		}
	}
	return true
}

// MarshalJSON writes the picture itself, not where it is kept: what is sent
// or exported is read elsewhere.
func (part ImagePart) MarshalJSON() ([]byte, error) {
	type plain ImagePart
	if part.Data == "" && part.from != nil {
		if data := part.Base64(); data != "" {
			part.Data, part.Blob = data, ""
		}
	}
	return json.Marshal(plain(part))
}
