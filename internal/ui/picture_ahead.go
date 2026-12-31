// SPDX-License-Identifier: MPL-2.0

package ui

// The pictures of the messages of a chat being opened. Decoding each one as
// its row was made held the interface for as long as all of them take: more
// than a second for a chat with a hundred screenshots, nearly all of them out
// of sight. The rows only need their sizes, which a picture's first bytes
// give. The last pictures are decoded beside the interface, as the chat opens
// on its end, then those around the ones that come near the view. A row is made
// ready a screen before it is seen, which leaves its pictures the time.

import (
	"encoding/base64"
	"image"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// The pictures a chat's messages keep decoded. The others are decoded again
// when they come back near the view: a chat may have hundreds of them.
const aheadKept = 32

// aheadNear is how many of the pictures before and after one that comes near
// the view are decoded beside the interface, to be there when it scrolls on.
const aheadNear = 4

// aheadPicture is one picture, decoded by whoever asks for it first.
type aheadPicture struct {
	part   core.ImagePart
	of     *aheadPictures
	at     int    // its place in of.all
	failed func() // called on any goroutine when it cannot be decoded

	mu  sync.Mutex
	img image.Image
	bad bool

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
	picture.mu.Lock()
	img, bad := picture.img, picture.bad
	if img == nil && !bad {
		img = makeThumbnail(picture.part).img
		picture.img, picture.bad = img, img == nil
	}
	picture.mu.Unlock()
	if img != nil {
		picture.of.keep(picture)
	} else if !bad && picture.failed != nil {
		picture.failed()
	}
	return img
}

// aheadJobs bounds how many pictures are decoded at once: a large one takes
// tens of megabytes meanwhile.
var aheadJobs = make(chan struct{}, 2)

// draw shows the picture in view: at once when it is decoded, else as soon as
// it is.
func (picture *aheadPicture) draw(view *canvas.Image) {
	if img := picture.decoded(); img != nil {
		view.Image = img
		picture.of.keep(picture)
	} else if runtime.GOMAXPROCS(0) < 2 {
		view.Image = picture.thumbnail()
	} else {
		go func() {
			aheadJobs <- struct{}{}
			img := picture.thumbnail()
			<-aheadJobs
			fyne.Do(func() {
				view.Image = img
				view.Refresh()
			})
		}()
	}
	picture.of.near(picture)
}

// check tells whether the picture can be decoded, without keeping it.
func (picture *aheadPicture) check() bool {
	picture.mu.Lock()
	known := picture.img != nil || picture.bad
	picture.mu.Unlock()
	if known {
		return picture.decoded() != nil
	}
	if makeThumbnail(picture.part).img != nil {
		return true
	}
	picture.mu.Lock()
	told := picture.bad
	picture.bad = true
	picture.mu.Unlock()
	if !told && picture.failed != nil {
		picture.failed()
	}
	return false
}

// decoded is the picture if it is in memory.
func (picture *aheadPicture) decoded() image.Image {
	picture.mu.Lock()
	defer picture.mu.Unlock()
	return picture.img
}

func (picture *aheadPicture) drop() {
	picture.mu.Lock()
	picture.img = nil
	picture.mu.Unlock()
}

// aheadPictures are those of a chat's messages, by item.
type aheadPictures struct {
	chat    *conversation
	items   map[int][]*aheadPicture
	all     []*aheadPicture // the first message's first
	stopped atomic.Bool

	mu   sync.Mutex
	kept []*aheadPicture // decoded, the last asked for at the end
	busy sync.Mutex      // near
}

// readable are the pictures found whole, by hash: each is checked once. It
// only grows, by a few dozen bytes a picture.
var readable sync.Map

// decodeAhead starts on the pictures of chat's messages: the last ones are
// decoded to be shown, the others checked, since one cut short has no place
// in its message.
func (ui *desktopUI) decodeAhead(chat *conversation) *aheadPictures {
	ahead := &aheadPictures{chat: chat, items: map[int][]*aheadPicture{}}
	for i := range chat.Items {
		if chat.Items[i].Kind != "user" {
			continue
		}
		for _, part := range chat.Items[i].Images {
			picture := &aheadPicture{part: part, of: ahead, at: len(ahead.all)}
			picture.failed = func() { fyne.Do(func() { ui.pictureUnreadable(ahead, i, picture) }) }
			ahead.items[i] = append(ahead.items[i], picture)
			ahead.all = append(ahead.all, picture)
		}
	}
	if len(ahead.all) > 0 && runtime.GOMAXPROCS(0) > 1 {
		go func() {
			for i := len(ahead.all) - 1; i >= 0 && !ahead.stopped.Load(); i-- {
				picture, shown := ahead.all[i], len(ahead.all)-i <= aheadKept/2
				if shown {
					picture.thumbnail()
					continue
				}
				key := imageHashKey(picture.part.Data)
				if _, known := readable.Load(key); !known && picture.check() {
					readable.Store(key, true)
				}
			}
		}()
	}
	return ahead
}

// keep notes that picture was asked for, and lets go of the one that was the
// longest ago.
func (ahead *aheadPictures) keep(picture *aheadPicture) {
	ahead.mu.Lock()
	defer ahead.mu.Unlock()
	if ahead.stopped.Load() {
		picture.drop() // what shows it holds it
		return
	}
	if at := slices.Index(ahead.kept, picture); at >= 0 {
		ahead.kept = slices.Delete(ahead.kept, at, at+1)
	}
	ahead.kept = append(ahead.kept, picture)
	if len(ahead.kept) > aheadKept {
		ahead.kept[0].drop()
		ahead.kept = slices.Delete(ahead.kept, 0, 1)
	}
}

// near decodes, beside the interface, the pictures around one that came near
// the view.
func (ahead *aheadPictures) near(picture *aheadPicture) {
	if runtime.GOMAXPROCS(0) < 2 || ahead.stopped.Load() || !ahead.busy.TryLock() {
		return
	}
	go func() {
		defer ahead.busy.Unlock()
		for step := 1; step <= aheadNear; step++ {
			for _, at := range []int{picture.at - step, picture.at + step} {
				if at >= 0 && at < len(ahead.all) && !ahead.stopped.Load() && ahead.all[at].decoded() == nil {
					ahead.all[at].thumbnail()
				}
			}
		}
	}()
}

// stop, when the chat is left, lets go of the pictures decoded: those in
// view are held by what shows them, a minute more.
func (ahead *aheadPictures) stop() {
	if ahead == nil {
		return
	}
	ahead.mu.Lock()
	defer ahead.mu.Unlock()
	ahead.stopped.Store(true)
	for _, picture := range ahead.kept {
		picture.drop()
	}
	ahead.kept = nil
}

// resume follows the pictures again, for a chat come back to.
func (ahead *aheadPictures) resume() *aheadPictures {
	if ahead != nil {
		ahead.stopped.Store(false)
	}
	return ahead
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
	if load := ui.earlier; load != nil && index < load.until {
		load.within(ui, func() {
			ui.building = false // its row is among those made: look for it
			ui.items.changed(picture.strip)
		})
		load.checked = min(load.checked, index)
		return
	}
	ui.relayoutColumn()
}
