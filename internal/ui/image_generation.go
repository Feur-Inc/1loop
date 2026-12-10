// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"encoding/base64"
	"image"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
)

type generatedImagePreview struct {
	box      *fyne.Container
	progress *widget.ProgressBarInfinite
	open     func()
}

var generatedThumbs = struct {
	images map[[32]byte]image.Image
	order  [32][32]byte
	next   int
}{}

func cachedGeneratedThumb(data string) image.Image {
	key := imageHashKey(data)
	if img, ok := generatedThumbs.images[key]; ok {
		return img
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	thumb := thumbnail(img, 640)
	if generatedThumbs.images == nil {
		generatedThumbs.images = make(map[[32]byte]image.Image)
	}
	delete(generatedThumbs.images, generatedThumbs.order[generatedThumbs.next])
	generatedThumbs.order[generatedThumbs.next] = key
	generatedThumbs.next = (generatedThumbs.next + 1) % len(generatedThumbs.order)
	generatedThumbs.images[key] = thumb
	return thumb
}

func newGeneratedImagePreview(item agent.ChatItem, state string, open func()) *generatedImagePreview {
	preview := &generatedImagePreview{box: container.NewVBox(), open: open}
	preview.update(item, state)
	return preview
}

func (preview *generatedImagePreview) update(item agent.ChatItem, state string) {
	if preview.progress != nil {
		preview.progress.Stop()
	}
	preview.box.Objects = nil
	if state == "running" || state == "pending" {
		if preview.progress == nil {
			preview.progress = widget.NewProgressBarInfinite()
		}
		preview.box.Add(surface(padded(18, 18, 18, 18, container.NewVBox(textLine("Creating your image…", 14, colMuted), preview.progress)), colCode, colBorderSoft, 12, 0))
		preview.progress.Start()
	} else if len(item.Images) > 0 {
		if thumb := cachedGeneratedThumb(item.Images[0].Data); thumb != nil {
			picture := canvas.NewImageFromImage(thumb)
			picture.FillMode = canvas.ImageFillContain
			picture.SetMinSize(fyne.NewSize(280, 280))
			preview.box.Add(surface(picture, colCode, colBorderSoft, 12, 0))
			preview.box.Add(newRow("Saved in generated-images · Open details", iconFolder, styleChip, preview.open))
		}
	}
	preview.box.Refresh()
}
