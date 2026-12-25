// SPDX-License-Identifier: MPL-2.0

package store

import (
	"database/sql"
	"encoding/base64"
	"maps"
	"runtime"
	"sync"
	"unsafe"
	"weak"

	"1loop/internal/core"
)

// The pictures of the chats stay in the database: base64 text, they were
// most of what 1loop held in memory, for chats nobody had open. What a chat
// has of one is a picture, read when it is shown or sent.
//
// A picture whose last row goes is deleted with it, as ever. Something may
// still have it, though: a message being edited, a deletion to undo. The
// picture then takes its bytes back in memory just before, for as long as
// anything has it.
type picture struct {
	db   *DB
	hash string

	mu   sync.Mutex
	held *pictureData // set once it is deleted
}

type pictureData struct {
	plain bool // data is the picture; else its base64, as it was given
	data  []byte
}

// Picture reads the picture (core.PictureSource).
func (p *picture) Picture(string) (data []byte, encoded string, err error) {
	var read pictureData
	for range 3 { // it may be put back, or deleted, between the two
		if read, err = p.stored(); err == nil {
			break
		}
		p.mu.Lock()
		held := p.held
		p.mu.Unlock()
		if held != nil {
			read, err = *held, nil
			break
		}
	}
	if err != nil {
		return nil, "", err
	}
	if !read.plain {
		return nil, string(read.data), nil
	}
	return read.data, "", nil
}

func (p *picture) stored() (read pictureData, err error) {
	err = p.db.sql.QueryRow("SELECT base64, data FROM pictures WHERE hash = ?", p.hash).Scan(&read.plain, &read.data)
	return read, err
}

// picture is the one picture of hash that is in memory, made if none is.
func (db *DB) picture(hash string) *picture {
	db.picturesMu.Lock()
	defer db.picturesMu.Unlock()
	if known := db.pictures[hash].Value(); known != nil {
		return known
	}
	made := &picture{db: db, hash: hash}
	if db.pictures == nil {
		db.pictures = map[string]weak.Pointer[picture]{}
	}
	db.pictures[hash] = weak.Make(made)
	runtime.AddCleanup(made, db.forgetPicture, hash)
	return made
}

// forgetPicture runs once nothing has the picture of hash any more.
func (db *DB) forgetPicture(hash string) {
	db.picturesMu.Lock()
	defer db.picturesMu.Unlock()
	if db.pictures[hash].Value() == nil { // else another was made since
		delete(db.pictures, hash)
	}
}

// deletePicture deletes the picture of hash if no row shows it; one that
// something in memory still has is held there first.
func (db *DB) deletePicture(tx *sql.Tx, hash string) error {
	const unused = " FROM pictures WHERE hash = ? AND NOT EXISTS (SELECT 1 FROM picture_uses WHERE hash = ?)"
	db.picturesMu.Lock()
	known := db.pictures[hash].Value()
	db.picturesMu.Unlock()
	if known != nil {
		held := &pictureData{}
		switch err := tx.QueryRow("SELECT base64, data"+unused, hash, hash).Scan(&held.plain, &held.data); err {
		case nil:
			known.mu.Lock()
			known.held = held
			known.mu.Unlock()
			db.written.deleted = append(db.written.deleted, heldPicture{known, held})
		case sql.ErrNoRows:
			return nil // still shown
		default:
			return err
		}
	}
	_, err := tx.Exec("DELETE"+unused, hash, hash)
	return err
}

// restorePicture puts back a picture deleted, which a row shows again.
func (db *DB) restorePicture(tx *sql.Tx, hash string) (size int, err error) {
	db.picturesMu.Lock()
	known := db.pictures[hash].Value()
	db.picturesMu.Unlock()
	if known == nil {
		return 0, nil
	}
	known.mu.Lock()
	held := known.held
	known.mu.Unlock()
	if held == nil {
		return 0, nil
	}
	_, err = tx.Exec("INSERT OR IGNORE INTO pictures (hash, base64, data) VALUES (?, ?, ?)", hash, held.plain, held.data)
	db.written.restored = append(db.written.restored, heldPicture{known, held})
	return len(held.data), err
}

// storedPictures leaves a row's pictures in the database.
func (db *DB) storedPictures(images []core.ImagePart) {
	for i, image := range images {
		if image.Blob != "" && image.Data == "" {
			images[i] = core.StoredPicture(image.Mime, image.Blob, db.picture(image.Blob))
		}
	}
}

// pictureText tells a text in memory by where it is: hashing megabytes
// again to find them would be on the interface's thread.
type pictureText struct {
	at     *byte
	length int
}

func textOf(data string) pictureText { return pictureText{unsafe.StringData(data), len(data)} }

// Saved are pictures in memory that saves put in the database.
type Saved struct {
	texts map[pictureText]savedPicture
}

type savedPicture struct {
	text    string // so that its place in memory is not another's meanwhile
	picture *picture
}

// Stored is images with those saved left to the database, a copy, or false
// when there are none among them.
func (saved *Saved) Stored(images []core.ImagePart) ([]core.ImagePart, bool) {
	var out []core.ImagePart
	for i, image := range images {
		if image.Data == "" {
			continue
		}
		known, ok := saved.texts[textOf(image.Data)]
		if !ok {
			continue
		}
		if out == nil {
			out = append([]core.ImagePart(nil), images...)
		}
		out[i] = core.StoredPicture(image.Mime, known.picture.hash, known.picture)
	}
	return out, out != nil
}

// Has says whether there is any.
func (saved *Saved) Has() bool { return len(saved.texts) > 0 }

// Add takes in the pictures the saves of db put there since the last call.
// It does not wait for a save under way: those are for the next call.
func (saved *Saved) Add(db *DB) {
	if !db.saving.TryLock() {
		return
	}
	defer db.saving.Unlock()
	if saved.texts == nil {
		saved.texts = map[pictureText]savedPicture{}
	}
	maps.Copy(saved.texts, db.saved)
	db.saved = nil
}

// Only forgets the pictures that are not among those each gives.
func (saved *Saved) Only(each func(yield func([]core.ImagePart))) {
	kept := map[pictureText]savedPicture{}
	each(func(images []core.ImagePart) {
		for _, image := range images {
			if known, ok := saved.texts[textOf(image.Data)]; ok && image.Data != "" {
				kept[textOf(image.Data)] = known
			}
		}
	})
	saved.texts = kept
}

// writtenPictures are those a transaction wrote. They count once it is
// committed: after one that failed, what is in memory is all there is.
type writtenPictures struct {
	saved    []savedPicture
	restored []heldPicture
	deleted  []heldPicture
}

type heldPicture struct {
	picture *picture
	held    *pictureData
}

// noteSaved remembers a picture just written from memory. The picture is
// made here, before its row can go. db.saving is held.
func (db *DB) noteSaved(data, hash string) {
	db.written.saved = append(db.written.saved, savedPicture{data, db.picture(hash)})
}

// writePictures is Write for a change that writes pictures. db.saving is
// held.
func (db *DB) writePictures(change func(tx *sql.Tx) error) error {
	db.written = writtenPictures{}
	err := db.Write(change)
	written := db.written
	db.written = writtenPictures{}
	if err != nil {
		letGo(written.deleted) // their rows are still there
		return err
	}
	letGo(written.restored)
	if db.saved == nil {
		db.saved = map[pictureText]savedPicture{}
	}
	for _, one := range written.saved {
		db.saved[textOf(one.text)] = one
	}
	return nil
}

// letGo has pictures that are in the database no longer held in memory.
func letGo(pictures []heldPicture) {
	for _, one := range pictures {
		one.picture.mu.Lock()
		if one.picture.held == one.held { // else deleted again since
			one.picture.held = nil
		}
		one.picture.mu.Unlock()
	}
}

func encodedPicture(data string) (raw []byte, plain bool) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err == nil && base64.StdEncoding.EncodeToString(raw) == data {
		return raw, true
	}
	return []byte(data), false
}
