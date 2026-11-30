// SPDX-License-Identifier: MPL-2.0

package ui

// Loopy's face in its sidebar, and what it is doing: awake, busy, waiting
// for the user, or asleep at night, when "zzZ" rise from it.

import (
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
)

// loopyHeroFace is the sidebar face's size: big enough to read its mood.
const loopyHeroFace = 104

// loopyMood is what the sidebar says of Loopy: a word, and the dot's colour.
type loopyMood struct {
	word string
	dot  color.NRGBA
}

// moodOf is the sidebar's status for a face state and Loopy's label.
func moodOf(state, label string) loopyMood {
	switch state {
	case "sleep":
		return loopyMood{"Asleep", colFaint}
	case "waiting", "blocked":
		if label == "" {
			label = "Waiting for you"
		}
		return loopyMood{label, colAmber}
	case "idle", "hello", "ack", "done", "ding", "":
		return loopyMood{"Awake · here when you need me", colAdded}
	}
	if label == "" {
		label = "Working"
	}
	return loopyMood{label, colLink} // thinking, reading, typing…
}

// moodPill is the dot and the word under the face. A long word (a browser
// action's address) is cut with "…" at the sidebar's width: it never makes
// the sidebar wider, which pushed the face out of sight.
type moodPill struct {
	dot  *canvas.Circle
	text *canvas.Text
	word string // what text shows whole, when it fits
	box  fyne.CanvasObject
}

func newMoodPill() *moodPill {
	pill := &moodPill{dot: canvas.NewCircle(colAdded), text: textLine("", 13, colMuted)}
	pill.box = container.New(moodPillLayout{pill}, pill.dot, pill.text)
	return pill
}

func (pill *moodPill) set(mood loopyMood) {
	if pill.word != mood.word {
		pill.word = mood.word
		pill.box.Refresh() // laid out again: the word is cut at the room it has
	}
	if pill.dot.FillColor != color.Color(mood.dot) {
		pill.dot.FillColor = mood.dot
		pill.dot.Refresh()
	}
}

// moodPillLayout centres the dot and the word, the word cut to the width.
type moodPillLayout struct{ pill *moodPill }

const moodDot, moodGap = 8, 6

func (layoutSpec moodPillLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	text := layoutSpec.pill.text
	// As narrow as a dot and "…": the sidebar's width decides the rest.
	return fyne.NewSize(moodDot+moodGap+textSize("…", text.TextSize, text.TextStyle).Width, textSize("Ag", text.TextSize, text.TextStyle).Height)
}

func (layoutSpec moodPillLayout) Layout(_ []fyne.CanvasObject, size fyne.Size) {
	pill := layoutSpec.pill
	shown := fitText(pill.word, pill.text.TextSize, pill.text.TextStyle, size.Width-moodDot-moodGap)
	if pill.text.Text != shown {
		pill.text.Text = shown
		pill.text.Refresh()
	}
	width := moodDot + moodGap + textSize(shown, pill.text.TextSize, pill.text.TextStyle).Width
	left := fyne.Max(0, (size.Width-width)/2)
	pill.dot.Resize(fyne.NewSquareSize(moodDot))
	pill.dot.Move(fyne.NewPos(left, (size.Height-moodDot)/2))
	pill.text.Resize(fyne.NewSize(width-moodDot-moodGap, size.Height))
	pill.text.Move(fyne.NewPos(left+moodDot+moodGap, (size.Height-pill.text.MinSize().Height)/2))
}

// sleepZ are the "zzZ" rising from the face while Loopy sleeps: three
// letters, each rising and fading in turn, slowly.
type sleepZ struct {
	letters []*canvas.Text
	layer   *fyne.Container
	anim    *fyne.Animation
	phase   float32
	on      bool
	shown   bool
}

func newSleepZ() *sleepZ {
	z := &sleepZ{}
	for i, size := range []float32{12, 16, 21} {
		letter := textLine("z", size, colTextSoft)
		if i == 2 {
			letter.Text = "Z"
		}
		letter.TextStyle = fyne.TextStyle{Bold: true}
		letter.Hide()
		z.letters = append(z.letters, letter)
	}
	z.layer = container.New(z, z.objects()...)
	return z
}

func (z *sleepZ) objects() []fyne.CanvasObject {
	objects := make([]fyne.CanvasObject, len(z.letters))
	for i, letter := range z.letters {
		objects[i] = letter
	}
	return objects
}

func (z *sleepZ) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.Size{} }

// Layout puts the letters up and right of the face, each at its point of
// the rise: the first low and faint, the last high and big.
func (z *sleepZ) Layout(_ []fyne.CanvasObject, size fyne.Size) {
	originX := size.Width/2 + loopyHeroFace*0.36
	originY := size.Height*0.42 + 4
	for i, letter := range z.letters {
		q := float32(math.Mod(float64(z.phase)+float64(i)/3, 1))
		if !motionOn() {
			q = float32(i+1) / 4 // still: a fixed "z z Z" going up
		}
		letter.Move(fyne.NewPos(originX+q*20, originY-q*40))
		letter.Resize(letter.MinSize())
		alpha := math.Sin(math.Pi * float64(q))
		ink := colTextSoft
		ink.A = uint8(float64(ink.A) * alpha)
		if letter.Color != color.Color(ink) {
			letter.Color = ink
			letter.Refresh()
		}
	}
}

// show turns the letters on while Loopy sleeps and is on screen.
func (z *sleepZ) show(asleep, onScreen bool) {
	run := asleep && onScreen
	if run == z.on && asleep == z.shown {
		return
	}
	z.on, z.shown = run, asleep
	for _, letter := range z.letters {
		if asleep {
			letter.Show()
		} else {
			letter.Hide()
		}
	}
	if z.anim != nil {
		z.anim.Stop()
		z.anim = nil
	}
	if run && motionOn() {
		z.anim = fyne.NewAnimation(3600*time.Millisecond, func(p float32) {
			z.phase = p
			z.Layout(nil, z.layer.Size())
		})
		z.anim.Curve = fyne.AnimationLinear
		z.anim.RepeatCount = fyne.AnimationRepeatForever
		z.anim.Start()
	}
	z.Layout(nil, z.layer.Size())
}
