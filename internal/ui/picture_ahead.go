// SPDX-License-Identifier: MPL-2.0

package ui

// The pictures of the messages of a chat being opened. Decoding each one as
// its row was made held the interface for as long as all of them take: more
// than a second for a chat with a hundred screenshots, nearly all of them out
// of sight. The rows only need their sizes, which a picture's first bytes
// give. The pictures are decoded beside the interface, from the last message
// up, as the chat opens on its end; one that comes into view before its turn
// is decoded then, so that none is ever drawn blank.

import (
	"encoding/base64"
	"image"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"fyne.io/fyne/v2"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// aheadPicture is one picture, decoded once by whoever asks for it first.
type aheadPicture struct {
	part   core.ImagePart
	once   sync.Once
	img    image.Image
	failed func() // called on any goroutine when it cannot be decoded

	// The interface's: where it shows, and that it turned out unreadable.
	tile       *pictureTile
	strip      *fyne.Container
	unreadable bool
}

// size is the picture's, from its header, 0 when it cannot be shown.
func (picture *aheadPicture) size() (width, height int) {
	header, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(picture.part.Data)))
	if err != nil || !core.ImageSizeAllowed(header) {
		return 0, 0
	}
	return header.Width, header.Height
}

func (picture *aheadPicture) thumbnail() image.Image {
	picture.once.Do(func() {
		if picture.img = makeThumbnail(picture.part).img; picture.img == nil && picture.failed != nil {
			picture.failed()
		}
	})
	return picture.img
}

// aheadPictures are those of a chat's messages, by item.
type aheadPictures struct {
	chat    *conversation
	items   map[int][]*aheadPicture
	stopped atomic.Bool
}

// decodeAhead starts decoding the pictures of chat's messages.
func (ui *desktopUI) decodeAhead(chat *conversation) *aheadPictures {
	ahead := &aheadPictures{chat: chat, items: map[int][]*aheadPicture{}}
	var queue []*aheadPicture // the first message's first
	for i := range chat.Items {
		if chat.Items[i].Kind != "user" {
			continue
		}
		for _, part := range chat.Items[i].Images {
			picture := &aheadPicture{part: part}
			picture.failed = func() { fyne.Do(func() { ui.pictureUnreadable(ahead, i, picture) }) }
			ahead.items[i] = append(ahead.items[i], picture)
			queue = append(queue, picture)
		}
	}
	if len(queue) > 0 && runtime.GOMAXPROCS(0) > 1 {
		go func() {
			for i := len(queue) - 1; i >= 0 && !ahead.stopped.Load(); i-- {
				queue[i].thumbnail()
			}
		}()
	}
	return ahead
}

func (ahead *aheadPictures) stop() {
	if ahead != nil {
		ahead.stopped.Store(true)
	}
}

// of gives the pictures of chat.Items[index], nil when they are not known.
func (ahead *aheadPictures) of(chat *conversation, index int) []*aheadPicture {
	if ahead == nil || ahead.chat != chat {
		return nil
	}
	return ahead.items[index]
}

// pictureUnreadable takes out of its message a picture whose first bytes
// were fine but not the rest, a file cut short: as if its size had not been
// readable either.
func (ui *desktopUI) pictureUnreadable(ahead *aheadPictures, index int, picture *aheadPicture) {
	platform.Devf("ui", "a picture of item %d cannot be read", index)
	picture.unreadable = true
	if ui.current != ahead.chat || ui.ahead != ahead && ui.ahead != nil {
		ui.dropChatView(ahead.chat) // kept with a picture that is not there
		return
	}
	if picture.tile == nil {
		return // its row is not made yet
	}
	picture.tile.Hide()
	if len(visibleObjects(picture.strip.Objects)) == 0 {
		picture.strip.Hide()
	}
	ui.items.changed(picture.strip)
	if load := ui.loadingChat; load != nil {
		load.checked = min(load.checked, index) // measured again
		return
	}
	ui.relayoutColumn()
}
