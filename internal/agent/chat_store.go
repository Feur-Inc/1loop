// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"encoding/json"
	"strings"

	"1loop/internal/core"
	"1loop/internal/store"
)

// A chat in the database (internal/store): the desktop's and the server's
// have the same long lists, kept one row for each message.

func messageImages(m *Message) *[]core.ImagePart  { return &m.Images }
func itemImages(item *ChatItem) *[]core.ImagePart { return &item.Images }

// StoredChat is chat, a pointer to the caller's own copy, as the database
// keeps it; history, items and versions are its fields, and it loses them.
func StoredChat(id string, chat any, history *[]Message, items *[]ChatItem, versions *[]ChatVersion) store.Chat {
	lists := []store.List{store.ListOf("history", *history, messageImages), store.ListOf("items", *items, itemImages)}
	kept := CompactVersions(*versions, *history, *items)
	for i, version := range kept {
		if version.Snapshot == nil {
			continue
		}
		snapshot := *version.Snapshot
		lists = append(lists, store.ListOf("history@"+version.ID, snapshot.History, messageImages), store.ListOf("items@"+version.ID, snapshot.Items, itemImages))
		snapshot.History, snapshot.Items = nil, nil
		kept[i].Snapshot = &snapshot
	}
	*history, *items, *versions = nil, nil, kept
	if len(kept) == 0 {
		*versions = nil
	}
	return store.Chat{ID: id, Head: chat, Lists: lists}
}

// ReadStoredChat reads it back into chat, a pointer, whose fields history,
// items and versions are. The versions still miss what ExpandVersions gives
// them back. Equal long texts of a chat are kept once.
func ReadStoredChat(stored *store.Stored, chat any, history *[]Message, items *[]ChatItem, versions *[]ChatVersion) (err error) {
	if err := json.Unmarshal([]byte(stored.Head), chat); err != nil {
		return err
	}
	share := core.NewJSONReader(strings.NewReader(""))
	read := func(name string, history *[]Message, items *[]ChatItem) (err error) {
		if *history, err = store.Elements(stored, "history"+name, messageImages); err != nil {
			return err
		}
		if *items, err = store.Elements(stored, "items"+name, itemImages); err != nil {
			return err
		}
		for i := range *history {
			shareMessage(share, &(*history)[i])
		}
		for i := range *items {
			shareItem(share, &(*items)[i])
		}
		return nil
	}
	if err := read("", history, items); err != nil {
		return err
	}
	for _, version := range *versions {
		if version.Snapshot != nil {
			if err := read("@"+version.ID, &version.Snapshot.History, &version.Snapshot.Items); err != nil {
				return err
			}
		}
	}
	return nil
}
