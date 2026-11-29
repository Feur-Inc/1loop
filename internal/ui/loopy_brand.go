// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

// The logo at the top of the sidebar, in 1loop and in Loopy. Loopy's
// wordmark (assets/loopy-logo.png) keeps 1loop's "oop" pixels as they are
// and adds an L and a y in the logo's typeface (Space Grotesk Bold, its
// tracking): at the switch, only "1l" turns into "L", the y comes, and
// Loopy's face takes the ring's place. "oop" is one picture both logos
// share, never faded: it stays still, to the pixel, while the rest turns.

const brandHeight = 30

// brandOop is the band of columns both wordmarks share, "oop", in their
// artwork's pixels: from the gap after the "l" (or the "L") to the gap
// before Loopy's "y" (TestBrandLogosShareOop).
var brandOop = [2]int{787, 1436}

// brandMark is both logos stacked, one shown, over the "oop" they share.
type brandMark struct {
	oneloop, loopy *canvas.Image // each logo without "oop"
	oop            *canvas.Image
	face           *loopyFace
	inLoopy        bool
	anim           *fyne.Animation
}

func newBrandMark(inLoopy bool) *brandMark {
	mark := &brandMark{
		oneloop: inkedBrandPart("1loop-logo.png", brandHeight*1483.0/512.0, brandHeight, logoPart{brandOop[0], brandOop[1], false}),
		loopy:   inkedBrandPart("loopy-logo.png", brandHeight*1668.0/512.0, brandHeight, logoPart{brandOop[0], brandOop[1], false}),
		oop:     inkedBrandPart("1loop-logo.png", brandHeight*1483.0/512.0, brandHeight, logoPart{brandOop[0], brandOop[1], true}),
		// The ring is centred at (100, 100) of the logo's 248 high view,
		// 24 in from its edge, with a radius of 76.7; the face's ring is
		// 0.3 of its picture.
		face:    newLoopyFace(76.67*brandHeight/248/0.3, "idle", false, true),
		inLoopy: inLoopy,
	}
	onRepaint = append(onRepaint, mark.face.recolour)
	mark.set(1)
	return mark
}

// set shows the mark's own logo by t, the other one by 1-t.
func (mark *brandMark) set(t float32) {
	own, other := mark.layer(mark.inLoopy), mark.layer(!mark.inLoopy)
	for _, image := range own {
		image.Translucency = float64(1 - t)
		image.Refresh()
	}
	for _, image := range other {
		image.Translucency = float64(t)
		image.Refresh()
	}
}

func (mark *brandMark) layer(loopy bool) []*canvas.Image {
	if loopy {
		return []*canvas.Image{mark.loopy, mark.face.image}
	}
	return []*canvas.Image{mark.oneloop}
}

// reveal fades from the other space's logo into this one's.
func (mark *brandMark) reveal() {
	if mark.anim != nil {
		mark.anim.Stop()
	}
	mark.set(0)
	mark.anim = motion(320*time.Millisecond, fyne.AnimationEaseInOut, mark.set)
}

func (mark *brandMark) object() fyne.CanvasObject {
	return &fyne.Container{Layout: mark, Objects: []fyne.CanvasObject{mark.oneloop, mark.loopy, mark.oop, mark.face.image}}
}

// MinSize is the shown logo's: 1loop's header does not change.
func (mark *brandMark) MinSize([]fyne.CanvasObject) fyne.Size {
	if mark.inLoopy {
		return mark.loopy.MinSize()
	}
	return mark.oneloop.MinSize()
}

func (mark *brandMark) Layout(_ []fyne.CanvasObject, _ fyne.Size) {
	mark.oneloop.Move(fyne.NewPos(0, 0))
	mark.oneloop.Resize(mark.oneloop.MinSize())
	mark.loopy.Move(fyne.NewPos(0, 0))
	mark.loopy.Resize(mark.loopy.MinSize())
	mark.oop.Move(fyne.NewPos(0, 0))
	mark.oop.Resize(mark.oop.MinSize())
	face := mark.face.image.MinSize()
	centre := float32(124) * brandHeight / 248
	mark.face.image.Move(fyne.NewPos(centre-face.Width/2, centre-face.Height/2))
	mark.face.image.Resize(face)
}

// spaceIcons are the space switch menu's icons, by space and ink: 1loop's
// ring, Loopy's face, as pictures in their own colours (tinted leaves a
// PNG as it is).
var spaceIcons = map[string]fyne.Resource{}

// spaceIcon is the icon of the space switch's row for 1loop or Loopy.
func spaceIcon(loopy bool) fyne.Resource {
	const px = 48 // the menu's 16 pt icon, sharp at three times
	ink := currentArtInk()
	key := fmt.Sprintf("%v/%s/%s", loopy, ink.key(), faceInkKey(false))
	if icon := spaceIcons[key]; icon != nil {
		return icon
	}
	var picture image.Image
	name := "space-1loop.png"
	if loopy {
		name = "space-loopy.png"
		pose := faceStates["idle"].pose(1.5)
		pose.blink = 1
		// The same ring as 1loop's icon, at the same size: the face's ring
		// is 71% of its picture across (with its stroke, drawLoopy), the
		// icon's 86% (assets/1loop-ring.png): the face is drawn 1.21 times
		// as big and its middle kept; the eye on the ring stays inside.
		whole := px * 121 / 100
		face := frozenFace(pose, whole, "idle", false)
		margin := (whole - px) / 2
		cut := image.NewNRGBA(image.Rect(0, 0, px, px))
		draw.Draw(cut, cut.Rect, face, face.Bounds().Min.Add(image.Pt(margin, margin)), draw.Src)
		picture = cut
	} else if art := logoArt("1loop-ring.png"); art != nil {
		picture = scaleTo(ink.draw(art), px, px)
	}
	var data bytes.Buffer
	if picture == nil || png.Encode(&data, picture) != nil {
		return blankIcon
	}
	if len(spaceIcons) > 8 {
		clear(spaceIcons)
	}
	icon := fyne.NewStaticResource(name, data.Bytes())
	spaceIcons[key] = icon
	return icon
}
