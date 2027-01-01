// SPDX-License-Identifier: MPL-2.0

package ui

// The line under a working chat: what goes on, then the time it has taken.
// A long command is cut short before its time, never over it. A new activity
// rises in as the last one rises out; its time alone changes in place. What
// lasts is lit by a slow light, from left to right.

import (
	"regexp"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

const (
	activityTextSize = 14
	activityRoll     = 7 // how far a rolled text travels, in points
	activityClockGap = 5

	lightPass  = 4000 * time.Millisecond
	lightRest  = 1500 * time.Millisecond // between two passes
	lightWidth = 150
	lightBands = 6 // one inside the other, brighter towards the middle
	lightAlpha = 0.13
)

// lightAfter is how long an activity lasts before it is lit.
var lightAfter = 5 * time.Second

// countedTime is a time counted in the line: 45 s, 12 min 05 s, 2 h 21 min 05 s.
const countedTime = `(?:\d+ h )?(?:\d+ min )?\d+ s`

var (
	timedActivity = regexp.MustCompile(`(?s)^(.*…) (` + countedTime + `)$`)
	anyTime       = regexp.MustCompile(countedTime)
)

// splitActivity parts an activity from the time counted after it.
func splitActivity(text string) (what, spent string) {
	if parts := timedActivity.FindStringSubmatch(text); parts != nil {
		return parts[1], parts[2]
	}
	return text, ""
}

// sameActivity tells a time that moved on from a new activity.
func sameActivity(a, b string) bool {
	return a == b || anyTime.ReplaceAllString(a, "") == anyTime.ReplaceAllString(b, "")
}

// lastingActivity tells what goes on by itself from what is over, or waits
// for the user.
func lastingActivity(what string) bool {
	return strings.HasSuffix(what, "…") && !strings.HasPrefix(what, "Waiting for your ")
}

type workLine struct {
	widget.BaseWidget
	text        string // as given: what goes on and its time
	what, spent string
	shown       bool // on screen, with the ring

	label, clock *canvas.Text
	leaving      *canvas.Text // the last activity, on its way out
	progress     float32      // of the roll, 1 when still
	roll         *fyne.Animation

	// The light is the same text, brighter, seen through narrow windows:
	// only they move, so no glyph is drawn again.
	bands []*container.Clip
	wait  *time.Timer // until the light
	light *fyne.Animation
}

func newWorkLine() *workLine {
	line := &workLine{progress: 1}
	line.label, line.clock, line.leaving = textLine("", activityTextSize, colMuted), textLine("", activityTextSize, colMuted), textLine("", activityTextSize, colMuted)
	for i := range lightBands {
		band := container.NewClip(textLine("", activityTextSize, colText))
		band.Resize(fyne.NewSize(lightWidth*float32(lightBands-i)/lightBands, line.MinSize().Height))
		band.Hide()
		line.bands = append(line.bands, band)
	}
	line.ExtendBaseWidget(line)
	return line
}

func (line *workLine) SetText(text string) {
	if text == line.text {
		return
	}
	what, spent := splitActivity(text)
	if !sameActivity(what, line.what) {
		if line.text != "" && text != "" && line.Visible() && motionOn() {
			line.leaving.Text = strings.TrimSpace(line.label.Text + " " + line.clock.Text)
			stopMotion(&line.roll)
			line.roll = motion(180*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
				line.progress = p
				line.Refresh()
			})
		}
		line.dim()
	}
	line.text, line.what, line.spent = text, what, spent
	line.Refresh()
	line.awaitLight()
}

// setShown follows the line on and off the screen: the light only runs on it.
func (line *workLine) setShown(shown bool) {
	line.shown = shown
	if shown {
		line.awaitLight()
	} else {
		line.dim()
	}
}

// awaitLight lights an activity once it has lasted.
func (line *workLine) awaitLight() {
	if !line.shown || line.wait != nil || line.light != nil || !lastingActivity(line.what) {
		return
	}
	var wait *time.Timer
	wait = time.AfterFunc(lightAfter, func() {
		fyne.Do(func() {
			if line.wait != wait { // another activity meanwhile
				return
			}
			line.wait = nil
			if !motionOn() {
				return
			}
			line.light = fyne.NewAnimation(lightPass+lightRest, func(p float32) {
				line.lightAt(p * float32(lightPass+lightRest) / float32(lightPass))
			})
			line.light.Curve = fyne.AnimationLinear
			line.light.RepeatCount = fyne.AnimationRepeatForever
			line.light.Start()
		})
	})
	line.wait = wait
}

// lightAt puts the light at p of its way over the text, and off it past 1.
func (line *workLine) lightAt(p float32) {
	on := p <= 1 && motionOn()
	middle := p*(line.label.MinSize().Width+lightWidth) - lightWidth/2
	for _, band := range line.bands {
		if !on {
			band.Hide()
			continue
		}
		// Moved, never resized: a new size has the whole chat measured again.
		left := middle - band.Size().Width/2
		band.Move(fyne.NewPos(left, line.label.Position().Y))
		band.Content.Move(fyne.NewPos(-left, 0))
		band.Show()
	}
}

// dim puts the light out, and forgets the one awaited.
func (line *workLine) dim() {
	if line.wait != nil {
		line.wait.Stop()
		line.wait = nil
	}
	stopMotion(&line.light)
	for _, band := range line.bands {
		band.Hide()
	}
}

func (line *workLine) MinSize() fyne.Size {
	return fyne.NewSize(24, textSize("Ag", activityTextSize, fyne.TextStyle{}).Height)
}

func (line *workLine) CreateRenderer() fyne.WidgetRenderer { return &workLineRenderer{line} }

type workLineRenderer struct{ line *workLine }

func (renderer *workLineRenderer) Layout(size fyne.Size) {
	line := renderer.line
	width := size.Width
	if line.spent != "" {
		// Room for the widest digits: the text must not move with the time.
		room := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return '0'
			}
			return r
		}, line.spent)
		if !strings.Contains(room, "00 s") {
			room = "0" + room
		}
		width -= activityClockGap + textSize(room, activityTextSize, fyne.TextStyle{}).Width
	}
	line.label.Text = fitText(line.what, activityTextSize, fyne.TextStyle{}, fyne.Max(width, 1))
	line.clock.Text = line.spent
	rest := (size.Height - line.label.MinSize().Height) / 2
	y := rest + (1-line.progress)*activityRoll
	line.label.Move(fyne.NewPos(0, y))
	line.clock.Move(fyne.NewPos(line.label.MinSize().Width+activityClockGap, y))
	line.leaving.Move(fyne.NewPos(0, rest-line.progress*activityRoll))
	for _, band := range line.bands {
		band.Content.(*canvas.Text).Text = line.label.Text
	}
}

func (renderer *workLineRenderer) MinSize() fyne.Size { return renderer.line.MinSize() }

// Refresh fades the rolling texts in a few steps of opacity: each colour
// of a text is a texture of its own.
func (renderer *workLineRenderer) Refresh() {
	line := renderer.line
	line.label.Color = withAlpha(colMuted, quantize(line.progress, 4))
	line.clock.Color = line.label.Color
	line.leaving.Color = withAlpha(colMuted, quantize(1-line.progress, 4))
	if line.progress >= 1 {
		line.leaving.Text = ""
	}
	renderer.Layout(line.Size())
	for _, band := range line.bands {
		band.Content.(*canvas.Text).Color = withAlpha(colText, lightAlpha)
		band.Content.Refresh()
	}
	line.leaving.Refresh()
	line.label.Refresh()
	line.clock.Refresh()
}

func (renderer *workLineRenderer) Objects() []fyne.CanvasObject {
	objects := []fyne.CanvasObject{renderer.line.leaving, renderer.line.label, renderer.line.clock}
	for _, band := range renderer.line.bands {
		objects = append(objects, band)
	}
	return objects
}

func (renderer *workLineRenderer) Destroy() {}
