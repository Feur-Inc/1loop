package painter_test

import (
	"image"
	"image/color"
	"strings"
	"sync"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/internal/painter"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// 1loop: a text measured beside the interface has the size the interface
// finds, and one its font does not cover is left to the interface.
func TestTextMeasurer(t *testing.T) {
	test.NewTempApp(t)
	fonts := map[fyne.TextStyle]fyne.Resource{}
	styles := []fyne.TextStyle{{}, {Bold: true}, {Italic: true}, {Monospace: true}}
	for _, style := range styles {
		fonts[style] = theme.CurrentForWidget(nil).Font(style)
	}
	type key struct {
		text  string
		style fyne.TextStyle
	}
	type result struct {
		size fyne.Size
		base float32
	}
	var results sync.Map
	done := make(chan struct{})
	for i := 0; i < 3; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			measure := driver.TextMeasurer(fonts)
			for _, style := range styles {
				for _, text := range []string{"word", "AVAST", "(ünïcödé)", " ", "", "a line of code() {", strings.Repeat("long", 200)} {
					size, base, ok := measure(text, 13.5, style)
					if !ok {
						t.Errorf("%q in %+v was not measured", text, style)
					}
					results.Store(key{text, style}, result{size, base})
				}
				if _, _, ok := measure("a 🚀", 13.5, style); ok {
					t.Errorf("an emoji was measured with the text's font")
				}
			}
		}()
	}
	for i := 0; i < 3; i++ {
		<-done
	}
	results.Range(func(k, v any) bool {
		size, base := painter.RenderedTextSize(k.(key).text, 13.5, k.(key).style, nil)
		if got := v.(result); got.size != size || got.base != base {
			t.Errorf("%q in %+v: %v, want %v at %v", k.(key).text, k.(key).style, got, size, base)
		}
		return true
	})
}

// 1loop: a shaper kept from one text to the next measures and draws each as
// a new one does, whatever font, size or script it met before.
func TestShapersKeptGiveTheSame(t *testing.T) {
	test.NewTempApp(t)
	texts := []string{"word", "AVAST fi", "a\tb", "é à ü", "a 🚀 b\tc", "日本語", "שלום", "", " ", "x = 1;"}
	type drawn struct {
		size   fyne.Size
		base   float32
		pixels string
	}
	draw := func(text string, size float32, style fyne.TextStyle) drawn {
		face := painter.CachedFontFace(style, nil, nil)
		measured, base := painter.MeasureString(face.Fonts, text, size, style)
		img := image.NewNRGBA(image.Rect(0, 0, 200, 40))
		painter.DrawString(img, text, color.Black, face.Fonts, size, 1, style)
		return drawn{measured, base, string(img.Pix)}
	}
	each := func(do func(text string, size float32, style fyne.TextStyle)) {
		for _, style := range []fyne.TextStyle{{}, {Bold: true}, {Monospace: true}} {
			for _, size := range []float32{11, 13.5, 24} {
				for _, text := range texts {
					do(text, size, style)
				}
			}
		}
	}
	type key struct {
		text  string
		size  float32
		style fyne.TextStyle
	}
	alone := map[key]drawn{}
	each(func(text string, size float32, style fyne.TextStyle) {
		painter.DropShapers()
		alone[key{text, size, style}] = draw(text, size, style)
	})
	for i := 0; i < 2; i++ {
		each(func(text string, size float32, style fyne.TextStyle) {
			if got := draw(text, size, style); got != alone[key{text, size, style}] {
				t.Errorf("%q at %v in %+v differs after other texts", text, size, style)
			}
		})
	}
}

type otherFont struct {
	fyne.Theme
	font fyne.Resource
}

func (other otherFont) Font(fyne.TextStyle) fyne.Resource { return other.font }

// 1loop: the texts under a theme of their own share the fonts they have in
// common with the app, and with one another.
func TestOverriddenTextsShareFonts(t *testing.T) {
	test.NewTempApp(t)
	face := func(th fyne.Theme) *painter.FontCacheItem {
		text := canvas.NewText("text", color.Black)
		container.NewThemeOverride(container.NewStack(text), th)
		return painter.CachedFontFace(fyne.TextStyle{}, nil, text)
	}
	app := painter.CachedFontFace(fyne.TextStyle{}, nil, nil)
	if face(struct{ fyne.Theme }{test.Theme()}) != app {
		t.Error("the same font is read again")
	}
	mono := theme.DefaultTextMonospaceFont()
	own := otherFont{test.Theme(), fyne.NewStaticResource(mono.Name(), mono.Content())}
	first := face(own)
	if first == app {
		t.Error("the theme's own font is not used")
	}
	if face(own) != first {
		t.Error("the theme's own font is read again")
	}
}

// 1loop: a theme may lack the font of a style: its texts are only left to the
// interface.
func TestTextMeasurerWithoutAFont(t *testing.T) {
	test.NewTempApp(t)
	bold := fyne.TextStyle{Bold: true}
	measure := driver.TextMeasurer(map[fyne.TextStyle]fyne.Resource{{}: theme.DefaultTextFont(), bold: nil})
	if _, _, ok := measure("text", 14, bold); ok {
		t.Error("measured with no font")
	}
	if _, _, ok := measure("text", 14, fyne.TextStyle{}); !ok {
		t.Error("the font there is was not used")
	}
}
