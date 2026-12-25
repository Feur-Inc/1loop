// SPDX-License-Identifier: MPL-2.0

package ui

// The chats and settings in the database (internal/store, #648). statePath
// is still state.json's, where earlier versions kept them: read once, then
// put aside.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"1loop/internal/agent"
	"1loop/internal/store"
)

// savedRead is what 1loop starts from.
type savedRead struct {
	state savedState
	db    *store.DB
	err   error // os.ErrNotExist on a first launch
	// fromFile: state.json, or a part of it, is still to be moved to the
	// database; err is then what is wrong with that file.
	fromFile bool
}

// readSaved opens the database and reads the chats and settings, the long
// part of loading them: it touches nothing else, so it can run while the
// window is being created.
func readSaved(path string) (read savedRead) {
	dir := filepath.Dir(path)
	store.Clean(dir)
	if read.db, read.err = store.Open(filepath.Join(dir, store.FileName)); read.err != nil {
		return read
	}
	chats, found, err := store.Chats(read.db, readStoredConversation)
	if err != nil {
		read.err = err
		return read
	}
	if store.Moved(path) {
		if !found {
			read.err = os.ErrNotExist // the user removed the database to start afresh
		}
	} else if older, err := readSavedState(path); !found {
		read.state, read.err, read.fromFile = older, err, true
	} else if err == nil {
		// An earlier 1loop ran after the move, and started a new state.json.
		known := map[string]bool{}
		for _, chat := range chats {
			known[chat.ID] = true
		}
		for _, chat := range older.Chats {
			if chat != nil && !known[chat.ID] {
				chats = append(chats, chat)
			}
		}
		read.fromFile = true
	}
	if !found {
		return read
	}
	settings, err := read.db.Document("settings")
	if err == nil && settings != nil {
		if err = json.Unmarshal(settings, &read.state); err != nil {
			err = fmt.Errorf("%w: %w", store.ErrUnreadable, err)
		}
	}
	if err != nil {
		read.err, read.fromFile = err, false
	}
	read.state.Chats = chats
	return read
}

func readStoredConversation(stored *store.Stored) (*conversation, store.Chat, error) {
	chat := &conversation{}
	if err := agent.ReadStoredChat(stored, chat, &chat.History, &chat.Items, &chat.Versions); err != nil {
		return nil, store.Chat{}, err
	}
	return chat, chat.stored(), nil
}

// stored is the chat as the database keeps it.
func (chat *conversation) stored() store.Chat {
	head := *chat
	return agent.StoredChat(chat.ID, &head, &head.History, &head.Items, &head.Versions)
}

// writeState writes what changed of the settings, encoded, and the chats.
// The caller holds saveLock.
func (app *desktopApp) writeState(settings []byte, chats []*conversation) (err error) {
	if app.db == nil {
		if app.db, err = store.Open(filepath.Join(filepath.Dir(app.statePath), store.FileName)); err != nil {
			return err
		}
	}
	state := store.State{Documents: map[string]any{"settings": json.RawMessage(settings)}, Chats: make([]store.Chat, len(chats))}
	for i, chat := range chats {
		state.Chats[i] = chat.stored()
	}
	if err := app.db.Save(state); err != nil || app.stateMoved {
		return err
	}
	if err := store.RetireState(app.statePath); err != nil {
		return err
	}
	app.stateMoved = true
	return nil
}

// releasePictures leaves to the database the pictures it now has, which the
// chats kept in memory until 1loop quit.
func (ui *desktopUI) releasePictures() {
	if ui.db == nil {
		return
	}
	chats := make([]agent.ChatPictures, len(ui.chats))
	for i, chat := range ui.chats {
		chats[i] = agent.ChatPictures{Running: chat.run != nil, History: &chat.History, Items: chat.Items, Versions: chat.Versions}
	}
	agent.ReleasePictures(&ui.savedPictures, ui.db, chats)
}

// databaseProblem says why the database could not be read, and what became
// of it: a broken one is put aside, so that 1loop starts empty rather than
// not at all; any other is left as it is, and nothing is saved.
func (ui *desktopUI) databaseProblem(read savedRead) {
	path := filepath.Join(filepath.Dir(ui.statePath), store.FileName)
	read.db.Close()
	ui.db = nil
	if store.Damaged(read.err) {
		if broken, err := store.SetBrokenAside(path); err == nil {
			ui.stateProblem = fmt.Sprintf("1loop could not read its saved chats and settings (%v). The file was kept as %s and 1loop starts empty.", read.err, broken)
			ui.db, _ = store.Open(path)
			return
		}
	}
	ui.stateBlocked = true
	ui.stateProblem = fmt.Sprintf("1loop could not open %s (%v). It starts empty and saves nothing until it is restarted, so the file stays as it is.", path, read.err)
}

// isNotExist: a first launch, not a problem.
func isNotExist(err error) bool { return errors.Is(err, os.ErrNotExist) }
