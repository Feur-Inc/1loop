// SPDX-License-Identifier: MPL-2.0

package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"os"
)

// Encode is v's JSON, its <, > and & as they are.
func Encode(v any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'}), nil
}

// Document reads the JSON object kept under name, nil when there is none.
func (db *DB) Document(name string) ([]byte, error) {
	if db == nil {
		return nil, nil
	}
	fields, saved := map[string]json.RawMessage{}, map[string]uint64{}
	err := db.Read(func(rows *sql.Rows) error {
		var field string
		var value []byte
		if err := rows.Scan(&field, &value); err != nil {
			return err
		}
		fields[field], saved[field] = value, maphash.Bytes(db.seed, value)
		return nil
	}, "SELECT name, value FROM documents WHERE document = ?", name)
	if err != nil || len(fields) == 0 {
		return nil, err
	}
	db.saving.Lock()
	db.documents[name] = saved
	db.saving.Unlock()
	return json.Marshal(fields)
}

// SetDocument keeps v, a JSON object, under name.
func (db *DB) SetDocument(name string, v any) error {
	if db == nil {
		return nil
	}
	return db.Save(State{Documents: map[string]any{name: v}, documentsOnly: true})
}

// documentChange is what a save changes of a document.
type documentChange struct {
	name  string
	set   map[string][]byte
	gone  []string
	saved map[string]uint64
}

func (db *DB) documentChange(name string, v any) (change documentChange, err error) {
	data, err := Encode(v)
	if err != nil {
		return change, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return change, fmt.Errorf("%s is not a JSON object: %w", name, err)
	}
	change = documentChange{name: name, set: map[string][]byte{}, saved: map[string]uint64{}}
	before := db.documents[name]
	for field, value := range fields {
		sum := maphash.Bytes(db.seed, value)
		change.saved[field] = sum
		if last, ok := before[field]; !ok || last != sum {
			change.set[field] = value
		}
	}
	for field := range before {
		if _, ok := fields[field]; !ok {
			change.gone = append(change.gone, field)
		}
	}
	return change, nil
}

func (change documentChange) write(tx *sql.Tx) error {
	for field, value := range change.set {
		if _, err := tx.Exec("INSERT OR REPLACE INTO documents (document, name, value) VALUES (?, ?, ?)", change.name, field, string(value)); err != nil {
			return err
		}
	}
	for _, field := range change.gone {
		if _, err := tx.Exec("DELETE FROM documents WHERE document = ? AND name = ?", change.name, field); err != nil {
			return err
		}
	}
	return nil
}

// Adopt is Document for what earlier versions kept in a file of its own: it
// is read once, and deleted once the database has it.
func (db *DB) Adopt(name, path string) ([]byte, error) {
	if db == nil {
		return nil, nil
	}
	if data, err := db.Document(name); err != nil || data != nil {
		return data, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := db.SetDocument(name, json.RawMessage(data)); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return data, os.Remove(path)
}
