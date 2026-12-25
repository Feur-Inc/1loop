// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"1loop/internal/core"
	"1loop/internal/store"
)

type storedTestChat struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	History  []Message     `json:"history"`
	Items    []ChatItem    `json:"items"`
	Versions []ChatVersion `json:"versions,omitempty"`
}

func (chat storedTestChat) stored() store.Chat {
	return StoredChat(chat.ID, &chat, &chat.History, &chat.Items, &chat.Versions)
}

func openTestStore(t *testing.T, path string) *store.DB {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func readTestChats(t *testing.T, db *store.DB) []storedTestChat {
	t.Helper()
	chats, _, err := store.Chats(db, func(stored *store.Stored) (storedTestChat, store.Chat, error) {
		var chat storedTestChat
		err := ReadStoredChat(stored, &chat, &chat.History, &chat.Items, &chat.Versions)
		asSaved := chat.stored()
		return chat, asSaved, err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range chats {
		chats[i].Versions = ExpandVersions(chats[i].Versions, chats[i].History, chats[i].Items)
	}
	return chats
}

// inMemory reads the pictures left in the database.
func inMemory(history []Message, items []ChatItem) {
	read := func(images []core.ImagePart) {
		for i, image := range images {
			images[i] = core.ImagePart{Mime: image.Mime, Data: image.Base64()}
		}
	}
	for i := range history {
		read(history[i].Images)
	}
	for i := range items {
		read(items[i].Images)
	}
}

// count is a query's number.
func count(t *testing.T, db *store.DB, query string) (n int) {
	t.Helper()
	if err := db.Read(func(rows *sql.Rows) error { return rows.Scan(&n) }, query); err != nil {
		t.Fatal(err)
	}
	return n
}

// Chats come back from the database as they were saved, whatever was
// changed, added or taken away between two saves, and each save writes the
// rows that changed only (#648).
func TestChatsInTheDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "1loop.db")
	picture := func(n int) core.ImagePart {
		return core.ImagePart{Mime: "image/png", Data: base64.StdEncoding.EncodeToString([]byte(strings.Repeat(fmt.Sprint("picture", n), 200)))}
	}
	odd := core.ImagePart{Mime: "image/png", Data: strings.Repeat("not base64 ", 200)}
	cached := 3
	long := &storedTestChat{ID: "long", Title: "Long <&>", History: []Message{}, Items: []ChatItem{}}
	for i := range 50 {
		long.History = append(long.History, Message{Role: "user", Content: fmt.Sprint("question ", i), CachedTokens: &cached,
			Responses: []json.RawMessage{json.RawMessage(`{"a":1}`)}, ReasoningDetails: []map[string]any{{"text": "why", "n": 1.5}}})
		long.Items = append(long.Items, ChatItem{ID: fmt.Sprint("i", i), Kind: "user", Text: fmt.Sprint("question ", i)})
	}
	long.History[3].Images, long.Items[3].Images = []core.ImagePart{picture(1), odd}, []core.ImagePart{picture(1), odd}
	other := &storedTestChat{ID: "other", History: []Message{{Role: "user", Content: "hello"}}, Items: []ChatItem{}}
	same := &storedTestChat{ID: "other", Title: "Same ID", History: []Message{}, Items: []ChatItem{}}
	chats := []*storedTestChat{long, other, same}

	db := openTestStore(t, path)
	save := func(step string, want int) {
		t.Helper()
		before := count(t, db, "SELECT ifnull(max(id),0) FROM chat_rows")
		state := store.State{Documents: map[string]any{"settings": map[string]any{"theme": "dark"}}}
		for _, chat := range chats {
			state.Chats = append(state.Chats, chat.stored())
		}
		if err := db.Save(state); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if written := count(t, db, fmt.Sprintf("SELECT count(*) FROM chat_rows WHERE id > %d", before)); want >= 0 && written != want {
			t.Errorf("%s: %d rows written, want %d", step, written, want)
		}
		reopened := openTestStore(t, path)
		got := readTestChats(t, reopened)
		if len(got) != len(chats) {
			t.Fatalf("%s: %d chats, want %d", step, len(got), len(chats))
		}
		for i, chat := range chats {
			inMemory(got[i].History, got[i].Items)
			for _, version := range got[i].Versions {
				if version.Snapshot != nil {
					inMemory(version.Snapshot.History, version.Snapshot.Items)
				}
			}
			if !reflect.DeepEqual(got[i], *chat) {
				t.Errorf("%s: chat %d\ngot  %+v\nwant %+v", step, i, got[i], *chat)
			}
		}
		reopened.Close()
	}
	save("the first save", 101)
	if count(t, db, "SELECT count(*) FROM pictures") != 2 {
		t.Error("a picture shown twice is not kept once")
	}
	save("nothing changed", 0)
	long.Items[10].Text = "edited"
	save("one row edited", 1)
	long.Items = append(long.Items, ChatItem{Kind: "assistant", Text: "answer"})
	long.Title = "Renamed"
	save("one row added", 1)
	long.Items[3].Images[0] = picture(2) // in place, as nothing should: seen all the same
	save("a picture changed", 1)
	long.History = append([]Message{{Role: "system", Content: "summary"}}, long.History[40:]...) // compacted
	save("compacted", 11)
	if n := count(t, db, "SELECT count(*) FROM pictures"); n != 2 {
		t.Errorf("%d pictures kept, want those still shown (2)", n)
	}
	state := VersionState{History: long.History, Items: long.Items}
	state.ForkMessage(20, false)
	long.History, long.Items, long.Versions = state.History, state.Items, state.Versions
	save("another version", -1)
	save("another version, again", 0)
	chats = []*storedTestChat{other, long}
	save("one deleted, the others in another order", 0)
	chats = []*storedTestChat{other}
	save("the pictures' chat deleted", 0)
	if n := count(t, db, "SELECT (SELECT count(*) FROM pictures) + (SELECT count(*) FROM picture_uses) + count(*) FROM chat_rows"); n != 1 {
		t.Errorf("%d rows and pictures left, want 1", n)
	}
}
