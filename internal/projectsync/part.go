// SPDX-License-Identifier: MPL-2.0

package projectsync

// Large chats in a transfer. There is no limit: the user is asked whether all
// of one goes, or its recent part only. That part, back on a device that has
// the rest, is joined to it again.

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// LargeChat is the size from which the user is asked, recentPart about what
// goes when they choose the recent part.
var (
	LargeChat  int64 = 100 << 20
	recentPart int64 = 50 << 20
)

// partPrefix begins a chat whose older messages stayed elsewhere.
const partPrefix = "[Recent part of the conversation]"

// keptPictures are the sizes of the pictures kept out of memory, by hash.
var keptPictures sync.Map

func picturesWeight(pictures []core.ImagePart) (total int64) {
	for _, picture := range pictures {
		if picture.Data != "" || picture.Blob == "" {
			total += int64(len(picture.Data))
			continue
		}
		size, known := keptPictures.Load(picture.Blob)
		if !known {
			written, _ := json.Marshal(picture) // as it travels, read from where it is kept
			size = int64(len(written))
			keptPictures.Store(picture.Blob, size)
		}
		total += size.(int64)
	}
	return total
}

func messageWeight(message agent.Message) int64 {
	total := 100 + len(message.Content) + len(message.ReasoningContent)
	for _, call := range message.ToolCalls {
		total += 100 + len(call.Function.Arguments)
	}
	for _, raw := range message.Responses {
		total += len(raw)
	}
	return int64(total) + picturesWeight(message.Images)
}

func itemWeight(item agent.ChatItem) int64 {
	return int64(100+len(item.Text)+len(item.Args)+len(item.Diff)) + picturesWeight(item.Images)
}

func sumOf[T any](list []T, weight func(T) int64) (total int64) {
	for _, one := range list {
		total += weight(one)
	}
	return total
}

// weight is about how many bytes the chat is once written (writeWhole).
func (chat Chat) weight() int64 {
	total := sumOf(chat.History, messageWeight) + sumOf(chat.Items, itemWeight)
	for _, version := range agent.CompactVersions(chat.Versions, chat.History, chat.Items) {
		if version.Snapshot != nil {
			total += sumOf(version.Snapshot.History, messageWeight) + sumOf(version.Snapshot.Items, itemWeight)
		}
	}
	return total
}

// lastOf is where the end of a list that weighs at most limit begins; its
// last element always counts.
func lastOf[T any](list []T, limit int64, weight func(T) int64) int {
	at := len(list)
	for at > 0 {
		if limit -= weight(list[at-1]); limit < 0 && at < len(list) {
			break
		}
		at--
	}
	return at
}

// recent is the last part of a chat, and how many of its items it leaves out.
// The versions of its edited messages stay with the older part.
func (chat Chat) recent(device string) (Chat, int) {
	items := lastOf(chat.Items, recentPart/2, itemWeight)
	messages := lastOf(chat.History, recentPart/2, messageWeight)
	for messages > 0 && messages < len(chat.History) && chat.History[messages].Role == "tool" {
		messages++ // its call is not there
	}
	if items == 0 && messages == 0 && len(chat.Versions) == 0 {
		return chat, 0
	}
	note := fmt.Sprintf("%s The older messages, and the other versions of edited ones, stayed on %s.", partPrefix, device)
	chat.Items = append([]agent.ChatItem{{Kind: "note", Text: note}}, chat.Items[items:]...)
	chat.History = append([]agent.Message{{Role: "user", Internal: true, Content: note + " If you need something from them, say so to the user."}}, chat.History[messages:]...)
	chat.Version, chat.Versions = "", nil
	return chat, items
}

// partial says that the older messages of a chat are elsewhere.
func (chat Chat) partial() bool {
	return len(chat.Items) > 0 && chat.Items[0].Kind == "note" && strings.HasPrefix(chat.Items[0].Text, partPrefix)
}

func sameItem(a, b agent.ChatItem) bool {
	return a.Kind == b.Kind && a.Text == b.Text && a.Tool == b.Tool && a.Args == b.Args
}

func sameMessage(a, b agent.Message) bool {
	return a.Role == b.Role && a.Content == b.Content && a.ToolCallID == b.ToolCallID && len(a.ToolCalls) == len(b.ToolCalls)
}

// overlap is where part begins in whole: where most of it follows; the end
// of whole when nothing of it is there.
func overlap[T any](whole, part []T, same func(a, b T) bool) int {
	best, at := 0, len(whole)
	for i := range whole {
		n := 0
		for n < len(part) && i+n < len(whole) && same(whole[i+n], part[n]) {
			n++
		}
		if n > 0 && n >= best {
			best, at = n, i
		}
	}
	return at
}

// joined is a chat that came back in part, after what this device kept of it.
func (chat Chat) joined(here Chat) Chat {
	here = here.Portable()
	items := func(list []agent.ChatItem) []agent.ChatItem {
		if !(Chat{Items: list}).partial() {
			return list
		}
		return slices.Concat(here.Items[:overlap(here.Items, list[1:], sameItem)], list[1:])
	}
	history := func(list []agent.Message) []agent.Message {
		if len(list) == 0 || !list[0].Internal || !strings.HasPrefix(list[0].Content, partPrefix) {
			return list // compacted there since: it says what came before
		}
		return slices.Concat(here.History[:overlap(here.History, list[1:], sameMessage)], list[1:])
	}
	chat.Items, chat.History = items(chat.Items), history(chat.History)
	if len(chat.Versions) == 0 {
		chat.Version, chat.Versions = here.Version, here.Versions
		return chat
	}
	// Messages were edited there too: those versions follow the ones here.
	came := agent.CopyVersions(chat.Versions)
	for i := range came {
		if came[i].Parent == "" {
			came[i].Parent = here.Version
		}
		if snapshot := came[i].Snapshot; snapshot != nil {
			came[i].Snapshot = &agent.VersionSnapshot{Config: snapshot.Config, History: history(snapshot.History), Items: items(snapshot.Items)}
		}
	}
	chat.Versions = append(slices.DeleteFunc(agent.CopyVersions(here.Versions), func(version agent.ChatVersion) bool {
		return slices.ContainsFunc(came, func(other agent.ChatVersion) bool { return other.ID == version.ID })
	}), came...)
	return chat
}

// holds says that nothing of an older state of the chat is lost with it.
func (chat Chat) holds(older Chat) bool {
	older = older.Portable()
	return len(older.Items) <= len(chat.Items) && slices.EqualFunc(older.Items, chat.Items[:len(older.Items)], sameItem) &&
		!slices.ContainsFunc(older.Versions, func(version agent.ChatVersion) bool {
			return !slices.ContainsFunc(chat.Versions, func(other agent.ChatVersion) bool { return other.ID == version.ID })
		})
}

// writeWhole writes a chat that travels. Its versions are written as in the
// saved file, without what they share with it: they would repeat every
// picture of a long chat. readWhole reads it message by message.
func (chat Chat) writeWhole(w io.Writer) error {
	chat.Versions = agent.CompactVersions(chat.Versions, chat.History, chat.Items)
	_, err := chat.writeJSON(w)
	return err
}

func readWhole(r io.Reader) (chat Chat, err error) {
	reader := core.NewJSONReader(r)
	if _, err = agent.ReadChatJSON(reader, &chat, &chat.History, &chat.Items, &chat.Versions); err == nil {
		err = reader.End()
	}
	chat.Versions = agent.ExpandVersions(chat.Versions, chat.History, chat.Items)
	return chat, err
}
