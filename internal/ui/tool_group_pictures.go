// SPDX-License-Identifier: MPL-2.0

package ui

// The pictures the calls of a group looked at, in small under it: the last
// ones on one line, all of them once the group is unfolded. A click opens
// one in the picture viewer.

import (
	"encoding/base64"
	"fmt"
	"image"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"

	"1loop/internal/agent"
	"1loop/internal/core"
)

const (
	groupPictureWidth  = float32(100) // the box a picture fits in
	groupPictureHeight = float32(56)
	groupPictureGap    = float32(6)
	groupPicturesLeft  = toolRowPadX + toolRowIcon + 8 // under the calls' words
	groupMoreWidth     = float32(44)                   // the "+3" before them
)

type groupPicture struct {
	part  core.ImagePart
	row   *toolRow
	size  fyne.Size
	at    fyne.Position
	tile  *pictureTile // made once in view
	cover *canvas.Rectangle
}

type groupPictures struct {
	list   []*groupPicture
	height float32 // with the gap above; 0 without pictures
	film   float32 // how far the line slid left to show the last ones
	hidden int     // the pictures before these
	wraps  bool
	more   *fyne.Container   // the "+3"
	tile   *canvas.Rectangle // behind it
	count  *canvas.Text      // in it
	view   *fyne.Container
}

// collect finds the pictures of the calls, keeping those already there.
func (pictures *groupPictures) collect(rows []*toolRow) {
	n := 0
	for _, row := range rows {
		for _, part := range row.item.Images {
			if n < len(pictures.list) && pictures.list[n].part == part {
				n++
				continue
			}
			size := pictureSize(part)
			if size.IsZero() {
				continue // not a picture that can be shown
			}
			pictures.list = append(pictures.list[:n], &groupPicture{part: part, row: row, size: size})
			n++
		}
	}
	pictures.list = pictures.list[:n]
}

// pictureSize is the size of a picture in the strip, from its header alone.
func pictureSize(part core.ImagePart) fyne.Size {
	header, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(part.Data)))
	if err != nil {
		return fyne.Size{}
	}
	return fitPictureBox(header.Width, header.Height, groupPictureWidth, groupPictureHeight)
}

// spread gives each picture its place in a column this wide: on lines when
// the group is open, else on one that slides to the last ones.
func (pictures *groupPictures) spread(column float32, wraps bool) {
	pictures.height, pictures.film, pictures.hidden, pictures.wraps = 0, 0, 0, wraps
	if len(pictures.list) == 0 {
		return
	}
	width := fyne.Max(groupPictureWidth, column-2*toolGroupPad-groupPicturesLeft-toolRowPadX)
	x, y := float32(0), groupPictureGap
	for _, picture := range pictures.list {
		if wraps && x > 0 && x+picture.size.Width > width {
			x, y = 0, y+groupPictureHeight+groupPictureGap
		}
		picture.at = fyne.NewPos(x, y+(groupPictureHeight-picture.size.Height)/2)
		x += picture.size.Width + groupPictureGap
	}
	pictures.height = y + groupPictureHeight
	if end := x - groupPictureGap; !wraps && end > width {
		room := width - groupMoreWidth - groupPictureGap
		for pictures.hidden < len(pictures.list)-1 && end-pictures.list[pictures.hidden].at.X > room {
			pictures.hidden++
		}
		pictures.film = pictures.list[pictures.hidden].at.X - groupMoreWidth - groupPictureGap
	}
}

func (pictures *groupPictures) box() *fyne.Container {
	if pictures.view == nil {
		pictures.view = container.NewWithoutLayout()
	}
	return pictures.view
}

// arrange draws the pictures in view: between top and bottom, and not under
// the line's "+3".
func (pictures *groupPictures) arrange(group *toolGroup, width, film, top, bottom float32) {
	var shown []fyne.CanvasObject
	left := float32(0)
	if pictures.hidden > 0 {
		left = groupMoreWidth
	}
	for _, picture := range pictures.list {
		at := picture.at.AddXY(-film, 0)
		if at.X+picture.size.Width < left+1 || at.X >= width || at.Y+picture.size.Height < top || at.Y > bottom {
			continue
		}
		if picture.tile == nil {
			picture.make(group)
		}
		picture.tile.Move(at)
		picture.tile.Resize(picture.size)
		picture.cover.Move(at)
		picture.cover.Resize(picture.size)
		_, _, _, alpha := picture.cover.FillColor.RGBA()
		if fill := withAlpha(colRaised, float32(alpha)/0xffff); picture.cover.FillColor != fill {
			picture.cover.FillColor = fill
			picture.cover.Refresh()
		}
		shown = append(shown, picture.tile, picture.cover)
	}
	if pictures.hidden > 0 {
		if pictures.more == nil {
			pictures.tile = canvas.NewRectangle(colRaised)
			pictures.tile.CornerRadius = pictureCorner(fyne.NewSize(groupMoreWidth, groupPictureHeight))
			pictures.count = textLine("", 12.5, colMuted)
			pictures.more = container.NewStack(pictures.tile, container.NewCenter(pictures.count), newTapArea(group.toggle))
		}
		if text := fmt.Sprintf("+%d", pictures.hidden); text != pictures.count.Text {
			pictures.count.Text = text
			pictures.count.Refresh()
			relayout(pictures.more)
		}
		if pictures.tile.FillColor != colRaised || pictures.count.Color != colMuted { // another theme since it was last in view
			pictures.tile.FillColor, pictures.count.Color = colRaised, colMuted
			pictures.tile.Refresh()
			pictures.count.Refresh()
		}
		pictures.more.Move(fyne.NewPos(0, groupPictureGap))
		pictures.more.Resize(fyne.NewSize(groupMoreWidth, groupPictureHeight))
		shown = append(shown, pictures.more)
	}
	box := pictures.box()
	if !slices.Equal(box.Objects, shown) {
		box.Objects = shown
		canvas.Refresh(box)
	}
}

// make draws the picture: a plain tile that clears once it is decoded.
func (picture *groupPicture) make(group *toolGroup) {
	picture.tile = newPictureTile(nil, picture.size, func() {
		verb, target, _ := agent.DescribeTool(picture.row.item, false)
		group.ui.openPicture(strings.TrimSpace(verb+" "+target), picture.part)
	}, nil)
	picture.cover = canvas.NewRectangle(colRaised)
	picture.cover.CornerRadius = pictureCorner(picture.size)
	group.ui.thumbnails.load(picture.part, func(img image.Image) {
		picture.tile.img = img
		picture.tile.Refresh()
		motion(toolGroupMotion, fyne.AnimationEaseOut, func(p float32) {
			picture.cover.FillColor = withAlpha(colRaised, 1-p)
			picture.cover.Refresh()
		})
	})
}
