// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2"
)

// A long status under Loopy's face (a browser action's address) is cut
// with "…" at the sidebar's width, and never asks for more: the sidebar
// grew with it and pushed the face out of sight.
func TestLoopyStatusIsCutToTheSidebar(t *testing.T) {
	off := animationsOff
	animationsOff = true
	t.Cleanup(func() { animationsOff = off })
	window, _ := deleteTreeWindow(t)
	window.openLoopy()
	mode := window.loopy
	short := mode.sidebar.MinSize().Width
	mode.face("reading", "Preparing a browser action: https://dev.azure.com/some-organisation/some-project/_git/some-repository/pullrequest/12345")
	if wide := mode.sidebar.MinSize().Width; wide > short {
		t.Fatalf("the sidebar asks for %.0f with a long status, %.0f without", wide, short)
	}
	mode.status.box.Resize(fyne.NewSize(240, 20))
	shown := mode.status.text.Text
	if !strings.HasSuffix(shown, "…") || !strings.HasPrefix(shown, "Preparing a browser action") {
		t.Fatalf("shown %q: not cut with …", shown)
	}
	if mode.status.text.Position().X+mode.status.text.Size().Width > 240.5 {
		t.Errorf("the status runs past its width: ends at %.1f", mode.status.text.Position().X+mode.status.text.Size().Width)
	}
	mode.face("idle", "")
	mode.status.box.Resize(fyne.NewSize(241, 20))
	if mode.status.text.Text != "Awake · here when you need me" {
		t.Errorf("a short status shows %q", mode.status.text.Text)
	}
}
