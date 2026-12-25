// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"encoding/json"
	"slices"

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
	share := core.NewSharer()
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

// ChatPictures is where a chat has pictures: its own fields.
type ChatPictures struct {
	Running  bool
	History  *[]Message
	Items    []ChatItem
	Versions []ChatVersion
}

// ReleasePictures leaves to the database the pictures of the chats that saves
// put there, and forgets them in saved. A chat that runs keeps its own, for a
// later call: its turn may still be sending them.
func ReleasePictures(saved *store.Saved, db *store.DB, chats []ChatPictures) {
	if saved.Add(db); !saved.Has() {
		return
	}
	for _, chat := range chats {
		if !chat.Running {
			chat.release(saved)
		}
	}
	saved.Only(func(yield func([]core.ImagePart)) {
		for _, chat := range chats {
			if chat.Running {
				chat.each(yield)
			}
		}
	})
}

func (chat *ChatPictures) each(yield func([]core.ImagePart)) {
	list := func(history []Message, items []ChatItem) {
		for i := range history {
			yield(history[i].Images)
		}
		for i := range items {
			yield(items[i].Images)
		}
	}
	list(*chat.History, chat.Items)
	for i := range chat.Versions {
		if kept := chat.Versions[i].Snapshot; kept != nil {
			list(kept.History, kept.Items)
		}
	}
}

// release changes the items in place, as a turn does, and copies the lists of
// messages, which are never edited: something may still read them.
func (chat *ChatPictures) release(saved *store.Saved) {
	messages := func(list []Message) ([]Message, bool) {
		copied := false
		for i := range list {
			if images, ok := saved.Stored(list[i].Images); ok {
				if !copied {
					list, copied = slices.Clone(list), true
				}
				list[i].Images = images
			}
		}
		return list, copied
	}
	if list, ok := messages(*chat.History); ok {
		*chat.History = list
	}
	for i := range chat.Items {
		if images, ok := saved.Stored(chat.Items[i].Images); ok {
			chat.Items[i].Images = images
		}
	}
	for i := range chat.Versions {
		kept := chat.Versions[i].Snapshot
		if kept == nil {
			continue
		}
		history, changed := messages(kept.History)
		items := kept.Items
		for j := range items {
			if images, ok := saved.Stored(items[j].Images); ok {
				if &items[0] == &kept.Items[0] {
					items = slices.Clone(items)
				}
				items[j].Images, changed = images, true
			}
		}
		if changed {
			snapshot := *kept
			snapshot.History, snapshot.Items = history, items
			chat.Versions[i].Snapshot = &snapshot
		}
	}
}
