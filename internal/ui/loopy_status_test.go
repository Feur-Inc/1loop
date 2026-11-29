// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

// The sidebar says plainly what Loopy is doing, with a dot of its colour.
func TestLoopyMood(t *testing.T) {
	for _, c := range []struct{ state, label, word string }{
		{"sleep", "Asleep", "Asleep"},
		{"idle", "Here when you need me", "Awake · here when you need me"},
		{"waiting", "Waiting for you", "Waiting for you"},
		{"thinking", "Thinking", "Thinking"},
	} {
		if got := moodOf(c.state, c.label); got.word != c.word {
			t.Errorf("%s: %q, want %q", c.state, got.word, c.word)
		}
	}
	if moodOf("sleep", "").dot == moodOf("idle", "").dot || moodOf("waiting", "").dot == moodOf("thinking", "").dot {
		t.Error("two moods share a dot's colour")
	}
}

// Asleep, "zzZ" rise up and right of the face, growing; awake, they go.
func TestSleepZ(t *testing.T) {
	test.NewTempApp(t)
	off := animationsOff
	animationsOff = true // still letters: their places do not depend on time
	t.Cleanup(func() { animationsOff = off })
	z := newSleepZ()
	z.layer.Resize(fyne.NewSize(260, 140))
	z.show(true, true)
	for i, letter := range z.letters {
		if !letter.Visible() {
			t.Fatalf("asleep, letter %d is hidden", i)
		}
		if letter.Position().X <= 130 || letter.Position().Y >= 70 {
			t.Errorf("letter %d at %v: not up and right of the face", i, letter.Position())
		}
		if i > 0 && (letter.Position().Y >= z.letters[i-1].Position().Y || letter.TextSize <= z.letters[i-1].TextSize) {
			t.Errorf("letter %d does not rise above the one before, bigger", i)
		}
	}
	z.show(false, true)
	for i, letter := range z.letters {
		if letter.Visible() {
			t.Fatalf("awake, letter %d still shows", i)
		}
	}
}
