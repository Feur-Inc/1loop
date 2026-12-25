// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"1loop/internal/core"
	"1loop/internal/store"
)

func testPicture(text string) core.ImagePart {
	return core.ImagePart{Mime: "image/png", Data: base64.StdEncoding.EncodeToString([]byte(strings.Repeat(text, 500)))}
}

func saveTestChats(t *testing.T, db *store.DB, chats ...storedTestChat) {
	t.Helper()
	state := store.State{Chats: []store.Chat{}}
	for _, chat := range chats {
		state.Chats = append(state.Chats, chat.stored())
	}
	if err := db.Save(state); err != nil {
		t.Fatal(err)
	}
}

// A chat's pictures stay in the database, and are the same everywhere they
// are read: shown, sent, exported, or saved into another database.
func TestPicturesStayInTheDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "1loop.db")
	one, odd := testPicture("one"), core.ImagePart{Mime: "image/png", Data: strings.Repeat("not base64 ", 200)}
	chat := storedTestChat{ID: "a", History: []Message{{Role: "user", Images: []core.ImagePart{one, odd}}}, Items: []ChatItem{{Kind: "user", Images: []core.ImagePart{one, odd}}}}
	db := openTestStore(t, path)
	saveTestChats(t, db, chat)
	db.Close()

	db = openTestStore(t, path)
	read := readTestChats(t, db)[0]
	for i, want := range []core.ImagePart{one, odd} {
		got := read.Items[0].Images[i]
		if got.Data != "" || got.From() == nil {
			t.Fatal("the picture is in memory")
		}
		if got.Base64() != want.Data || got.Hash() != want.Hash() {
			t.Errorf("picture %d is another", i)
		}
		if a, b := core.SamePictures([]core.ImagePart{got}, []core.ImagePart{want}), core.SamePictures([]core.ImagePart{want}, []core.ImagePart{got}); !a || !b {
			t.Errorf("picture %d is not the same as in memory", i)
		}
	}
	if core.SamePictures(read.Items[0].Images[:1], []core.ImagePart{testPicture("two")}) {
		t.Error("another picture is taken for it")
	}
	if data, err := read.Items[0].Images[0].Bytes(); err != nil || string(data) != strings.Repeat("one", 500) {
		t.Errorf("its bytes: %v", err)
	}
	before, _ := json.Marshal(chat)
	after, _ := json.Marshal(read)
	if string(before) != string(after) {
		t.Error("exported, the chat is not what it was")
	}

	other := openTestStore(t, filepath.Join(t.TempDir(), "other.db"))
	saveTestChats(t, other, read)
	db.Close()
	if moved := readTestChats(t, other)[0]; moved.Items[0].Images[0].Base64() != one.Data || moved.Items[0].Images[1].Base64() != odd.Data {
		t.Error("the pictures did not follow the chat into another database")
	}
}

// A picture deleted while something still has it is not lost.
func TestADeletedPictureStillHad(t *testing.T) {
	db := openTestStore(t, filepath.Join(t.TempDir(), "1loop.db"))
	one := testPicture("one")
	chat := storedTestChat{ID: "a", Items: []ChatItem{{Kind: "user", Text: "look", Images: []core.ImagePart{one}}}}
	saveTestChats(t, db, chat)
	chat = readTestChats(t, db)[0]
	undo := chat.Items
	chat.Items = nil
	saveTestChats(t, db, chat)
	if n := count(t, db, "SELECT count(*) FROM pictures"); n != 0 {
		t.Fatalf("%d pictures left on the disk", n)
	}
	if undo[0].Images[0].Base64() != one.Data {
		t.Fatal("the picture is lost")
	}
	chat.Items = undo
	saveTestChats(t, db, chat)
	if n := count(t, db, "SELECT count(*) FROM pictures"); n != 1 {
		t.Fatalf("%d pictures once it is back", n)
	}
	if again := readTestChats(t, db)[0]; again.Items[0].Images[0].Base64() != one.Data {
		t.Fatal("the picture came back empty")
	}
	if undo[0].Images[0].Base64() != one.Data {
		t.Fatal("the picture put back cannot be read")
	}
	// In another chat, and again after that one goes.
	other := storedTestChat{ID: "b", Items: undo}
	saveTestChats(t, db, chat, other)
	saveTestChats(t, db, other)
	if again := readTestChats(t, db)[0]; again.ID != "b" || again.Items[0].Images[0].Base64() != one.Data {
		t.Fatal("the picture went with the other chat")
	}
}

// A save that fails leaves the pictures in memory: the database has not got
// them.
func TestAFailedSaveKeepsThePictures(t *testing.T) {
	db := openTestStore(t, filepath.Join(t.TempDir(), "1loop.db"))
	saveTestChats(t, db, storedTestChat{ID: "z"}) // the next one is a single transaction
	one := testPicture("one")
	chat := storedTestChat{ID: "a", Items: []ChatItem{{Images: []core.ImagePart{one}}}}
	var saved store.Saved
	release := func() { ReleasePictures(&saved, db, []ChatPictures{{History: &chat.History, Items: chat.Items}}) }

	failing := func(statement string) {
		t.Helper()
		if err := db.Write(func(tx *sql.Tx) error { _, err := tx.Exec(statement); return err }); err != nil {
			t.Fatal(err)
		}
	}
	failing("CREATE TRIGGER full BEFORE INSERT ON documents BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	state := store.State{Chats: []store.Chat{chat.stored()}, Documents: map[string]any{"new": map[string]any{"a": 1}}}
	if db.Save(state) == nil {
		t.Fatal("the save did not fail")
	}
	release()
	if chat.Items[0].Images[0].Data != one.Data || saved.Has() {
		t.Fatal("the picture left the memory, and is nowhere")
	}
	failing("DROP TRIGGER full")
	if err := db.Save(state); err != nil {
		t.Fatal(err)
	}
	release()
	if image := chat.Items[0].Images[0]; image.Data != "" || image.Base64() != one.Data {
		t.Error("the save that worked did not take the picture")
	}
}

// Wherever each is kept, the same picture is the same.
func TestSamePicturesFromTwoPlaces(t *testing.T) {
	one := testPicture("one")
	sum := one.Hash()
	hash := hex.EncodeToString(sum[:])
	bare := core.ImagePart{Mime: one.Mime, Blob: hash}
	stored := core.StoredPicture(one.Mime, hash, nowhere{})
	both := one
	both.Blob = hash
	for i, pair := range [][2]core.ImagePart{{bare, stored}, {one, both}, {one, stored}, {both, bare}} {
		if !core.SamePictures(pair[:1], pair[1:]) || !core.SamePictures(pair[1:], pair[:1]) {
			t.Errorf("pair %d differs", i)
		}
	}
	if core.SamePictures([]core.ImagePart{one}, []core.ImagePart{testPicture("two")}) {
		t.Error("two pictures are the same")
	}
}

type nowhere struct{}

func (nowhere) Picture(string) ([]byte, string, error) { return nil, "", sql.ErrNoRows }

// Once saved, a picture leaves the memory, but a running chat's.
func TestSavedPicturesLeaveTheMemory(t *testing.T) {
	db := openTestStore(t, filepath.Join(t.TempDir(), "1loop.db"))
	one, two := testPicture("one"), testPicture("two")
	idle := storedTestChat{ID: "a", History: []Message{{Role: "user", Images: []core.ImagePart{one}}}, Items: []ChatItem{{Images: []core.ImagePart{one, two}}}}
	idle.Versions = []ChatVersion{{ID: "v", Snapshot: &VersionSnapshot{History: []Message{{Role: "user", Content: "before", Images: []core.ImagePart{two}}}, Items: []ChatItem{{Text: "before", Images: []core.ImagePart{two}}}}}}
	busy := storedTestChat{ID: "b", Items: []ChatItem{{Images: []core.ImagePart{two}}}}
	history, version := idle.History, idle.Versions[0].Snapshot
	want, _ := json.Marshal(idle)

	var saved store.Saved
	release := func(running bool) {
		ReleasePictures(&saved, db, []ChatPictures{
			{History: &idle.History, Items: idle.Items, Versions: idle.Versions},
			{Running: running, History: &busy.History, Items: busy.Items}})
	}
	saveTestChats(t, db, idle, busy)
	release(true)
	for _, images := range [][]core.ImagePart{idle.History[0].Images, idle.Items[0].Images, idle.Versions[0].Snapshot.History[0].Images, idle.Versions[0].Snapshot.Items[0].Images} {
		for _, image := range images {
			if image.Data != "" {
				t.Fatal("a saved picture is still in memory")
			}
		}
	}
	if history[0].Images[0].Data == "" || version.History[0].Images[0].Data == "" || version.Items[0].Images[0].Data == "" {
		t.Error("changed what something may still read")
	}
	if got, _ := json.Marshal(idle); string(got) != string(want) {
		t.Error("the chat is not what it was")
	}
	if busy.Items[0].Images[0].Data == "" {
		t.Error("a running chat's picture was taken")
	}
	release(false)
	if busy.Items[0].Images[0].Data != "" || saved.Has() {
		t.Error("the picture stays once the chat is done")
	}
	saveTestChats(t, db, idle, busy)
	if n := count(t, db, "SELECT count(*) FROM pictures"); n != 2 {
		t.Errorf("%d pictures after the next save", n)
	}
	for _, chat := range readTestChats(t, db) {
		if chat.Items[0].Images[len(chat.Items[0].Images)-1].Base64() != two.Data {
			t.Error("lost by the next save")
		}
	}
	runtime.KeepAlive(saved)
}
