package painter_test

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/internal/painter"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// TestTwemojiCOLRRendersInColour verifies that the bundled Twemoji.Mozilla.ttf
// COLR/CPAL font is loaded by default and draws colourful (non-monochrome)
// emoji pixels via drawCOLRRun (1loop #751).
func TestTwemojiCOLRRendersInColour(t *testing.T) {
	test.NewTempApp(t)
	emoji := theme.DefaultEmojiFont()
	if emoji == nil || emoji.Name() != "Twemoji.Mozilla.ttf" {
		t.Fatalf("DefaultEmojiFont = %v, want Twemoji.Mozilla.ttf", emoji)
	}
	face := painter.CachedFontFace(fyne.TextStyle{}, nil, nil)
	img := image.NewNRGBA(image.Rect(0, 0, 680, 96))
	bg := color.NRGBA{0x18, 0x18, 0x1e, 0xff}
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	painter.DrawString(img, "Hello 😀 🚀 ❤️ 🔥 🎉 ✨", color.White, face.Fonts, 26, 2, fyne.TextStyle{})

	if out := os.Getenv("TWEMOJI_TEST_PNG"); out != "" {
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}

	// Verify colourful pixels were drawn (not just white/grey monochrome outlines).
	colorful := 0
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			c := img.NRGBAAt(x, y)
			if c == bg {
				continue
			}
			// Saturation check: max channel - min channel > 40 indicates colour.
			hi := c.R
			if c.G > hi {
				hi = c.G
			}
			if c.B > hi {
				hi = c.B
			}
			lo := c.R
			if c.G < lo {
				lo = c.G
			}
			if c.B < lo {
				lo = c.B
			}
			if int(hi)-int(lo) > 40 {
				colorful++
			}
		}
	}
	if colorful < 200 {
		t.Fatalf("expected colourful Twemoji pixels, found only %d", colorful)
	}
}
