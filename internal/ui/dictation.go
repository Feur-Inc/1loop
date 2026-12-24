// SPDX-License-Identifier: MPL-2.0

package ui

// Dictation: the composer's microphone. A click records, a second one has
// the user's ChatGPT account write down what was said, at the cursor of the
// prompt, whatever model the chat uses. The account is the one whose
// settings turn Dictation on; without one the button is not there.

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"

	"1loop/internal/agent"
	"1loop/internal/microphone"
	"1loop/internal/platform"
)

type dictationState int

const (
	dictationIdle      dictationState = iota
	dictationStarting                 // the microphone is opening
	dictationRecording                // the user speaks
	dictationWriting                  // ChatGPT writes it down
	dictationFailed                   // it did not: the recording is kept, to try again
)

// microphoneRecording is a recording under way (microphone.Recording).
type microphoneRecording interface {
	Done() <-chan struct{}
	Stop() []byte
}

// The microphone and ChatGPT, variables for the tests.
var (
	openMicrophone = func(ctx context.Context, level func(float32)) (microphoneRecording, error) {
		return microphone.Start(ctx, level)
	}
	transcribeSpeech = func(ctx context.Context, backend *agent.App, conn agent.Connection, wav []byte) (string, error) {
		return backend.Transcribe(ctx, conn, wav)
	}
	dictationSupported = microphone.Supported
)

// dictation is one prompt's microphone: a button that opens into a pill
// with the voice's level and the time while it records.
type dictation struct {
	ui       *desktopUI
	entry    *chatEntry
	relayout func() // its width changed

	object *fyne.Container
	bg     *canvas.Rectangle
	mic    *tapRow // starts
	cancel *tapRow // throws the recording away
	done   *tapRow // writes it down, or tries again
	bars   []*canvas.Rectangle
	label  *canvas.Text

	state     dictationState
	open      float32 // 0 the button, 1 the pill
	openAnim  *fyne.Animation
	wave      *fyne.Animation // the bars while ChatGPT writes
	levels    []float32
	started   time.Time
	take      int // counts the recordings: what comes back late from another is dropped
	stop      context.CancelFunc
	recording microphoneRecording
	audio     []byte // the recording, once stopped
	draft     string // the conversation it is for
	then      func() // what to do once the text is in (send it)
}

const (
	dictationButton = 32 // the button, and the pill's height
	dictationSmall  = 28 // the pill's buttons
	dictationBars   = 18
	dictationBar    = 2.5
	dictationBarGap = 2
	dictationBarTop = 16 // the tallest bar
	dictationText   = 12.5
)

func newDictation(ui *desktopUI, entry *chatEntry, relayout func()) *dictation {
	d := &dictation{ui: ui, entry: entry, relayout: relayout, levels: make([]float32, dictationBars)}
	small := func(icon fyne.Resource, tap func(), tip func() string) *tapRow {
		button := newIconButton(icon, color.NRGBA{}, color.NRGBA{}, tap)
		button.iconPx, button.padPx = 16, 6
		button.onHover = func(in bool) { hoverTip(ui, button, in, tip()) }
		return button
	}
	d.mic = small(iconMicrophone, d.start, func() string { return "Dictate with your ChatGPT account" })
	d.mic.iconPx, d.mic.padPx = 18, 7
	d.cancel = small(iconClose, d.drop, func() string { return "Cancel · Esc" })
	d.done = small(iconCheck, func() { d.finish(nil) }, func() string {
		if d.state == dictationFailed {
			return "Try again"
		}
		return "Write the text"
	})
	d.bg = canvas.NewRectangle(color.Transparent)
	d.label = canvas.NewText("", colMuted)
	d.label.TextSize = dictationText
	objects := []fyne.CanvasObject{d.bg}
	for range dictationBars {
		bar := canvas.NewRectangle(colAmber)
		d.bars = append(d.bars, bar)
		objects = append(objects, bar)
	}
	d.object = &fyne.Container{Layout: dictationLayout{d}, Objects: append(objects, d.label, d.cancel, d.done, d.mic)}
	onRepaint = append(onRepaint, d.paint)
	d.paint()
	d.object.Hide()
	return d
}

// dictationLayout is the pill: cancel, the voice, the time, done. Opening
// or closing, it shows what has room in it.
type dictationLayout struct{ d *dictation }

func dictationLabelWidth() float32 {
	return textSize("Not written", dictationText, fyne.TextStyle{}).Width + 2 // the longest
}

const dictationWave = dictationBars*(dictationBar+dictationBarGap) - dictationBarGap

func dictationWidth() float32 {
	return 2 + dictationSmall + 4 + dictationWave + 8 + dictationLabelWidth() + 4 + dictationSmall + 2
}

func (l dictationLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(dictationButton+(dictationWidth()-dictationButton)*l.d.open, dictationButton)
}

func (l dictationLayout) Layout(_ []fyne.CanvasObject, size fyne.Size) {
	d := l.d
	d.bg.Resize(size)
	d.bg.CornerRadius = rounded(size.Height / 2)
	// The pill opens to the left: its parts keep their place from the right.
	left := size.Width - dictationWidth()
	place := func(object fyne.CanvasObject, x float32, at fyne.Size) {
		if left+x < -0.5 && d.open < 1 {
			x = -10000
		}
		object.Resize(at)
		object.Move(fyne.NewPos(left+x, (size.Height-at.Height)/2))
	}
	button := fyne.NewSquareSize(dictationSmall)
	place(d.cancel, 2, button)
	x := float32(2 + dictationSmall + 4)
	for i, bar := range d.bars {
		height := fyne.Max(dictationBar, d.levels[i]*dictationBarTop)
		bar.CornerRadius = dictationBar / 2
		place(bar, x+float32(i)*(dictationBar+dictationBarGap), fyne.NewSize(dictationBar, height))
	}
	x += dictationWave + 8
	place(d.label, x, fyne.NewSize(dictationLabelWidth(), d.label.MinSize().Height))
	place(d.done, dictationWidth()-2-dictationSmall, button)
	d.mic.Resize(fyne.NewSquareSize(dictationButton))
	d.mic.Move(fyne.NewPos(size.Width-dictationButton, 0))
}

// active says whether the microphone or ChatGPT is at work.
func (d *dictation) active() bool {
	return d != nil && (d.state == dictationStarting || d.state == dictationRecording || d.state == dictationWriting)
}

// sync shows the button when an account dictates, and hides it otherwise.
func (d *dictation) sync() {
	if d == nil {
		return
	}
	_, on := agent.DictationConnection(d.ui.connectionsList)
	on = on && dictationSupported || d.state != dictationIdle
	if on != d.object.Visible() {
		if on {
			d.object.Show()
		} else {
			d.object.Hide()
		}
		d.relayout()
	}
}

// syncDictation follows the connections in every composer.
func (ui *desktopUI) syncDictation() {
	for _, view := range ui.allPanes() {
		view.dictation.sync()
	}
	for _, window := range ui.allWindows() {
		if window.loopy != nil {
			window.loopy.dictation.sync()
		}
	}
}

// keepConnection puts a connection's changes in the list, or adds it. One
// account dictates: the others stop when it does.
func keepConnection(list []agent.Connection, saved agent.Connection) []agent.Connection {
	found := false
	for i := range list {
		if saved.Dictation {
			list[i].Dictation = false
		}
		if list[i].ID == saved.ID {
			list[i], found = cloneConnection(saved), true
		}
	}
	if !found {
		list = append(list, cloneConnection(saved))
	}
	return list
}

func (d *dictation) set(state dictationState) {
	d.state = state
	stopMotion(&d.wave)
	target := float32(1)
	switch state {
	case dictationIdle:
		target = 0
	case dictationStarting:
		clear(d.levels)
	case dictationWriting:
		d.writing()
	case dictationFailed:
		clear(d.levels)
	}
	d.done.icon = iconCheck
	if state == dictationFailed {
		d.done.icon = iconReload
	}
	d.done.disabled = state == dictationStarting || state == dictationWriting
	d.paint()
	d.sync()
	if d.open == target {
		return
	}
	stopMotion(&d.openAnim)
	from := d.open
	d.openAnim = motion(200*time.Millisecond, easeOutCubic, func(p float32) {
		d.open = from + (target-from)*p
		d.paint()
		d.relayout()
	})
}

// writing moves a slow wave along the bars while ChatGPT works.
func (d *dictation) writing() {
	still := func() {
		for i := range d.levels {
			d.levels[i] = 0.3
		}
	}
	if !motionOn() {
		still()
		return
	}
	d.wave = fyne.NewAnimation(1100*time.Millisecond, func(p float32) {
		for i := range d.levels {
			phase := 2 * math.Pi * (float64(p) - float64(i)/dictationBars)
			d.levels[i] = 0.3 + 0.25*float32(math.Sin(phase))
		}
		d.object.Refresh()
	})
	d.wave.Curve = fyne.AnimationLinear
	d.wave.RepeatCount = fyne.AnimationRepeatForever
	d.wave.Start()
}

// paint gives the parts the theme's colours and what they say now.
func (d *dictation) paint() {
	fade := func(c color.NRGBA, by float32) color.NRGBA {
		c.A = uint8(float32(c.A) * by)
		return c
	}
	inside := fyne.Max(0, 2*d.open-1) // the pill's parts, once it has half its room
	d.bg.FillColor = fade(overlay(0x0d), d.open)
	ink := colAmber
	if d.state != dictationRecording {
		ink = colMuted
	}
	for _, bar := range d.bars {
		bar.FillColor = fade(ink, inside)
	}
	switch d.state {
	case dictationStarting:
		d.label.Text = "Opening…"
	case dictationRecording:
		d.label.Text = dictationClock(time.Since(d.started))
	case dictationWriting:
		d.label.Text = "Writing…"
	case dictationFailed:
		d.label.Text = "Not written"
	}
	d.label.Color = fade(colMuted, inside)
	d.done.ink = color.NRGBA{}
	if d.state == dictationRecording || d.state == dictationFailed {
		d.done.ink = colAmber
	}
	show := func(object fyne.CanvasObject, on bool) {
		if on != object.Visible() {
			if on {
				object.Show()
			} else {
				object.Hide()
			}
		}
	}
	show(d.mic, d.open < 0.5)
	show(d.cancel, d.open >= 0.5)
	show(d.done, d.open >= 0.5)
	d.object.Refresh()
}

func dictationClock(d time.Duration) string {
	seconds := int(d / time.Second)
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

// start opens the microphone.
func (d *dictation) start() {
	ui := d.ui
	ui.tips.hide()
	if d.state != dictationIdle {
		return
	}
	if _, ok := agent.DictationConnection(ui.connectionsList); !ok {
		return
	}
	// One microphone: a recording in another pane ends, and is written there.
	if other := ui.dictating; other != nil && other != d {
		other.finish(nil)
	}
	ui.dictating = d
	d.take++
	take := d.take
	ctx, stop := context.WithCancel(ui.ctx)
	d.stop, d.audio, d.recording, d.then = stop, nil, nil, nil
	d.draft = d.entry.draftKey
	d.set(dictationStarting)
	d.focus()
	platform.Devf("dictation", "start")
	go func() {
		recording, err := openMicrophone(ctx, func(level float32) {
			fyne.Do(func() { d.heard(take, level) })
		})
		fyne.Do(func() {
			if take != d.take || d.state != dictationStarting {
				stop() // cancelled meanwhile
				return
			}
			if err != nil {
				d.drop()
				ui.notice("Dictation", err.Error())
				return
			}
			d.recording, d.started = recording, time.Now()
			d.set(dictationRecording)
		})
		if err != nil {
			return
		}
		<-recording.Done()
		// Ended by itself: ten minutes, or the microphone was unplugged.
		fyne.Do(func() {
			if take == d.take && d.state == dictationRecording {
				d.finish(nil)
			}
		})
	}()
}

// heard shows the voice's level, the newest at the right.
func (d *dictation) heard(take int, level float32) {
	if take != d.take || d.state != dictationRecording {
		return
	}
	copy(d.levels, d.levels[1:])
	d.levels[len(d.levels)-1] = level
	if clock := dictationClock(time.Since(d.started)); clock != d.label.Text {
		d.label.Text = clock
	}
	d.object.Refresh()
}

// drop throws the recording away, or what ChatGPT makes of it.
func (d *dictation) drop() {
	if d == nil || d.state == dictationIdle {
		return
	}
	d.ui.tips.hide()
	d.take++
	d.stop()
	d.audio, d.recording, d.then = nil, nil, nil
	if d.ui.dictating == d {
		d.ui.dictating = nil
	}
	d.set(dictationIdle)
}

// finish ends the recording and has it written in the prompt; then, when
// not nil, runs after that.
func (d *dictation) finish(then func()) {
	d.ui.tips.hide()
	switch d.state {
	case dictationStarting: // nothing was said yet
		d.drop()
		if then != nil {
			then()
		}
		return
	case dictationWriting:
		if then != nil {
			d.then = then
		}
		return
	case dictationIdle:
		return
	}
	if d.ui.dictating == d {
		d.ui.dictating = nil
	}
	d.then = then
	conn, ok := agent.DictationConnection(d.ui.connectionsList)
	if !ok { // turned off meanwhile
		d.drop()
		return
	}
	d.set(dictationWriting)
	d.focus()
	d.stop() // the microphone closes at once
	take, recording, audio, backend := d.take, d.recording, d.audio, d.ui.backend
	ctx, stop := context.WithCancel(d.ui.ctx)
	d.stop = stop
	go func() {
		defer stop()
		if audio == nil {
			audio = recording.Stop()
		}
		text, err := "", agent.ErrNothingHeard
		if !microphone.Silent(audio) {
			began := time.Now()
			text, err = transcribeSpeech(ctx, backend, conn, audio)
			platform.Devf("dictation", "%v of sound written in %v, error %v", microphone.Duration(audio), time.Since(began).Round(time.Millisecond), err)
		}
		fyne.Do(func() {
			if take != d.take {
				return // cancelled
			}
			if err != nil {
				d.audio = audio
				problem := err.Error()
				if errors.Is(err, agent.ErrNothingHeard) {
					d.drop()
				} else {
					problem += "\n\nYour recording is kept: the arrow beside the send button tries again."
					d.set(dictationFailed)
				}
				d.ui.notice("Dictation", problem)
				return
			}
			d.write(text)
		})
	}()
}

// write puts the text at the prompt's cursor, or at the end of the draft of
// the conversation it was said in, when another one shows now.
func (d *dictation) write(text string) {
	then := d.then
	d.drop()
	if d.entry.drafts != nil && d.entry.draftKey != d.draft {
		d.entry.drafts.set(d.draft, joinDictated(d.entry.drafts.get(d.draft), text, ""))
		return
	}
	d.entry.insertDictated(text)
	d.focus()
	if then != nil {
		then()
	}
}

// focus gives the prompt the keyboard back after a click on the pill (Enter
// and Esc go through it), unless the user is somewhere else by now.
func (d *dictation) focus() {
	if view := d.ui.window.Canvas(); view.Focused() == nil && (d.ui.prefs == nil || !d.ui.prefs.open) {
		view.Focus(d.entry)
	}
}

// before runs an action of the prompt (send, steer) after the dictation
// under way, if any: its text is part of the message.
func (d *dictation) before(action func()) func() {
	return func() {
		if d.active() {
			d.finish(action)
			return
		}
		action()
	}
}

// joinDictated puts text between two parts of a prompt, a space on each
// side where a word would touch another.
func joinDictated(before, text, after string) string {
	if last := []rune(before); len(last) > 0 && !unicode.IsSpace(last[len(last)-1]) && !strings.ContainsRune("([{«“\"'’/", last[len(last)-1]) {
		text = " " + text
	}
	if next := []rune(after); len(next) > 0 && !unicode.IsSpace(next[0]) && !unicode.IsPunct(next[0]) {
		text += " "
	}
	return before + text + after
}

// dictatedText is what a dictation pastes.
type dictatedText string

func (text dictatedText) Content() string { return string(text) }
func (dictatedText) SetContent(string)    {}

// insertDictated types text at the cursor, over the selection if there is
// one, as one step to undo.
func (entry *chatEntry) insertDictated(text string) {
	if entry.SelectedText() == "" {
		runes := []rune(entry.Text)
		at := min(entry.CursorTextOffset(), len(runes))
		before, after := string(runes[:at]), string(runes[at:])
		joined := joinDictated(before, text, after)
		text = joined[len(before) : len(joined)-len(after)]
	}
	if entry.drafts != nil {
		entry.history().last = time.Time{}
	}
	entry.Entry.TypedShortcut(&fyne.ShortcutPaste{Clipboard: dictatedText(text)})
	if entry.drafts != nil {
		entry.history().last = time.Time{}
	}
}
