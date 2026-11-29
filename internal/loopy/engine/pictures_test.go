// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
)

// A picture the user sends reaches the model as a picture, not only its
// name; a file that is not one stays a name.
func TestPicturesReachTheModel(t *testing.T) {
	var mu sync.Mutex
	var last string
	e, _ := wake(t, t.TempDir(), func(m []heard) any {
		mu.Lock()
		last = m[len(m)-1].text()
		mu.Unlock()
		return "Je vois un carré rouge."
	})
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	img.Set(1, 1, color.NRGBA{R: 255, A: 255})
	var data bytes.Buffer
	png.Encode(&data, img)
	if err := e.folder.write("/inbox/photo.png", data.Bytes(), false); err != nil {
		t.Fatal(err)
	}
	if err := e.folder.write("/inbox/notes.txt", []byte("hello"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Send("qu'est-ce que c'est ?", []string{"/inbox/photo.png", "/inbox/notes.txt"}); err != nil {
		t.Fatal(err)
	}
	until(t, "answered", func() bool { return e.idle() && len(said(e)) > 0 })
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(last, "data:image/png;base64,") {
		t.Errorf("the model saw no picture: %.300s", last)
	}
	if strings.Count(last, "data:image/") != 1 || !strings.Contains(last, "/inbox/notes.txt") {
		t.Errorf("the text file should stay a name: %.300s", last)
	}
}
