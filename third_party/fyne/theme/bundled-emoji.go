//go:build !no_emoji

package theme

import (
	_ "embed"

	"fyne.io/fyne/v2"
)

// Twemoji.Mozilla.ttf (mozilla/twemoji-colr v0.7.0, Twemoji 15.1): vector
// COLR/CPAL colour emoji (1.5 MB vs 4.2 MB EmojiOneColor), bundled on every
// platform (Linux, Windows, macOS and WebAssembly) so emoji look the same
// everywhere without relying on host emoji fonts (1loop #751).
// Artwork: Twemoji (CC-BY 4.0); font packaging: mozilla/twemoji-colr (Apache-2.0 / MIT).
//
//go:embed font/Twemoji.Mozilla.ttf
var emojiFontData []byte

var emoji = &fyne.StaticResource{
	StaticName:    "Twemoji.Mozilla.ttf",
	StaticContent: emojiFontData,
}
