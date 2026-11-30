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
	"encoding/binary"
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
	// maxPicturePixels is the most pixels decoded: past it (a 50 MP photo
	// is 200 MB decoded), the picture is left out before anything is made.
	maxPicturePixels = 50_000_000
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
	if config.Width*config.Height > maxPicturePixels {
		return nil, "", false
	}
	// A phone's photo taken upright is stored on its side, with an EXIF
	// tag that says how to turn it: made again, the tag is lost, so the
	// picture is turned first (and is made again whenever it is turned).
	orientation := 1
	if mime == "image/jpeg" {
		orientation = exifOrientation(data)
	}
	sendable := mime == "image/png" || mime == "image/jpeg" || mime == "image/gif" || mime == "image/webp"
	if sendable && orientation == 1 && len(data) <= pictureBytes && max(config.Width, config.Height) <= pictureSide {
		return data, mime, true
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", false
	}
	for _, side := range []int{pictureSide, 1024, 640} {
		small := upright(shrink(img, side), orientation)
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

// exifOrientation reads a JPEG's EXIF orientation (1 to 8), 1 when it has
// none: the camera's way of saying the picture is to be turned.
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	for at := 2; at+4 <= len(data); {
		if data[at] != 0xFF {
			return 1
		}
		marker, size := data[at+1], int(data[at+2])<<8|int(data[at+3])
		if marker == 0xDA || size < 2 || at+2+size > len(data) { // the picture itself: no EXIF before it
			return 1
		}
		segment := data[at+4 : at+2+size]
		if marker == 0xE1 && len(segment) > 14 && string(segment[:6]) == "Exif\x00\x00" {
			return tiffOrientation(segment[6:])
		}
		at += 2 + size
	}
	return 1
}

// tiffOrientation reads the orientation tag (0x0112) of an EXIF block's
// first directory.
func tiffOrientation(tiff []byte) int {
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	dir := int(order.Uint32(tiff[4:8]))
	if dir < 8 || dir+2 > len(tiff) {
		return 1
	}
	count := int(order.Uint16(tiff[dir:]))
	for i := range count {
		entry := dir + 2 + 12*i
		if entry+12 > len(tiff) {
			return 1
		}
		if order.Uint16(tiff[entry:]) == 0x0112 {
			if value := int(order.Uint16(tiff[entry+8:])); value >= 1 && value <= 8 {
				return value
			}
			return 1
		}
	}
	return 1
}

// upright turns a picture as its EXIF orientation says.
func upright(img image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return img
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	ow, oh := w, h
	if orientation >= 5 { // turned a quarter: the sides swap
		ow, oh = h, w
	}
	out := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	for y := range h {
		for x := range w {
			var nx, ny int
			switch orientation {
			case 2: // mirrored
				nx, ny = w-1-x, y
			case 3: // upside down
				nx, ny = w-1-x, h-1-y
			case 4: // mirrored upside down
				nx, ny = x, h-1-y
			case 5: // mirrored, a quarter left
				nx, ny = y, x
			case 6: // a quarter right
				nx, ny = h-1-y, x
			case 7: // mirrored, a quarter right
				nx, ny = h-1-y, w-1-x
			case 8: // a quarter left
				nx, ny = y, w-1-x
			}
			out.Set(nx, ny, img.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return out
}
