// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"1loop/internal/core"
)

func TestWriteReadChatJSONExternalizesAndDeduplicatesBlobs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "blobs")
	store := core.NewBlobStore(dir)
	imgData := strings.Repeat("QUJDREVGR0hJSktMTU5PUA==", 120) // > 1024 bytes
	img := core.ImagePart{Mime: "image/png", Data: imgData}

	type testChat struct {
		ID       string        `json:"id"`
		History  []Message     `json:"history"`
		Items    []ChatItem    `json:"items"`
		Versions []ChatVersion `json:"versions,omitempty"`
	}
	orig := testChat{
		ID:      "chat-1",
		History: []Message{{Role: "user", Content: "pic", Images: []core.ImagePart{img}}},
		Items:   []ChatItem{{ID: "i1", Kind: "user", Text: "pic", Images: []core.ImagePart{img}}},
		Versions: []ChatVersion{{
			ID: "v1",
			Snapshot: &VersionSnapshot{
				History: []Message{{Role: "user", Content: "pic", Images: []core.ImagePart{img}}},
				Items:   []ChatItem{{ID: "i1", Kind: "user", Text: "pic", Images: []core.ImagePart{img}}},
			},
		}},
	}

	var buf bytes.Buffer
	pass := store.BeginPass()
	w := core.NewJSONWriter(&buf)
	w.SetBlobs(pass)
	copied := orig
	WriteChatJSON(w, &copied, &copied.History, &copied.Items, &copied.Versions)
	if err := w.Err(); err != nil {
		t.Fatalf("WriteChatJSON: %v", err)
	}
	if strings.Contains(buf.String(), imgData) {
		t.Fatalf("expected image data to be externalized, but found inline base64 in JSON (%d bytes)", buf.Len())
	}
	if buf.Len() >= len(imgData) {
		t.Fatalf("expected externalized JSON (%d bytes) to be smaller than one copy of image (%d bytes)", buf.Len(), len(imgData))
	}

	// Read back and verify all 4 copies hydrate cleanly.
	r := core.NewJSONReader(bytes.NewReader(buf.Bytes()))
	r.SetBlobs(store)
	var loaded testChat
	null, err := ReadChatJSON(r, &loaded, &loaded.History, &loaded.Items, &loaded.Versions)
	if err != nil || null {
		t.Fatalf("ReadChatJSON: null=%v err=%v", null, err)
	}
	if loaded.History[0].Images[0].Data != imgData || loaded.History[0].Images[0].Blob != "" {
		t.Fatalf("history image not hydrated cleanly")
	}
	if loaded.Items[0].Images[0].Data != imgData || loaded.Items[0].Images[0].Blob != "" {
		t.Fatalf("item image not hydrated cleanly")
	}
	if loaded.Versions[0].Snapshot.Items[0].Images[0].Data != imgData {
		t.Fatalf("version snapshot image not hydrated cleanly")
	}

	// Empty save pass prunes the now-unreferenced blob.
	emptyPass := store.BeginPass()
	if removed := emptyPass.Prune(); removed != 1 {
		t.Fatalf("Prune removed %d blobs, want 1", removed)
	}
}

func TestSlimHistoryImagesKeepsLatestFour(t *testing.T) {
	var history []Message
	for i := 0; i < 6; i++ {
		history = append(history, Message{Role: "tool", Images: []core.ImagePart{{Mime: "image/png", Data: "x"}}})
	}
	slimHistoryImages(history, 4)
	for i := 0; i < 2; i++ {
		if len(history[i].Images) != 0 {
			t.Fatalf("expected oldest message %d images to be trimmed", i)
		}
	}
	for i := 2; i < 6; i++ {
		if len(history[i].Images) != 1 {
			t.Fatalf("expected recent message %d image to be kept", i)
		}
	}
}
