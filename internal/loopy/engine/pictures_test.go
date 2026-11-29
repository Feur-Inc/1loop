// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"runtime"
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

// A phone's photo taken upright is stored on its side with an EXIF tag:
// the model gets it turned upright, the tag being lost when it is made
// again.
func TestPicturesComeUpright(t *testing.T) {
	stored := image.NewNRGBA(image.Rect(0, 0, 40, 20)) // the left half red, the right half blue
	for y := range 20 {
		for x := range 40 {
			c := color.NRGBA{255, 0, 0, 255}
			if x >= 20 {
				c = color.NRGBA{0, 0, 255, 255}
			}
			stored.Set(x, y, c)
		}
	}
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, stored, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	// EXIF, big-endian, one entry: orientation 6 (turn a quarter right).
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 6, 0, 0, 0, 0, 0, 0, 0, 0}
	app1 := append([]byte("Exif\x00\x00"), tiff...)
	segment := append([]byte{0xFF, 0xE1, byte((len(app1) + 2) >> 8), byte(len(app1) + 2)}, app1...)
	photo := append(append([]byte{0xFF, 0xD8}, segment...), plain.Bytes()[2:]...)
	if got := exifOrientation(photo); got != 6 {
		t.Fatalf("orientation %d, want 6", got)
	}
	out, _, ok := forModel(photo)
	if !ok {
		t.Fatal("left out")
	}
	img, _, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 20 || b.Dy() != 40 {
		t.Fatalf("%dx%d, want 20x40 (upright)", b.Dx(), b.Dy())
	}
	if r, _, bl, _ := img.At(10, 5).RGBA(); r < bl { // the left of the stored picture is now its top
		t.Error("turned the wrong way: the top is not red")
	}
	if exifOrientation(plain.Bytes()) != 1 {
		t.Error("a picture without EXIF is turned")
	}
}

// A picture of too many pixels is left out before it is decoded: a 50 MP
// photo is 200 MB once decoded. This one is a real 60 MP picture of a few
// KB (black, one bit a pixel): decoding it would take 60 MB.
func TestHugePicturesAreLeftOut(t *testing.T) {
	const w, h = 10000, 6000
	var raw bytes.Buffer
	z := zlib.NewWriter(&raw)
	row := make([]byte, 1+w/8) // its filter byte, then 1 bit a pixel
	for range h {
		z.Write(row)
	}
	z.Close()
	var data bytes.Buffer
	data.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, body []byte) {
		binary.Write(&data, binary.BigEndian, uint32(len(body)))
		data.WriteString(kind)
		data.Write(body)
		binary.Write(&data, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(kind), body...)))
	}
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header[0:], w)
	binary.BigEndian.PutUint32(header[4:], h)
	header[8], header[9] = 1, 0 // 1 bit, grey
	chunk("IHDR", header)
	chunk("IDAT", raw.Bytes())
	chunk("IEND", nil)
	if config, err := png.DecodeConfig(bytes.NewReader(data.Bytes())); err != nil || config.Width != w {
		t.Fatalf("not a picture: %v %v", config, err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, _, ok := forModel(data.Bytes())
	runtime.ReadMemStats(&after)
	if ok {
		t.Error("a 60 MP picture is sent")
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 20<<20 {
		t.Errorf("%d MB taken to leave it out: it was decoded", used>>20)
	}
}
