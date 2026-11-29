// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

// The pictures the user sends, made fit for the model: a phone's photo is
// several MB and thousands of pixels wide; a model takes at most 5 MB a
// picture (Claude) and sees no more than about 1568 pixels. Sent as it is,
// it failed the whole turn and filled the store (the last messages keep
// their pictures).

import (
	"bytes"
	"image"
	_ "image/gif" // a decoder: what the user may send
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // a decoder too
)

const (
	// maxPictureFile is the biggest file read as a picture (the inbox takes
	// files up to 32 MB).
	maxPictureFile = 32 << 20
	// pictureSide is the longest side a picture is sent with.
	pictureSide = 1568
	// pictureBytes is the most a picture may weigh once encoded: under the
	// 5 MB a model takes, with room for base64.
	pictureBytes = 3_500_000
)

// forModel is a picture as the model gets it: as it is when it is small
// enough, else made smaller (JPEG, PNG when it has transparency). ok is
// false when it is not a picture, or stays too big.
func forModel(data []byte) (out []byte, mime string, ok bool) {
	mime = http.DetectContentType(data)
	if !strings.HasPrefix(mime, "image/") {
		return nil, "", false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", false
	}
	sendable := mime == "image/png" || mime == "image/jpeg" || mime == "image/gif" || mime == "image/webp"
	if sendable && len(data) <= pictureBytes && max(config.Width, config.Height) <= pictureSide {
		return data, mime, true
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", false
	}
	for _, side := range []int{pictureSide, 1024, 640} {
		small := shrink(img, side)
		var buf bytes.Buffer
		if opaque(small) {
			err, mime = jpeg.Encode(&buf, small, &jpeg.Options{Quality: 85}), "image/jpeg"
		} else {
			err, mime = png.Encode(&buf, small), "image/png"
		}
		if err == nil && buf.Len() <= pictureBytes {
			return buf.Bytes(), mime, true
		}
	}
	return nil, "", false
}

// shrink is img at most side pixels long.
func shrink(img image.Image, side int) image.Image {
	bounds := img.Bounds()
	longest := max(bounds.Dx(), bounds.Dy())
	if longest <= side {
		return img
	}
	out := image.NewNRGBA(image.Rect(0, 0, max(1, bounds.Dx()*side/longest), max(1, bounds.Dy()*side/longest)))
	xdraw.CatmullRom.Scale(out, out.Bounds(), img, bounds, xdraw.Src, nil)
	return out
}

// opaque says whether a picture has no transparency.
func opaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}
