// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"1loop/internal/agent"
)

// An image read shows a picture, a text read the document (#815).
func TestItemGlyphTellsImageReads(t *testing.T) {
	text := agent.ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"main.go"}`}
	image := agent.ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"shot.png"}`}
	if itemGlyph(text) != iconDocument {
		t.Error("a text read lost the document glyph")
	}
	if itemGlyph(image) != iconPicture {
		t.Error("an image read does not show the picture glyph")
	}
	if itemGlyph(agent.ChatItem{Kind: "tool", Tool: "shell"}) != iconTerminal {
		t.Error("other tools changed glyph")
	}
}
