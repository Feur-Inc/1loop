// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"1loop/internal/agent"
)

// A state save with 200 chats and a 4,000-row one (#475): ui is what the
// interface's thread does (persist returns once the copies are taken), all
// the whole save, encoding and writing included.
func BenchmarkPerfSave(b *testing.B) {
	ui, _ := perfWindow(b, 4000)
	ui.statePath = filepath.Join(b.TempDir(), "state.json")
	for i := range 200 {
		ui.chats = append(ui.chats, &conversation{ID: fmt.Sprint("c", i), Title: fmt.Sprint("Chat ", i), Items: perfItems(6),
			Config: agent.Config{Workspace: fmt.Sprintf("/tmp/project-%02d", i%30)}})
	}
	b.Run("ui", func(b *testing.B) {
		for range b.N {
			ui.persist(false)
			b.StopTimer()
			for {
				ui.saveLock.Lock()
				done := ui.saveDone == ui.saveCount
				ui.saveLock.Unlock()
				if done {
					break
				}
				time.Sleep(time.Millisecond)
			}
			b.StartTimer()
		}
	})
	b.Run("all", func(b *testing.B) {
		for range b.N {
			ui.persist(true)
		}
	})
}

// A save cut off before its end (the process killed while it writes) leaves
// the last complete state in place, read back whole at the next start: a
// save is one transaction (#475, #648).
func TestSaveCutOffKeepsTheLastState(t *testing.T) {
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.chats = []*conversation{{ID: "a", Title: "Kept", Items: perfItems(40)}}
	ui.persist(true)
	err := ui.db.Write(func(tx *sql.Tx) error {
		tx.Exec("DELETE FROM chats")
		tx.Exec("DELETE FROM chat_rows")
		return errors.New("killed")
	})
	if err == nil {
		t.Fatal("the cut-off save reported no error")
	}
	read := readSaved(ui.statePath)
	if chats := read.state.Chats; read.err != nil || len(chats) != 1 || chats[0].Title != "Kept" || len(chats[0].Items) != 40 {
		t.Fatalf("after a cut-off save: %v, %d chats", read.err, len(chats))
	}
}
