// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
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

// A phone's photo is made fit for the model: at most pictureSide pixels
// long and pictureBytes heavy; a small picture goes as it is; what is not a
// picture does not go.
func TestPicturesAreMadeFitForTheModel(t *testing.T) {
	big := image.NewNRGBA(image.Rect(0, 0, 4000, 3000))
	noise := rand.New(rand.NewPCG(1, 2)) // a photo does not compress much
	for i := range big.Pix {
		big.Pix[i] = byte(noise.UintN(256))
		if i%4 == 3 {
			big.Pix[i] = 255 // opaque
		}
	}
	var data bytes.Buffer
	png.Encode(&data, big)
	if data.Len() <= pictureBytes {
		t.Fatalf("the test picture is only %d bytes", data.Len())
	}
	out, mime, ok := forModel(data.Bytes())
	if !ok || mime != "image/jpeg" || len(out) > pictureBytes {
		t.Fatalf("%v %s %d bytes", ok, mime, len(out))
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || max(config.Width, config.Height) > pictureSide || config.Width*3 != config.Height*4 {
		t.Errorf("%+v %v", config, err)
	}
	small := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	data.Reset()
	png.Encode(&data, small)
	if out, mime, ok := forModel(data.Bytes()); !ok || mime != "image/png" || !bytes.Equal(out, data.Bytes()) {
		t.Errorf("a small picture was changed: %v %s", ok, mime)
	}
	if _, _, ok := forModel([]byte("not a picture")); ok {
		t.Error("text taken for a picture")
	}
}
