// SPDX-License-Identifier: MPL-2.0

package server

// The chats and paired devices in the database (internal/store, #648).
// Earlier versions kept them in state.json: read once, then put aside.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/store"
)

// openState opens the database and reads it, moving the chats of an earlier
// version's state.json into it first.
func (server *headlessServer) openState() (chats []*serverChat, devices []remoteapi.PairedDevice, err error) {
	store.Clean(server.dir)
	file, old := filepath.Join(server.dir, store.FileName), filepath.Join(server.dir, "state.json")
	if server.db, err = store.Open(file); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	defer func() {
		if err != nil {
			server.db.Close()
		}
	}()
	chats, found, err := store.Chats(server.db, func(stored *store.Stored) (*serverChat, store.Chat, error) {
		chat := &serverChat{}
		if err := agent.ReadStoredChat(stored, chat, &chat.History, &chat.Items, &chat.Versions); err != nil {
			return nil, store.Chat{}, err
		}
		return chat, chat.stored(), nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	paired, err := server.db.Document("server")
	if err == nil && paired != nil {
		err = json.Unmarshal(paired, &serverDocument{&devices})
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	if store.Moved(old) {
		return chats, devices, nil
	}
	older, olderDevices, err := readServerState(old)
	if os.IsNotExist(err) {
		return chats, devices, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", old, err)
	}
	// What an earlier 1loop added to a state.json of its own, when one ran
	// after the move, joins the rest.
	known := map[string]bool{}
	for _, chat := range chats {
		known[chat.ID] = true
	}
	for _, chat := range older {
		if chat != nil && !(found && known[chat.ID]) {
			chats = append(chats, chat)
		}
	}
	for _, device := range devices {
		known[device.TokenHash] = true
	}
	for _, device := range olderDevices {
		if !known[device.TokenHash] {
			devices = append(devices, device)
		}
	}
	return chats, devices, server.writeState(chats, devices)
}

type serverDocument struct {
	Devices *[]remoteapi.PairedDevice `json:"devices"`
}

// stored is the chat as the database keeps it.
func (chat *serverChat) stored() store.Chat {
	head := *chat
	return agent.StoredChat(chat.ID, &head, &head.History, &head.Items, &head.Versions)
}

// writeState writes what changed since the last save. The caller holds
// saveLock, but when the server starts.
func (server *headlessServer) writeState(chats []*serverChat, devices []remoteapi.PairedDevice) error {
	state := store.State{Documents: map[string]any{"server": serverDocument{&devices}}, Chats: make([]store.Chat, len(chats))}
	for i, chat := range chats {
		state.Chats[i] = chat.stored()
	}
	if err := server.db.Save(state); err != nil || server.stateMoved {
		return err
	}
	if err := store.RetireState(filepath.Join(server.dir, "state.json")); err != nil {
		return err
	}
	server.stateMoved = true
	return nil
}
