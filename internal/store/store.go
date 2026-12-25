// SPDX-License-Identifier: MPL-2.0

// Package store is the database 1loop keeps its chats, settings, drafts and
// usage in (#648): one SQLite file, 1loop.db, in the desktop's or the
// server's folder. A save writes only what changed since the last one, in a
// transaction: a kill or a power cut leaves the last complete save.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/maphash"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"weak"
)

// FileName is the database's file, in 1loop's folder.
const FileName = "1loop.db"

// schemaVersion is what this 1loop writes, kept in the file's user_version.
// A change of the tables adds a step to migrations.
const schemaVersion = 1

var migrations = [schemaVersion]string{`
	-- JSON objects by name (the settings, Loopy…), one row for each of their
	-- keys, so that a change writes its key only.
	CREATE TABLE documents (document TEXT, name TEXT, value TEXT, PRIMARY KEY (document, name)) WITHOUT ROWID;
	-- A chat without its long lists, which have one row for each element: a
	-- message for the model (history), a row of the transcript (items), and
	-- those of its other versions (history@ID, items@ID).
	CREATE TABLE chats (id INTEGER PRIMARY KEY, chat TEXT UNIQUE, head TEXT);
	CREATE TABLE chat_rows (id INTEGER PRIMARY KEY, chat INTEGER, list TEXT, position INTEGER, value TEXT);
	CREATE UNIQUE INDEX chat_rows_place ON chat_rows (chat, list, position);
	-- The pictures, once each, whatever the rows that show them.
	CREATE TABLE pictures (hash TEXT PRIMARY KEY, base64 INTEGER, data BLOB);
	CREATE TABLE picture_uses (row INTEGER, hash TEXT, PRIMARY KEY (row, hash)) WITHOUT ROWID;
	CREATE INDEX picture_uses_hash ON picture_uses (hash);
	CREATE TABLE drafts (draft TEXT PRIMARY KEY, text TEXT);
	-- What each model call used, and the subscriptions' limits as they were
	-- read, at in Unix ms (internal/usage).
	CREATE TABLE usage_calls (id INTEGER PRIMARY KEY, at INTEGER, value TEXT);
	CREATE TABLE usage_limits (id INTEGER PRIMARY KEY, at INTEGER, value TEXT);
	-- Loopy's memory of each exchange (internal/loopy/memory).
	CREATE TABLE loopy_records (id INTEGER PRIMARY KEY, record TEXT UNIQUE, value TEXT);
`}

// ErrNewer is a database written by a later 1loop.
var ErrNewer = errors.New("a newer 1loop wrote it: update this one to open it")

// ErrUnreadable is a database whose content makes no sense.
var ErrUnreadable = errors.New("unreadable")

// DB is an open database. A nil one keeps nothing, for 1loop without a
// folder (tests, the browser client).
type DB struct {
	path  string
	sql   *sql.DB
	write sync.Mutex // one transaction at a time

	// What the last save wrote, to write only what changed.
	saving    sync.Mutex
	seed      maphash.Seed
	complete  bool // every chat of the first save is in
	documents map[string]map[string]uint64
	chats     map[string]*savedChat
	saved     map[pictureText]savedPicture // the pictures the saves took from memory (Saved)
	written   writtenPictures              // those of the transaction under way

	picturesMu sync.Mutex
	pictures   map[string]weak.Pointer[picture] // those something in memory has, by hash
}

// Open opens the database at path, or makes it.
func Open(path string) (*DB, error) {
	path, err := filepath.Abs(path) // SQLite is given a URL below, which starts from the root
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// Made here for its permissions: SQLite gives its own to the files
	// beside it (-wal, -shm).
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	file.Close()
	name := filepath.ToSlash(path)
	if !strings.HasPrefix(name, "/") { // C:/…
		name = "/" + name
	}
	options := url.Values{"_txlock": {"immediate"}, "_pragma": {
		"busy_timeout(10000)", "synchronous(FULL)", "secure_delete(ON)", "journal_size_limit(16777216)", "cache_size(-16384)"}}
	pool, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: name, RawQuery: options.Encode()}).String())
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(1) // each keeps up to 16 MB of pages: the others are for the start
	db := &DB{path: path, sql: pool, seed: maphash.MakeSeed(), documents: map[string]map[string]uint64{}, chats: map[string]*savedChat{}}
	if err := db.prepare(); err != nil {
		pool.Close()
		return nil, err
	}
	return db, nil
}

// prepare makes the tables, or brings an earlier 1loop's up to date.
func (db *DB) prepare() error {
	ctx := context.Background()
	conn, err := db.sql.Conn(ctx) // auto_vacuum counts for the connection that makes the first table
	if err != nil {
		return err
	}
	defer conn.Close()
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return ErrNewer
	}
	if version == 0 {
		if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		return err
	}
	for ; version < schemaVersion; version++ {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(migrations[version]); err == nil {
			_, err = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", version+1))
		}
		if err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database, and folds its journal into it.
func (db *DB) Close() error {
	if db == nil {
		return nil
	}
	return db.sql.Close()
}

// Path is the database's file.
func (db *DB) Path() string { return db.path }

// Write runs change in a transaction, kept whole or not at all.
func (db *DB) Write(change func(tx *sql.Tx) error) error {
	if db == nil {
		return nil
	}
	db.write.Lock()
	defer db.write.Unlock()
	tx, err := db.sql.Begin()
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Read runs a query and gives each of its rows to one.
func (db *DB) Read(one func(rows *sql.Rows) error, query string, args ...any) error {
	if db == nil {
		return nil
	}
	rows, err := db.sql.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := one(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Forget takes what was deleted out of the journal too, where it stays
// until the database takes the journal in.
func (db *DB) Forget() error {
	if db == nil {
		return nil
	}
	db.write.Lock()
	defer db.write.Unlock()
	_, err := db.sql.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

// Damaged says whether err means the file is not a database, or a broken
// one: it cannot be read again later.
func Damaged(err error) bool {
	if errors.Is(err, ErrUnreadable) {
		return true
	}
	var failure interface{ Code() int }
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.Code() & 0xff
	return code == 11 || code == 26 // SQLITE_CORRUPT, SQLITE_NOTADB
}
