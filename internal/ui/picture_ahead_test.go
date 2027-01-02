// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// testPicture is a PNG of this size, each n another one.
func testPicture(t *testing.T, w, h, n int) core.ImagePart {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range w {
		img.Set(i, (i*n)%h, color.NRGBA{R: uint8(n), G: uint8(i), B: 200, A: 255})
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return core.ImagePart{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(out.Bytes())}
}

// pictureChat is a long chat with pictures in the user's messages and in
// another chat's.
func pictureChat(t *testing.T) *conversation {
	long := &conversation{ID: "pictures", Title: "Pictures"}
	for i := 0; len(long.Items) < 2*chatLoadThreshold; i++ {
		message := agent.ChatItem{Kind: "user", Text: fmt.Sprintf("Question %d", i)}
		if i%3 == 0 {
			message.Images = []core.ImagePart{testPicture(t, 600, 300, i), testPicture(t, 90, 400, i)}
		}
		if i%6 == 3 {
			message.From = &agent.ChatSender{ID: "other", Title: "Other"}
		}
		long.Items = append(long.Items, message, agent.ChatItem{Kind: "assistant", Text: strings.Repeat("An answer. ", 30)})
	}
	return long
}

func pictureTiles(object fyne.CanvasObject) (tiles []*pictureTile) {
	switch object := object.(type) {
	case *pictureTile:
		return []*pictureTile{object}
	case *fyne.Container:
		for _, child := range object.Objects {
			tiles = append(tiles, pictureTiles(child)...)
		}
	}
	return tiles
}

// openPictures opens chat with its pictures not decoded ahead, or all of
// them before the first row (nil: as they come).
func openPictures(t *testing.T, ui *desktopUI, chat *conversation) {
	t.Helper()
	ui.openLocalChat(ui.chats[0])
	ui.cachedChat = nil
	ui.openLocalChat(chat)
	if ui.earlier == nil {
		t.Fatal("the chat has no rows left to make")
	}
}

// drawPictures waits for the pictures asked for.
func drawPictures(ahead *aheadPictures) {
	for range 3 { // a row coming in asks for more
		test.Drain()
		for range cap(aheadJobs) {
			aheadJobs <- struct{}{}
		}
		for range cap(aheadJobs) {
			<-aheadJobs
		}
		ahead.busy.Lock()
		ahead.busy.Unlock()
		time.Sleep(20 * time.Millisecond)
		test.Drain()
	}
}

// A chat's pictures are not all kept in memory, and each still shows.
func TestFewPicturesStayDecoded(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := pictureChat(t)
	ui.chats = append(ui.chats, long)
	openPictures(t, ui, long)
	for ui.loading() {
		ui.advanceChatLoad()
	}
	check := func(when string) {
		t.Helper()
		drawPictures(ui.ahead)
		decoded := 0
		for _, picture := range ui.ahead.all {
			if picture.decoded() != nil {
				decoded++
			}
		}
		if len(ui.ahead.all) < 2*aheadKept || decoded > aheadKept || len(ui.ahead.kept) != decoded {
			t.Errorf("%s: %d of %d pictures are decoded, %d kept", when, decoded, len(ui.ahead.all), len(ui.ahead.kept))
		}
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, checked := readable.Load(sha256.Sum256([]byte(ui.ahead.all[0].part.Data))); checked {
			break
		}
	}
	check("open")
	for part := float32(1); part >= 0; part -= 0.04 {
		ui.scroll.ScrollToOffset(fyne.NewPos(0, part*ui.scroll.Content.Size().Height))
		ui.relayoutColumn()
	}
	check("read through")

	// Left, the chat keeps none; come back to, it shows and keeps a few again.
	left := ui.ahead
	ui.openLocalChat(ui.chats[0])
	for i, picture := range left.all {
		if picture.decoded() != nil {
			t.Errorf("picture %d stays decoded in a chat that was left", i)
		}
	}
	ui.openLocalChat(long)
	if ui.loading() || ui.ahead != left {
		t.Fatal("the chat was not kept")
	}
	ui.scroll.ScrollToOffset(fyne.NewPos(0, 0.5*ui.scroll.Content.Size().Height))
	ui.relayoutColumn()
	check("back")
	if len(left.kept) == 0 {
		t.Error("no picture is decoded once back")
	}
}

// A long chat's pictures take their places without being decoded: only those
// near the view are, and the others when they come into it.
func TestPicturesOutOfSightAreNotDecodedToOpen(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := pictureChat(t)
	ui.chats = append(ui.chats, long)
	load := func() {
		for ui.loading() {
			ui.advanceChatLoad()
		}
	}

	// As it was: each picture decoded with its row.
	openPictures(t, ui, long)
	ui.ahead.stop()
	ui.ahead = nil
	load()
	want := ui.items.rows
	count := len(pictureTiles(ui.transcript))
	if count < 40 {
		t.Fatalf("%d pictures in the chat", count)
	}

	openPictures(t, ui, long)
	ui.ahead.stop() // nothing beside the interface: what it decodes is its own doing
	time.Sleep(50 * time.Millisecond)
	ui.ahead.resume()
	load()
	checkTranscript(t, ui, "pictures ahead")
	got := ui.items.rows
	if len(got) != len(want) {
		t.Fatalf("%d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].size != want[i].size {
			t.Errorf("row %d: %v, want %v", i, got[i].size, want[i].size)
		}
	}
	tiles, decoded := pictureTiles(ui.transcript), 0
	drawPictures(ui.ahead)
	for _, tile := range tiles {
		if tile.ahead.decoded() != nil {
			decoded++
		}
	}
	if len(tiles) != count || decoded == 0 || decoded > count/3 {
		t.Fatalf("%d of %d pictures decoded to open the chat (%d before)", decoded, len(tiles), count)
	}

	// Every one in view has its picture, wherever the reader goes.
	for _, part := range []float32{0, 0.3, 0.7, 1} {
		ui.scroll.ScrollToOffset(fyne.NewPos(0, part*ui.scroll.Content.Size().Height))
		ui.relayoutColumn()
		drawPictures(ui.ahead)
		shown := 0
		for _, row := range ui.transcript.Objects {
			if !row.Visible() {
				continue
			}
			for _, tile := range pictureTiles(row) {
				shown++
				if view := test.WidgetRenderer(tile).(*pictureTileRenderer).view; view.Image == nil || tile.Size().IsZero() {
					t.Errorf("at %v a picture in view is blank", part)
				}
			}
		}
		if shown == 0 {
			t.Errorf("at %v no picture in view", part)
		}
	}
}

// A picture whose file was cut short, which its first bytes do not tell,
// leaves its message as one that could never be read does.
func TestPictureCutShortIsLeftOut(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := pictureChat(t)
	whole, err := base64.StdEncoding.DecodeString(testPicture(t, 700, 500, 7).Data)
	if err != nil {
		t.Fatal(err)
	}
	last := len(long.Items) - 2
	long.Items[last].From = nil
	ui.chats = append(ui.chats, long)

	long.Items[last].Images = []core.ImagePart{{Mime: "image/png", Data: "bm90IGEgcGljdHVyZQ=="}}
	openPictures(t, ui, long)
	for ui.loading() {
		ui.advanceChatLoad()
	}
	want := ui.items.heightOf(len(ui.items.rows) - 2)

	long.Items[last].Images = []core.ImagePart{{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(whole[:len(whole)/2])}}
	openPictures(t, ui, long)
	for ui.loading() {
		ui.advanceChatLoad()
	}
	picture := ui.ahead.items[last][0]
	picture.thumbnail()
	for end := time.Now().Add(10 * time.Second); !picture.unreadable && time.Now().Before(end); test.Drain() {
		time.Sleep(time.Millisecond)
	}
	if !picture.unreadable {
		t.Fatal("nothing was told of the broken picture")
	}
	ui.relayoutColumn()
	if got := ui.items.heightOf(len(ui.items.rows) - 2); got != want {
		t.Errorf("the message is %v high, want %v", got, want)
	}
	checkTranscript(t, ui, "a picture cut short")
}

// A chat of many thousand rows is kept when another one opens, like the
// shorter ones: coming back to it made them all again.
func TestVeryLongChatStaysReady(t *testing.T) {
	ui, long := perfWindow(t, chatViewCacheItems-100)
	open := func(chat *conversation) {
		ui.openLocalChat(chat)
		for ui.loading() {
			ui.advanceChatLoad()
		}
	}
	open(long)
	rows := len(ui.transcript.Objects)
	open(&conversation{ID: "other", Items: perfItems(4)})
	ui.openLocalChat(long)
	if ui.loading() {
		t.Fatal("the chat is made again")
	}
	if len(ui.transcript.Objects) != rows {
		t.Fatalf("%d rows, want %d", len(ui.transcript.Objects), rows)
	}
}

// While a chat is built, a row that is not in it yet is not looked for: a
// long chat's opening took the square of its length.
func TestChangedWhileBuildingLooksForNothing(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	part := newToolRow(agent.ChatItem{Kind: "tool", Tool: "shell"}, "done", nil)
	ui.transcript.Objects = append(ui.transcript.Objects, container.NewVBox(part))
	ui.building = true
	ui.items.changed(part)
	if _, found := ui.items.owner[part]; found {
		t.Fatal("the whole chat was looked through")
	}
	row := newToolRow(agent.ChatItem{Kind: "tool", Tool: "shell"}, "done", nil)
	ui.items.measure(row, 500)
	if !ui.items.known(row) {
		t.Fatal("the row was not measured")
	}
	ui.items.changed(row)
	ui.building = false
	if ui.items.known(row) {
		t.Fatal("a row that changed keeps its old size")
	}
	ui.items.changed(part)
	if _, found := ui.items.owner[part]; !found {
		t.Fatal("a part of a row is not found once the chat is built")
	}
}
