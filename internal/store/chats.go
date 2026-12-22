// SPDX-License-Identifier: MPL-2.0

package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/maphash"
	"runtime"
	"slices"
	"sync"

	"1loop/internal/core"
)

// State is a save: the documents and every chat, in their order.
type State struct {
	Documents     map[string]any
	Chats         []Chat
	documentsOnly bool
}

// Chat is a chat to save: its JSON without its long lists, and those.
type Chat struct {
	ID    string
	Head  any
	Lists []List
}

// List is one of a chat's long lists.
type List struct {
	Name string
	Len  int
	At   func(i int) any // a pointer to an element, for its fingerprint
	// JSON encodes an element, its pictures kept apart by keep.
	JSON func(i int, keep func([]core.ImagePart) ([]core.ImagePart, error)) ([]byte, error)
}

// ListOf is list as a List; images finds an element's pictures.
func ListOf[T any](name string, list []T, images func(*T) *[]core.ImagePart) List {
	return List{Name: name, Len: len(list), At: func(i int) any { return &list[i] },
		JSON: func(i int, keep func([]core.ImagePart) ([]core.ImagePart, error)) (_ []byte, err error) {
			element := list[i]
			if pictures := images(&element); len(*pictures) > 0 {
				if *pictures, err = keep(*pictures); err != nil {
					return nil, err
				}
			}
			return Encode(&element)
		}}
}

// savedChat is what the database holds of a chat.
type savedChat struct {
	row   int64
	head  uint64
	lists map[string][]uint64
}

// chatChange is what a save changes of a chat.
type chatChange struct {
	key     string
	chat    Chat
	head    []byte // nil when it did not change
	rows    map[string][]int
	shorter []string // lists that lost elements, or are gone
	saved   *savedChat
}

func (change *chatChange) none() bool {
	return change.head == nil && len(change.rows) == 0 && len(change.shorter) == 0
}

const chatsDocument = "chats" // their order, and whether the first save is complete

// Save writes what changed since the last save, in one transaction. The
// first one, which brings in every chat, takes several: a draft typed
// meanwhile does not wait for all of it.
func (db *DB) Save(state State) error {
	if db == nil {
		return nil
	}
	db.saving.Lock()
	defer db.saving.Unlock()
	var changes []*chatChange
	var gone []string
	if !state.documentsOnly {
		order, kept := make([]string, len(state.Chats)), map[string]bool{}
		for i, chat := range state.Chats {
			key := chat.ID
			for n := 2; key == "" || kept[key]; n++ { // never one chat over another
				key = fmt.Sprintf("%s#%d", chat.ID, n)
			}
			order[i], kept[key] = key, true
			change, err := db.chatChange(key, chat)
			if err != nil {
				return err
			}
			if !change.none() {
				changes = append(changes, change)
			}
		}
		for key := range db.chats {
			if !kept[key] {
				gone = append(gone, key)
			}
		}
		documents := map[string]any{chatsDocument: map[string]any{"order": order, "complete": true}}
		for name, v := range state.Documents {
			documents[name] = v
		}
		state.Documents = documents
	}
	var documents []documentChange
	for name, v := range state.Documents {
		change, err := db.documentChange(name, v)
		if err != nil {
			return err
		}
		if len(change.set) > 0 || len(change.gone) > 0 {
			documents = append(documents, change)
		}
	}
	const several = 32 << 20
	for !state.documentsOnly && !db.complete && len(changes) > 0 {
		done, size := 0, 0
		err := db.Write(func(tx *sql.Tx) error {
			for done < len(changes) && size < several {
				written, err := db.writeChat(tx, changes[done], nil)
				if err != nil {
					return err
				}
				size += written
				done++
			}
			return nil
		})
		if err != nil {
			return err
		}
		db.keep(changes[:done])
		changes = changes[done:]
	}
	if len(changes)+len(gone)+len(documents) == 0 {
		return nil
	}
	freed := false
	err := db.Write(func(tx *sql.Tx) error {
		unused := map[string]bool{} // pictures a row no longer shows
		for _, change := range changes {
			if _, err := db.writeChat(tx, change, unused); err != nil {
				return err
			}
		}
		for _, key := range gone {
			row := db.chats[key].row
			if err := deleteRows(tx, unused, "chat = ?", row); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM chats WHERE id = ?", row); err != nil {
				return err
			}
		}
		for hash := range unused {
			if _, err := tx.Exec("DELETE FROM pictures WHERE hash = ? AND NOT EXISTS (SELECT 1 FROM picture_uses WHERE hash = ?)", hash, hash); err != nil {
				return err
			}
		}
		for _, change := range documents {
			if err := change.write(tx); err != nil {
				return err
			}
		}
		freed = len(unused)+len(gone) > 0
		return nil
	})
	if err != nil {
		return err
	}
	db.keep(changes)
	for _, key := range gone {
		delete(db.chats, key)
	}
	for _, change := range documents {
		db.documents[change.name] = change.saved
	}
	if !state.documentsOnly && !db.complete {
		db.complete, freed = true, true
	}
	if freed {
		db.shrink()
	}
	return nil
}

func (db *DB) keep(changes []*chatChange) {
	for _, change := range changes {
		db.chats[change.key] = change.saved
	}
}

// shrink gives the room of what was deleted back to the disk.
func (db *DB) shrink() {
	db.write.Lock()
	defer db.write.Unlock()
	var free int
	if db.sql.QueryRow("PRAGMA freelist_count").Scan(&free) == nil && free > 1024 {
		db.sql.Exec("PRAGMA incremental_vacuum")
	}
	db.sql.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
}

// chatChange compares a chat with what the database holds of it.
func (db *DB) chatChange(key string, chat Chat) (*chatChange, error) {
	head, err := Encode(chat.Head)
	if err != nil {
		return nil, err
	}
	before := db.chats[key]
	if before == nil {
		before = &savedChat{}
	}
	change := &chatChange{key: key, chat: chat, rows: map[string][]int{},
		saved: &savedChat{row: before.row, head: maphash.Bytes(db.seed, head), lists: map[string][]uint64{}}}
	if before.row == 0 || before.head != change.saved.head {
		change.head = head
	}
	for _, list := range chat.Lists {
		last := before.lists[list.Name]
		sums := make([]uint64, list.Len)
		var changed []int
		for i := range sums {
			if sums[i] = db.hash(list.At(i)); i >= len(last) || last[i] != sums[i] {
				changed = append(changed, i)
			}
		}
		change.saved.lists[list.Name] = sums
		if len(changed) > 0 {
			change.rows[list.Name] = changed
		}
		if len(last) > len(sums) {
			change.shorter = append(change.shorter, list.Name)
		}
	}
	for name := range before.lists {
		if _, ok := change.saved.lists[name]; !ok {
			change.shorter = append(change.shorter, name)
		}
	}
	return change, nil
}

// writeChat writes a chat's changes, and says how much that was. unused
// takes the pictures its replaced rows showed.
func (db *DB) writeChat(tx *sql.Tx, change *chatChange, unused map[string]bool) (size int, err error) {
	saved := change.saved
	switch {
	case saved.row == 0:
		result, err := tx.Exec("INSERT INTO chats (chat, head) VALUES (?, ?)", change.key, string(change.head))
		if err != nil {
			return 0, err
		}
		if saved.row, err = result.LastInsertId(); err != nil {
			return 0, err
		}
	case change.head != nil:
		if _, err := tx.Exec("UPDATE chats SET head = ? WHERE id = ?", string(change.head), saved.row); err != nil {
			return 0, err
		}
	}
	size = len(change.head)
	for _, name := range change.shorter {
		if err := deleteRows(tx, unused, "chat = ? AND list = ? AND position >= ?", saved.row, name, len(saved.lists[name])); err != nil {
			return size, err
		}
	}
	insert, err := tx.Prepare("INSERT INTO chat_rows (chat, list, position, value) VALUES (?, ?, ?, ?)")
	if err != nil {
		return size, err
	}
	defer insert.Close()
	for _, list := range change.chat.Lists {
		changed := change.rows[list.Name]
		if len(changed) == 0 {
			continue
		}
		if err := deletePlaces(tx, unused, saved.row, list.Name, changed); err != nil {
			return size, err
		}
		for _, i := range changed {
			var shown []string
			value, err := list.JSON(i, func(images []core.ImagePart) ([]core.ImagePart, error) {
				kept, hashes, written, err := keepPictures(tx, images)
				shown, size = hashes, size+written
				return kept, err
			})
			if err != nil {
				return size, err
			}
			result, err := insert.Exec(saved.row, list.Name, i, string(value))
			if err != nil {
				return size, err
			}
			size += len(value)
			if len(shown) == 0 {
				continue
			}
			row, err := result.LastInsertId()
			if err != nil {
				return size, err
			}
			for _, hash := range shown {
				if _, err := tx.Exec("INSERT OR IGNORE INTO picture_uses (row, hash) VALUES (?, ?)", row, hash); err != nil {
					return size, err
				}
			}
		}
	}
	return size, nil
}

// deletePlaces deletes the rows at places, one range for those that follow
// each other.
func deletePlaces(tx *sql.Tx, unused map[string]bool, chat int64, list string, places []int) error {
	for at := 0; at < len(places); {
		end := at + 1
		for end < len(places) && places[end] == places[end-1]+1 {
			end++
		}
		if err := deleteRows(tx, unused, "chat = ? AND list = ? AND position BETWEEN ? AND ?", chat, list, places[at], places[end-1]); err != nil {
			return err
		}
		at = end
	}
	return nil
}

// deleteRows deletes the chats' rows where says, and notes in unused the
// pictures they showed.
func deleteRows(tx *sql.Tx, unused map[string]bool, where string, args ...any) error {
	rows, err := tx.Query("DELETE FROM picture_uses WHERE row IN (SELECT id FROM chat_rows WHERE "+where+") RETURNING hash", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return err
		}
		if unused != nil {
			unused[hash] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM chat_rows WHERE "+where, args...)
	return err
}

// smallPicture is the size, in base64, under which a picture stays in its
// row.
const smallPicture = 1024

// keepPictures stores a row's pictures and gives what the row says of them.
func keepPictures(tx *sql.Tx, images []core.ImagePart) (out []core.ImagePart, hashes []string, size int, err error) {
	out = slices.Clone(images)
	for i, image := range images {
		if len(image.Data) < smallPicture {
			if image.Blob != "" {
				hashes = append(hashes, image.Blob) // one that could not be read
			}
			continue
		}
		sum := sha256.Sum256([]byte(image.Data))
		hash := hex.EncodeToString(sum[:])
		var known int
		if err := tx.QueryRow("SELECT count(*) FROM pictures WHERE hash = ?", hash).Scan(&known); err != nil {
			return nil, nil, size, err
		}
		if known == 0 {
			// Its bytes, a quarter less than their base64, when that gives
			// the same base64 back.
			data, err := base64.StdEncoding.DecodeString(image.Data)
			encoded := err == nil && base64.StdEncoding.EncodeToString(data) == image.Data
			if !encoded {
				data = []byte(image.Data)
			}
			if _, err := tx.Exec("INSERT INTO pictures (hash, base64, data) VALUES (?, ?, ?)", hash, encoded, data); err != nil {
				return nil, nil, size, err
			}
			size += len(data)
		}
		out[i] = core.ImagePart{Mime: image.Mime, Blob: hash}
		hashes = append(hashes, hash)
	}
	return out, hashes, size, nil
}

// Stored is a chat as the database holds it.
type Stored struct {
	ID, Head string
	Lists    map[string][][]byte
	// Pictures puts back the pictures keepPictures took out.
	Pictures func([]core.ImagePart)
}

// Elements decodes one of the chat's lists.
func Elements[T any](stored *Stored, name string, images func(*T) *[]core.ImagePart) ([]T, error) {
	list := make([]T, len(stored.Lists[name]))
	for i, value := range stored.Lists[name] {
		if err := json.Unmarshal(value, &list[i]); err != nil {
			return nil, fmt.Errorf("chat %s, %s %d: %w", stored.ID, name, i, err)
		}
		stored.Pictures(*images(&list[i]))
	}
	return list, nil
}

// Chats reads every chat, in order, decoding several at once. read also
// gives each as a save would, which the next save starts from. ok is false
// for a database no save has filled yet.
func Chats[T any](db *DB, read func(*Stored) (T, Chat, error)) (chats []T, ok bool, err error) {
	if db == nil {
		return nil, false, nil
	}
	data, err := db.Document(chatsDocument)
	if err != nil {
		return nil, false, err
	}
	var kept struct {
		Order    []string
		Complete bool
	}
	if data != nil {
		if err := json.Unmarshal(data, &kept); err != nil {
			return nil, false, fmt.Errorf("%w: %w", ErrUnreadable, err)
		}
	}
	db.saving.Lock()
	defer db.saving.Unlock()
	if !kept.Complete { // a first save cut off: it starts again
		return nil, false, db.Write(func(tx *sql.Tx) error {
			for _, table := range []string{"chats", "chat_rows", "pictures", "picture_uses"} {
				if _, err := tx.Exec("DELETE FROM " + table); err != nil {
					return err
				}
			}
			return nil
		})
	}
	type found struct {
		row    int64
		stored *Stored
	}
	pictures := &pictureReader{db: db, known: map[string]func() (string, error){}}
	var all []found
	err = db.Read(func(rows *sql.Rows) error {
		one := found{stored: &Stored{Lists: map[string][][]byte{}, Pictures: pictures.fill}}
		all = append(all, one)
		return rows.Scan(&all[len(all)-1].row, &one.stored.ID, &one.stored.Head)
	}, "SELECT id, chat, head FROM chats ORDER BY id")
	if err != nil {
		return nil, false, err
	}
	byKey, saved, failures := make(map[string]T, len(all)), map[string]*savedChat{}, []error{}
	var decoded sync.Mutex
	var working sync.WaitGroup
	room := make(chan struct{}, min(max(runtime.GOMAXPROCS(0), 2), 8))
	decode := func(one found) {
		room <- struct{}{}
		working.Add(1)
		go func() {
			defer func() { <-room; working.Done() }()
			chat, asSaved, err := read(one.stored)
			held := &savedChat{row: one.row, head: maphash.String(db.seed, one.stored.Head), lists: map[string][]uint64{}}
			if err == nil {
				for _, list := range asSaved.Lists {
					sums := make([]uint64, list.Len)
					for i := range sums {
						sums[i] = db.hash(list.At(i))
					}
					held.lists[list.Name] = sums
				}
				for name := range one.stored.Lists {
					if _, ok := held.lists[name]; !ok {
						held.lists[name] = nil // the next save takes it away
					}
				}
			}
			decoded.Lock()
			defer decoded.Unlock()
			if err != nil {
				failures = append(failures, fmt.Errorf("%w: %w", ErrUnreadable, err))
				return
			}
			byKey[one.stored.ID], saved[one.stored.ID] = chat, held
		}()
	}
	next := 0
	err = db.Read(func(rows *sql.Rows) error {
		var row int64
		var list string
		var value []byte
		if err := rows.Scan(&row, &list, &value); err != nil {
			return err
		}
		for next < len(all) && all[next].row < row { // it has all its rows
			decode(all[next])
			next++
		}
		if next < len(all) && all[next].row == row {
			lists := all[next].stored.Lists
			lists[list] = append(lists[list], value)
		}
		return nil
	}, "SELECT chat, list, value FROM chat_rows ORDER BY chat, list, position")
	for ; err == nil && next < len(all); next++ {
		decode(all[next])
	}
	working.Wait()
	if err == nil && len(failures) > 0 {
		err = failures[0]
	}
	if err != nil {
		return nil, false, err
	}
	db.chats, db.complete = saved, true
	for _, key := range kept.Order {
		if chat, ok := byKey[key]; ok {
			chats = append(chats, chat)
			delete(byKey, key)
		}
	}
	for _, one := range all { // none is left out
		if chat, ok := byKey[one.stored.ID]; ok {
			chats = append(chats, chat)
		}
	}
	return chats, true, nil
}

// pictureReader reads each picture once: the rows that show it share it.
type pictureReader struct {
	db    *DB
	mu    sync.Mutex
	known map[string]func() (string, error)
}

func (reader *pictureReader) fill(images []core.ImagePart) {
	for i := range images {
		hash := images[i].Blob
		if hash == "" || images[i].Data != "" {
			continue
		}
		reader.mu.Lock()
		read := reader.known[hash]
		if read == nil {
			read = sync.OnceValues(func() (string, error) {
				var encoded bool
				var data []byte
				if err := reader.db.sql.QueryRow("SELECT base64, data FROM pictures WHERE hash = ?", hash).Scan(&encoded, &data); err != nil {
					return "", err
				}
				if encoded {
					return base64.StdEncoding.EncodeToString(data), nil
				}
				return string(data), nil
			})
			reader.known[hash] = read
		}
		reader.mu.Unlock()
		if data, err := read(); err == nil {
			images[i].Data, images[i].Blob = data, ""
		}
	}
}
