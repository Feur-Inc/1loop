// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"image"
	"net/url"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"

	"1loop/internal/gitrepo"
)

// links records where links go: the browser or the side panel.
func links(t *testing.T) (browser, panel *[]string) {
	browser, panel = &[]string{}, &[]string{}
	savedURL, savedReference := openURL, openReference
	t.Cleanup(func() { openURL, openReference = savedURL, savedReference })
	openURL = func(target *url.URL) error { *browser = append(*browser, target.String()); return nil }
	openReference = func(link string) { *panel = append(*panel, link) }
	return browser, panel
}

// tapRowNamed finds a button by its text.
func tapRowNamed(object fyne.CanvasObject, text string) *tapRow {
	switch object := object.(type) {
	case *tapRow:
		if object.text == text {
			return object
		}
	case *fyne.Container:
		for _, child := range object.Objects {
			if row := tapRowNamed(child, text); row != nil {
				return row
			}
		}
	}
	return nil
}

// "Open on GitHub" opens the browser; it showed the issue in the side
// panel again (#441). A link to an issue in text still opens the panel.
func TestOpenOnGitHubOpensTheBrowser(t *testing.T) {
	test.NewTempApp(t)
	browser, panel := links(t)
	address := "https://github.com/Feur-Inc/1loop/issues/441"
	ref, _ := referenceOf(address)
	view := referenceView(nil, &gitrepo.Detail{Item: gitrepo.Item{Ref: ref, URL: address, Title: "Open on GitHub", State: "open", Created: time.Now()}}, func() {})
	open := tapRowNamed(view, "Open on GitHub")
	if open == nil {
		t.Fatal("no Open on GitHub button")
	}
	open.onTap()
	if len(*browser) != 1 || (*browser)[0] != address || len(*panel) != 0 {
		t.Errorf("Open on GitHub: browser %q, side panel %q", *browser, *panel)
	}

	*browser = (*browser)[:0]
	openLink(address)
	if len(*panel) != 1 || len(*browser) != 0 {
		t.Errorf("link in text: browser %q, side panel %q", *browser, *panel)
	}
}

// A click on a picture of an issue or a pull request shows it in 1loop, in a
// table too, where the layer that selects text hid it; the text around it
// keeps the arrow.
func TestReferencePicturesOpenInTheApp(t *testing.T) {
	test.NewTempApp(t)
	browser, _ := links(t)
	withFetch(t, func(context.Context, string) (image.Image, error) {
		return image.NewRGBA(image.Rect(0, 0, 200, 100)), nil
	})
	var opened []string
	media := &mdMedia{open: func(title string, _ image.Image) { opened = append(opened, title) }}
	shot := "https://github.com/user-attachments/assets/shot"
	text := newMarkdownMediaView("Some text\n\n| Before | After |\n| - | - |\n| ![one]("+shot+"1) | ![two]("+shot+"2) |", media)
	page, layer := (&desktopUI{}).readable(text.box)
	window := test.NewTempWindow(t, page)
	window.Resize(fyne.NewSize(700, 500))
	var table *markdownTable
	for _, object := range text.box.Objects {
		if found, ok := object.(*markdownTable); ok {
			table = found
		}
	}
	waitFor(t, "the pictures", func() bool {
		loaded := 0
		table.eachPicture(func(picture *remoteImage) {
			if picture.picture.Image != nil {
				loaded++
			}
		})
		return loaded == 2
	})
	page.Refresh()
	layer.changed()
	table.eachPicture(func(picture *remoteImage) {
		at := table.Position().Add(picture.Position()).AddXY(10, 10)
		tap := layer.below(at)
		if tap == nil || tap.object != fyne.CanvasObject(picture) {
			t.Fatalf("under %v: %+v, want the picture", at, tap)
		}
		tap.object.(fyne.Tappable).Tapped(&fyne.PointEvent{})
	})
	if !slices.Equal(opened, []string{"one", "two"}) || len(*browser) != 0 {
		t.Errorf("opened %q, browser %q", opened, *browser)
	}
	if got := layer.Cursor(); got != desktop.DefaultCursor {
		t.Errorf("cursor %v over the text", got)
	}
}

// A click on the number copies it without its #.
func TestReferenceNumberCopies(t *testing.T) {
	test.NewTempApp(t)
	newRefNumber(nil, 911).Tapped(&fyne.PointEvent{})
	if got := fyne.CurrentApp().Clipboard().Content(); got != "911" {
		t.Errorf("copied %q", got)
	}
}
