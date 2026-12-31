// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"image"

	"fyne.io/fyne/v2"

	"1loop/internal/core"
)

const transcriptThumbnailLimit = 64

// Display-sized images are retained instead of large decoded originals. The
// cache is bounded and used on the UI thread, including remote completions.
type transcriptThumbnailCache struct {
	images map[[32]byte]cachedThumbnail
	order  [transcriptThumbnailLimit][32]byte
	next   int
}

// cachedThumbnail is a picture made small, with the size of the original.
type cachedThumbnail struct {
	img           image.Image
	width, height int
}

func imageHashKey(data string) [32]byte {
	h := sha256.New()
	var part [4096]byte // not a copy of it all: a picture is megabytes
	for len(data) > 0 {
		n := copy(part[:], data)
		h.Write(part[:n])
		data = data[n:]
	}
	var key [32]byte
	h.Sum(key[:0])
	return key
}

// getSized is the thumbnail of part and the size of the full picture.
func (cache *transcriptThumbnailCache) getSized(part core.ImagePart) (image.Image, int, int) {
	key := imageHashKey(part.Data)
	if cached, ok := cache.images[key]; ok {
		return cached.img, cached.width, cached.height
	}
	made := makeThumbnail(part)
	if made.img == nil {
		return nil, 0, 0
	}
	if cache.images == nil {
		cache.images = make(map[[32]byte]cachedThumbnail)
	}
	delete(cache.images, cache.order[cache.next])
	cache.order[cache.next] = key
	cache.next = (cache.next + 1) % transcriptThumbnailLimit
	cache.images[key] = made
	return made.img, made.width, made.height
}

// makeThumbnail decodes a picture and makes it small; it has no img when
// the picture cannot be read.
func makeThumbnail(part core.ImagePart) cachedThumbnail {
	raw, err := base64.StdEncoding.DecodeString(part.Data)
	if err != nil || !core.ImageDecodable(raw) {
		return cachedThumbnail{}
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return cachedThumbnail{}
	}
	return cachedThumbnail{thumbnail(img, 256), img.Bounds().Dx(), img.Bounds().Dy()}
}

type userImageView struct {
	box      *fyne.Container
	pictures *fyne.Container
}

// setUserImages shows a message's pictures. ahead are the same ones, being
// decoded while the chat opens (picture_ahead.go); without them they are
// decoded here.
func (ui *desktopUI) setUserImages(view *userImageView, parts []core.ImagePart, ahead []*aheadPicture) {
	var pictures []fyne.CanvasObject
	for i, part := range parts {
		var img image.Image
		var w, h int
		var later *aheadPicture
		if i < len(ahead) && ahead[i].part == part {
			if later = ahead[i]; later.unreadable {
				continue
			}
			w, h = later.size()
		} else {
			img, w, h = ui.thumbnails.getSized(part)
		}
		if w > 0 {
			// Its own shape, within 240 × 160, never larger than the
			// original (the thumbnail may be smaller than that).
			size := fitPictureBox(w, h, messagePictureWidth, messagePictureHeight)
			tile := newPictureTile(img, size, func() { ui.openPicture("Image", part) }, nil)
			if later != nil {
				tile.ahead, later.tile, later.strip = later, tile, view.pictures
			}
			pictures = append(pictures, tile)
		}
	}
	view.pictures.Objects = pictures
	if len(pictures) == 0 {
		view.pictures.Hide()
	} else {
		view.pictures.Show()
	}
	if ahead == nil { // else just made: a refresh would draw them all
		view.pictures.Refresh()
	}
}

// An arriving picture changes one row, not the text and controls of every
// message in the conversation. Off-screen rows must lose their cached height.
func (ui *desktopUI) refreshItemImages(chat *conversation, index int) {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	if chat != ui.current {
		return
	}
	if load := ui.loadingChat; load != nil {
		load.checked = min(load.checked, index)
		return
	}
	if load := ui.earlier; load != nil && index < load.until {
		load.checked = min(load.checked, index)
		return
	}
	// Match the existing reloadChat behavior when a remote picture arrives.
	ui.clearSelection()
	ui.followTail = true
	switch view := ui.liveView(chat, index).(type) {
	case *userImageView:
		ui.setUserImages(view, chat.Items[index].Images, nil)
		ui.items.changed(view.box)
	case *toolRow:
		view.update(chat.Items[index], runState(chat, index))
		ui.items.changed(view)
		ui.panel.changed(chat, index)
	default:
		ui.reloadChat(chat)
		return
	}
	ui.relayoutColumn()
}
