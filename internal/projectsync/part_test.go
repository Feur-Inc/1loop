// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// longChat has turns of a question, a tool with a picture and an answer, and
// an older version of its third question.
func longChat(chat *Chat, turns int) {
	chat.Items, chat.History = nil, nil
	for i := range turns {
		picture := []core.ImagePart{{Mime: "image/png", Data: strings.Repeat(fmt.Sprintf("%04d", i), 500)}}
		question, answer, id := fmt.Sprint("question ", i), fmt.Sprint("answer ", i), fmt.Sprint("call-", i)
		call := agent.ToolCall{ID: id, Type: "function"}
		call.Function.Name, call.Function.Arguments = "read_file", "{}"
		chat.Items = append(chat.Items, agent.ChatItem{ID: fmt.Sprint("item-", i), Kind: "user", Text: question},
			agent.ChatItem{Kind: "tool", Tool: "read_file", Text: "a picture", Images: picture}, agent.ChatItem{Kind: "assistant", Text: answer})
		chat.History = append(chat.History, agent.Message{Role: "user", Content: question}, agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{call}},
			agent.Message{Role: "tool", ToolCallID: id, Content: "a picture", Images: picture}, agent.Message{Role: "assistant", Content: answer})
	}
	other := *chat
	chat.Version = "v2"
	chat.Versions = []agent.ChatVersion{{ID: "v1", Snapshot: &agent.VersionSnapshot{History: append(other.History[:8:8], agent.Message{Role: "user", Content: "asked before"}),
		Items: append(other.Items[:6:6], agent.ChatItem{ID: "item-2", Kind: "user", Text: "asked before"})}}, {ID: "v2", Parent: "v1", Fork: "item-2"}}
}

func sizes(t *testing.T, large, part int64) {
	t.Helper()
	wasLarge, wasPart := LargeChat, recentPart
	t.Cleanup(func() { LargeChat, recentPart = wasLarge, wasPart })
	LargeChat, recentPart = large, part
}

// A large chat goes whole when the user wants it, whatever its size, with its
// versions; what they share with it is written once.
func TestTransferALargeChatWhole(t *testing.T) {
	sizes(t, 50_000, 20_000)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	chat := a.chat("chat-1", "One", root, false)
	longChat(&chat.Chat, 40)
	a.chat("chat-2", "Small", root, false)
	want := chat.Chat.Revision()
	transfer := send(a, b, root, nil, true)
	preview, err := transfer.Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Large) != 1 || preview.Large[0].Title != "One" || preview.Large[0].Size < 160_000 || preview.Large[0].Recent > 21_000 || preview.Problem != "" {
		t.Fatalf("the user is not asked: %+v", preview)
	}
	if text := preview.LargeText("B", true); !strings.Contains(text, "“One” is a large chat") || !strings.Contains(text, "recent part") {
		t.Fatal(text)
	}
	run(t, transfer)
	if there := b.host.Chats["chat-1"].Chat; there.Revision() != want || there.Versions[0].Snapshot.Items[6].Text != "asked before" {
		t.Fatal("it is not the same there")
	}

	var written bytes.Buffer
	if err := chat.Chat.Portable().writeWhole(&written); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(written.String(), strings.Repeat("0001", 500)); n != 2 { // as shown, and for the model
		t.Fatalf("a picture is written %d times", n)
	}
}

// Its recent part goes, works there, comes back, and nothing is lost.
func TestTransferTheRecentPart(t *testing.T) {
	for _, edited := range []bool{false, true} {
		sizes(t, 50_000, 20_000)
		a, b := newDevice(t, "A"), newDevice(t, "B")
		root := a.project(t, "p", map[string]string{"f": "1"})
		chat := a.chat("chat-1", "One", root, false)
		longChat(&chat.Chat, 40)
		transfer := send(a, b, root, []string{"chat-1"}, false) // for good
		transfer.Recent = true
		run(t, transfer)
		there := &b.host.Chats["chat-1"].Chat
		if len(there.Items) > 20 || !there.partial() || there.Items[len(there.Items)-1].Text != "answer 39" || there.History[1].Role == "tool" || !there.History[0].Internal || len(there.Versions) > 0 {
			t.Fatalf("not its recent part: %d items, %+v", len(there.Items), there.History[1])
		}
		if a.host.Chats["chat-1"] == nil || !strings.Contains(transfer.Progress().Report, "the older messages of “One”") {
			t.Fatalf("its older part was removed: %s", transfer.Progress().Report)
		}

		if edited {
			state := agent.VersionState{Config: there.Config, History: there.History, Items: there.Items}
			index := len(there.Items) - 3
			state.ForkMessage(index, false)
			there.History, there.Items, there.Version, there.Versions = state.History, state.Items, state.Version, state.Versions
		}
		there.Items = append(there.Items, agent.ChatItem{Kind: "user", Text: "from there"})
		there.History = append(there.History, agent.Message{Role: "user", Content: "from there"})
		back := send(b, a, there.Config.Workspace, []string{"chat-1"}, true)
		preview, err := back.Preview(t.Context())
		if err != nil || len(preview.ReplacedChats) > 0 {
			t.Fatalf("%+v %v", preview, err)
		}
		run(t, back)
		now := a.host.Chats["chat-1"].Chat
		items, messages := 121, 161
		if edited {
			items, messages = 118, 157
		}
		if len(now.Items) != items || len(now.History) != messages || now.Items[0].Text != "question 0" || now.Items[items-1].Text != "from there" || now.partial() {
			t.Fatalf("edited %v: not joined: %d items, %d messages", edited, len(now.Items), len(now.History))
		}
		view := agent.VersionState{Config: now.Config, History: now.History, Items: now.Items, Version: now.Version, Versions: now.Versions}
		if edited {
			if !view.SelectVersion("item-39", -1) || len(view.Items) != 120 || view.Items[119].Text != "answer 39" {
				t.Fatalf("the version before the edit there: %d items", len(view.Items))
			}
		}
		if !view.SelectVersion("item-2", -1) || view.Items[6].Text != "asked before" {
			t.Fatal("the older version is lost")
		}
	}
}

func TestPartOfAChat(t *testing.T) {
	sizes(t, 1, 1)
	chat := Chat{Items: []agent.ChatItem{{Kind: "user", Text: "only"}}, History: []agent.Message{{Role: "user", Content: "only"}}}
	if part, left := chat.recent("A"); left != 0 || part.partial() {
		t.Fatal("there is nothing to leave")
	}
	// Nothing of the part is there any more: both are kept.
	part := Chat{Items: []agent.ChatItem{{Kind: "note", Text: partPrefix}, {Kind: "user", Text: "new"}}}
	if joined := part.joined(chat); len(joined.Items) != 2 || joined.Items[0].Text != "only" || joined.Items[1].Text != "new" {
		t.Fatalf("%+v", joined.Items)
	}
}
