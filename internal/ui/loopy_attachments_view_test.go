// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// A picture given to Loopy shows in its composer as in 1loop's: a tile with
// the picture itself, not a chip with its name; another file keeps a chip.
func TestLoopyComposerShowsPicturesAsIn1loop(t *testing.T) {
	off := animationsOff
	animationsOff = true
	t.Cleanup(func() { animationsOff = off })
	window, _ := deleteTreeWindow(t)
	window.openLoopy()
	mode := window.loopy
	picture := image.NewRGBA(image.Rect(0, 0, 2000, 1250)) // a photo: only a tile of it is kept
	for x := range 2000 {
		for y := range 1250 {
			picture.Set(x, y, color.RGBA{255, 176, 0, 255})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, picture); err != nil {
		t.Fatal(err)
	}
	mode.preview("/inbox/pasted.png", raw.Bytes())
	mode.preview("/inbox/notes.txt", []byte("not a picture"))
	if kept := mode.previews["/inbox/pasted.png"].Bounds(); kept.Dx() > 2*composerPictureWidth {
		t.Errorf("the composer keeps the picture %d pixels wide, not a tile", kept.Dx())
	}
	mode.files = []string{"/inbox/pasted.png", "/inbox/notes.txt"}
	mode.renderFiles()
	if !mode.fileTray.Visible() || len(mode.fileRow.Objects) != 2 {
		t.Fatalf("tray shown %v, %d items", mode.fileTray.Visible(), len(mode.fileRow.Objects))
	}
	if _, ok := mode.fileRow.Objects[0].(*pictureTile); !ok {
		t.Errorf("the picture shows as %T, not as 1loop's picture tile", mode.fileRow.Objects[0])
	}
	if _, ok := mode.fileRow.Objects[1].(*pictureTile); ok {
		t.Error("a text file shows as a picture")
	}
	mode.files = nil
	mode.renderFiles()
	if mode.fileTray.Visible() {
		t.Error("the tray stays with nothing in it")
	}
}
