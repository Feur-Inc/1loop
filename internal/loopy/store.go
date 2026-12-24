// SPDX-License-Identifier: MPL-2.0

package loopy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"1loop/internal/store"
)

// State is what Loopy keeps besides its memory and its folder.
type State struct {
	Messages []Message       `json:"messages"`
	Tasks    []Task          `json:"tasks"`
	Routines []Routine       `json:"routines"`
	Links    []AutoLink      `json:"links,omitempty"`
	Rules    []Rule          `json:"rules,omitempty"`
	Accounts []Account       `json:"accounts,omitempty"`
	Settings Settings        `json:"settings"`
	Journal  []Entry         `json:"journal,omitempty"`
	History  json.RawMessage `json:"history,omitempty"` // the agent's own conversation
	Records  map[string]bool `json:"records,omitempty"` // memory records the history still holds
	Session  string          `json:"session,omitempty"` // Claude Code's session
	SeenBy   string          `json:"seenBy,omitempty"`  // the model the history ran with
	// Memory is the facts of earlier versions, moved to the memory.
	Memory []struct {
		Text, Category string
		Pinned         bool
		Time           time.Time `json:"t"`
	} `json:"memory,omitempty"`
}

// Store keeps the state in Loopy's own database, in its folder.
type Store struct {
	mu     sync.Mutex
	saving sync.Mutex // one save at a time, the newest state last
	DB     *store.DB  // its memory is there too
	State
}

// FileName is Loopy's database, in its folder; earlier versions kept its
// state in oldFile.
const FileName, oldFile = "loopy.db", "loopy.json"

// Lives says whether a Loopy was woken in dir before.
func Lives(dir string) bool {
	for _, name := range []string{FileName, oldFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// Open reads the state of the Loopy that lives in dir; nothing there is a
// fresh Loopy. What cannot be read is put aside, never overwritten.
func Open(dir string) (*Store, error) {
	path := filepath.Join(dir, FileName)
	db, err := store.Open(path)
	if store.Damaged(err) {
		if _, err := store.SetBrokenAside(path); err != nil {
			return nil, err
		}
		db, err = store.Open(path)
	}
	if err != nil {
		return nil, fmt.Errorf("Loopy's conversation could not be read: %w", err)
	}
	kept, old := &Store{DB: db}, filepath.Join(dir, oldFile)
	data, err := db.Adopt("loopy", old)
	if err == nil && data != nil {
		err = json.Unmarshal(data, &kept.State)
	}
	var broken *json.SyntaxError
	if errors.As(err, &broken) { // a loopy.json that is not whole
		kept.State = State{}
		err = os.Rename(old, old+".unreadable-"+time.Now().Format("20060102-150405"))
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("Loopy's conversation could not be read: %w", err)
	}
	return kept, nil
}

// Keep is how many messages the conversation keeps; the memory keeps every
// exchange.
const Keep = 2000

// Save writes what changed of the state, whole or not at all.
func (kept *Store) Save() error {
	kept.saving.Lock()
	defer kept.saving.Unlock()
	kept.mu.Lock()
	if n := len(kept.Messages); n > Keep {
		kept.Messages = append([]Message(nil), kept.Messages[n-Keep:]...)
	}
	data, err := json.Marshal(kept.State)
	kept.mu.Unlock()
	if err != nil {
		return err
	}
	return kept.DB.SetDocument("loopy", json.RawMessage(data))
}

// Lock and Unlock guard the state.
func (kept *Store) Lock()   { kept.mu.Lock() }
func (kept *Store) Unlock() { kept.mu.Unlock() }

// NewID is a short random identifier.
func NewID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}
