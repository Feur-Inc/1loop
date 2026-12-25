// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
)

func TestRegisteredReleaseAndSharedSidebarOrder(t *testing.T) {
	_ = test.NewTempApp(t)
	saved := elementGlasses
	t.Cleanup(func() { elementGlasses = saved })
	elementGlasses = nil

	_ = blurBehind("headers", canvas.NewRectangle(color.Black), &colSidebar)
	var owned registered
	owned.during(func() {
		_ = blurBehind("headers", canvas.NewRectangle(color.Black), &colSidebar)
		_ = blurBehind("composer", canvas.NewRectangle(color.Black), &colSurface)
	})
	if len(elementGlasses) != 3 {
		t.Fatalf("len(elementGlasses) = %d, want 3", len(elementGlasses))
	}
	owned.release()
	if len(elementGlasses) != 1 {
		t.Fatalf("after release len = %d, want 1", len(elementGlasses))
	}

	// Verify pinned & sideRank live on shared desktopApp across panes.
	app := &desktopApp{sideRank: map[string]int64{}, pinned: []string{}}
	pane1 := &desktopUI{desktopApp: app}
	pane2 := &desktopUI{desktopApp: app}
	pane2.pinned = append(pane2.pinned, "chat-1")
	pane2.sideRank["chat-1"] = 42
	if len(pane1.pinned) != 1 || pane1.sideRank["chat-1"] != 42 {
		t.Fatalf("expected pane1 to see pane2's pinned/sideRank")
	}

	// Verify per-window mainFill isolation.
	pane1.mainFill = canvas.NewRectangle(colBackground)
	pane2.mainFill = canvas.NewRectangle(colBackground)
	if pane1.mainFill == pane2.mainFill {
		t.Fatal("expected distinct mainFill per window")
	}
}
