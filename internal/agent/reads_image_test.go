// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"testing"

	"1loop/internal/core"
)

// A read that looks at a picture says so; a text read stays "Read" (#815).
func TestReadsImageVerb(t *testing.T) {
	cases := []struct {
		item         ChatItem
		running      bool
		image        bool
		verb, target string
	}{
		{ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"main.go"}`}, false, false, "Read", "main.go"},
		{ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"/tmp/shots/a0.png"}`}, false, true, "Looked at", "/tmp/shots/a0.png"},
		{ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"Photo.JPEG"}`}, true, true, "Looking at", "Photo.JPEG"},
		{ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"capture"}`, Images: []core.ImagePart{{Mime: "image/png"}}}, false, true, "Looked at", "capture"},
		{ChatItem{Kind: "tool", Tool: "read_file", Args: `{"path":"icon.svg"}`}, false, false, "Read", "icon.svg"},
		{ChatItem{Kind: "tool", Tool: "list_directory", Args: `{"path":"img.png"}`}, false, false, "", ""},
	}
	for _, c := range cases {
		if got := ReadsImage(c.item); got != c.image {
			t.Errorf("ReadsImage(%s %s) = %v, want %v", c.item.Tool, c.item.Args, got, c.image)
		}
		if c.verb == "" {
			continue
		}
		verb, target, _ := DescribeTool(c.item, c.running)
		if verb != c.verb || target != c.target {
			t.Errorf("DescribeTool(%s) = %q %q, want %q %q", c.item.Args, verb, target, c.verb, c.target)
		}
	}
}
