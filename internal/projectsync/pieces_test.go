// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
)

// noise is text that does not repeat itself.
func noise(seed uint64, size int) string {
	random, text := rand.New(rand.NewPCG(seed, 7)), make([]byte, size)
	for i := range text {
		text[i] = 'a' + byte(random.IntN(26))
	}
	return string(text)
}

// What is added in the middle changes the pieces there, not those after.
func TestCutterFollowsTheContent(t *testing.T) {
	cut := func(data string, step int) FileState {
		var joined bytes.Buffer
		pieces := newCutter(func(_ string, piece []byte) error { joined.Write(piece); return nil })
		for reader := bytes.NewReader([]byte(data)); reader.Len() > 0; {
			io.CopyN(pieces, reader, int64(step))
		}
		state, err := pieces.end()
		if err != nil || joined.String() != data || state.Size != int64(len(data)) {
			t.Fatalf("cut %d bytes into %d: %v", len(data), state.Size, err)
		}
		return state
	}
	long := noise(1, 24<<20)
	before := cut(long, 1<<20)
	if again := cut(long, 777_777); !slices.Equal(again.Parts, before.Parts) || again.Hash != before.Hash {
		t.Fatal("the pieces depend on how it is written")
	}
	after := cut(long[:5<<20]+"one more message"+long[5<<20:], 1<<20)
	fresh := 0
	for i, part := range after.Parts {
		if after.Sizes[i] > pieceMost || after.Sizes[i] < pieceLeast && i < len(after.Parts)-1 {
			t.Errorf("a piece of %d bytes", after.Sizes[i])
		}
		if !slices.Contains(before.Parts, part) {
			fresh++
		}
	}
	if fresh > 2 || len(before.Parts) < 8 {
		t.Errorf("%d pieces of %d are new", fresh, len(after.Parts))
	}
	if one := cut("short", 5); one.Parts != nil || len(one.pieces()) != 1 {
		t.Errorf("a short chat is one piece: %+v", one)
	}
}

// counting says what went through, and how many times a chat was read.
type counting struct {
	End
	bytes int64
	wants []Want
}

func (c *counting) Fetch(ctx context.Context, id string, wants []Want, w io.Writer) error {
	for _, want := range wants {
		c.bytes += want.Size
		c.wants = append(c.wants, want)
	}
	return c.End.Fetch(ctx, id, wants, w)
}

func bigChat(d *device, id, root string, messages int) *memoryChat {
	chat := d.chat(id, id, root, false)
	for i := range messages {
		text := noise(uint64(i)+uint64(len(id))<<32, 1<<20)
		chat.Chat.History = append(chat.Chat.History, agent.Message{Role: "assistant", Content: text})
		chat.Chat.Items = append(chat.Chat.Items, agent.ChatItem{Kind: "assistant", Text: text})
	}
	return chat
}

// The same project again: a chat that did not change does not travel, and of
// one that did only what is new.
func TestTransferAgainSendsTheDifference(t *testing.T) {
	for _, push := range []bool{true, false} {
		a, b := newDevice(t, "A"), newDevice(t, "B")
		root := a.project(t, "p", map[string]string{"f": "1", "g": "2"})
		long := bigChat(a, "long", root, 12)
		a.chat("quiet", "quiet", root, false)
		through := &counting{}
		transfer := func() *Transfer {
			through.bytes, through.wants = 0, nil
			if push {
				through.End = a.Local
				return &Transfer{Local: b.Local, Name: "B", PeerName: "A", Project: root, Keep: true, Title: "p", remote: through}
			}
			through.End = b.Local
			return &Transfer{Local: a.Local, Name: "A", PeerName: "B", Push: true, Project: root, Keep: true, Title: "p", remote: through}
		}
		first := transfer()
		preview, err := first.Preview(t.Context())
		if err != nil || preview.Again || preview.Same != 0 {
			t.Fatalf("the first time: %+v, %v", preview, err)
		}
		run(t, first)
		if push && through.bytes < 20<<20 {
			t.Fatalf("the whole chat is %d bytes", through.bytes)
		}

		again := transfer()
		if preview, err = again.Preview(t.Context()); err != nil || !preview.Again || preview.Same != 2 || preview.Changed() != "" {
			t.Fatalf("nothing changed: %+v, %v", preview, err)
		}
		run(t, again)
		if through.bytes != 0 {
			t.Errorf("nothing changed, and %d bytes went", through.bytes)
		}

		long.Chat.History = append(long.Chat.History, agent.Message{Role: "user", Content: "one more"})
		long.Chat.Items = append(long.Chat.Items, agent.ChatItem{Kind: "user", Text: "one more"})
		more := transfer()
		if preview, err = more.Preview(t.Context()); err != nil || preview.Same != 1 || preview.Changed() != "" {
			t.Fatalf("one message more: %+v, %v", preview, err)
		}
		run(t, more)
		if push && (through.bytes == 0 || through.bytes > 12<<20) {
			t.Errorf("one message more made %d bytes go", through.bytes)
		}
		there := b.host.Chats["long"]
		if items := there.Chat.Items; len(items) != 14 || items[13].Text != "one more" || there.Away != nil || there.Chat.Revision() != long.Chat.Revision() {
			t.Fatalf("it did not arrive whole: %d items, %+v", len(items), there.Stay)
		}
		if long.Twin == nil || long.Away != nil {
			t.Fatalf("the one that stays: %+v", long.Stay)
		}

		// Both were used since: the user is told, and it is overwritten.
		there.Chat.Items = append(there.Chat.Items, agent.ChatItem{Kind: "user", Text: "said there"})
		there.Chat.History = append(there.Chat.History, agent.Message{Role: "user", Content: "said there"})
		over := transfer()
		if preview, err = over.Preview(t.Context()); err != nil || !slices.Equal(preview.ReplacedChats, []string{"long"}) || preview.Changed() != "the chat “long”" {
			t.Fatalf("used there: %+v, %v", preview, err)
		}
		run(t, over)
		if there = b.host.Chats["long"]; len(there.Chat.Items) != 14 {
			t.Fatalf("not overwritten: %d items", len(there.Chat.Items))
		}
	}
}

// How much of a large chat goes is asked once: when it is there already, only
// what is new travels.
func TestTransferAgainDoesNotAskAboutLargeChats(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	chat := a.chat("large", "large", root, false)
	for i := range 3 {
		chat.Chat.Items = append(chat.Chat.Items, agent.ChatItem{Kind: "user", Text: noise(uint64(i), int(LargeChat/2))})
	}
	asked := func() int {
		t.Helper()
		preview, err := send(a, b, root, nil, true).Preview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(preview.Large)
	}
	if asked() != 1 {
		t.Error("the first time it does not ask")
	}
	part := send(a, b, root, nil, true)
	part.Recent = true
	run(t, part)
	if asked() != 1 {
		t.Error("with its recent part there it does not ask")
	}
	run(t, send(a, b, root, nil, true))
	chat.Chat.Items = append(chat.Chat.Items, agent.ChatItem{Kind: "user", Text: "one more"})
	if asked() != 0 {
		t.Error("it asks again")
	}
}

// A chat said to be the same is looked at again before nothing of it comes.
func TestTransferLooksAgainAtTheSameChats(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	a.chat("one", "one", root, false)
	run(t, send(a, b, root, nil, true))
	transfer := send(a, b, root, nil, true)
	asked := 0
	transfer.remote = &beforeCommit{End: b.Local, change: func() {
		if asked++; asked == 1 {
			b.host.Chats["one"].Chat.Items = append(b.host.Chats["one"].Chat.Items, agent.ChatItem{Kind: "user", Text: "just now"})
		}
	}}
	run(t, transfer)
	if items := b.host.Chats["one"].Chat.Items; len(items) != 1 || asked < 2 {
		t.Errorf("asked %d times, %d items", asked, len(items))
	}
}

// Both projects list their chats in the same order.
func TestTransferKeepsTheOrder(t *testing.T) {
	a, b := newDevice(t, "A"), newDevice(t, "B")
	root := a.project(t, "p", map[string]string{"f": "1"})
	ranks := map[string]int64{}
	for i := range 5 {
		id := fmt.Sprintf("chat-%d", i)
		a.chat(id, id, root, false)
		ranks[remoteapi.ChatKey(id)] = int64(-10 * (i % 3))
	}
	a.host.Sidebar.Rank = maps.Clone(ranks)
	a.host.Sidebar.Rank[remoteapi.ProjectKey(root)] = -42
	run(t, send(a, b, root, nil, true))
	there := b.host.Projects[0]
	maps.DeleteFunc(ranks, func(_ string, rank int64) bool { return rank == 0 })
	ranks[remoteapi.ProjectKey(there)] = -42
	if got := b.host.Sidebar.Rank; !maps.Equal(got, ranks) {
		t.Errorf("places there: %v, want %v", got, ranks)
	}
	// One chat only: the project stays where it is there.
	a.host.Sidebar.Rank[remoteapi.ProjectKey(root)] = -50
	run(t, send(a, b, root, []string{"chat-1"}, true))
	if got := b.host.Sidebar.Rank[remoteapi.ProjectKey(there)]; got != -42 {
		t.Errorf("the project moved with one of its chats: %d", got)
	}
}
