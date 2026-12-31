// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/browser"
	"1loop/internal/remoteapi"
)

func TestPreviewScope(t *testing.T) {
	for _, test := range []struct{ root, home, file, want string }{
		{"/home/ana/shop", "/home/ana", "site/index.html", ""},
		{"/srv/shop", "/home/ana", "index.html", ""},
		{"/home/ana", "/home/ana", "shop/site/index.html", "shop/site"},
		{"/home/ana/", "/home/ana", "index.html", "index.html"},
		{"/home", "/home/ana", "ana/index.html", "ana/index.html"},
		{"/home", "/home/ana", "ana/shop/index.html", "ana/shop"},
		{"/", "/home/ana", "home/ana/index.html", "home/ana/index.html"},
		{"/", "/home/ana", "srv/index.html", "srv"},
		{"/home/an", "/home/ana", "index.html", ""},
		{`C:\Users\ana`, `C:\Users\ana`, "shop/index.html", "shop"},
		{"/srv/shop", "", "index.html", ""},
	} {
		if got := previewScope(test.root, test.home, test.file); got != test.want {
			t.Errorf("%s in %s: %q, not %q", test.file, test.root, got, test.want)
		}
	}
}

// A server that does not say its home folder may be giving it.
func TestServerPreviewScope(t *testing.T) {
	for _, test := range []struct{ root, home, file, want string }{
		{"/srv/shop", "/home/ana", "site/index.html", ""},
		{"/home/ana", "/home/ana", "shop/index.html", "shop"},
		{"/", "/root", "etc/index.html", "etc"},
		{"", "", "site/index.html", "site"},
		{"", "", "index.html", "index.html"},
	} {
		if got := serverPreviewScope(test.root, test.home, test.file); got != test.want {
			t.Errorf("%s in %q: %q, not %q", test.file, test.root, got, test.want)
		}
	}
}

// Closed while its browser is being tried again, a preview opens no page:
// nothing would close it.
func TestPreviewClosedDuringARetry(t *testing.T) {
	test.NewApp()
	window := test.NewWindow(nil)
	defer window.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	t.Setenv("ONELOOP_BROWSER", "none")
	ui := &desktopUI{desktopApp: &desktopApp{ctx: ctx}, window: window}
	preview, err := newHTMLPreview(ui, fileSource{list: func(context.Context, string) ([]remoteapi.FileEntry, error) { return nil, nil }}, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	var page *browser.Page
	fyne.DoAndWait(func() {
		preview.show(true)
		page = preview.page
		preview.retry()
		preview.close()
		preview.close()
	})
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		fyne.DoAndWait(func() {
			if preview.page != page {
				t.Fatal("a page opened after the end")
			}
		})
	}
}

func TestOpenPreviewedStaysInTheProject(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	for _, name := range []string{filepath.Join(root, "index.html"), filepath.Join(outside, "private.txt")} {
		if err := os.WriteFile(name, []byte("text"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	content, err := openPreviewed(root, filepath.Join(followed(root), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(content)
	content.Close()
	if string(data) != "text" || content.Path != "index.html" {
		t.Errorf("%q at %q", data, content.Path)
	}
	if _, err := openPreviewed(root, filepath.Join(followed(outside), "private.txt")); err == nil {
		t.Error("a file outside the project opened")
	}
	if os.Symlink(outside, filepath.Join(root, "link")) == nil {
		if _, err := openPreviewed(root, filepath.Join(followed(root), "link", "private.txt")); err == nil {
			t.Error("a link led out of the project")
		}
	}
	if _, err := openPreviewed(root, followed(root)); err == nil {
		t.Error("a folder opened")
	}
}

// Only an HTML file offers its preview, where there is a previewer. The page
// is on while its tab shows it, keeps running behind the code, and ends with
// its file.
func TestFileBrowserPreview(t *testing.T) {
	test.NewApp()
	window := test.NewWindow(nil)
	defer window.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := fileSource{
		name: "shop",
		list: func(context.Context, string) ([]remoteapi.FileEntry, error) { return nil, nil },
		preview: func(context.Context, string) (remoteapi.FilePreview, error) {
			return remoteapi.FilePreview{Text: "<p>code</p>"}, nil
		},
	}
	files := buildFileBrowser(ctx, window, source, nil, nil)
	window.SetContent(files.content)
	window.Resize(fyne.NewSize(600, 400))
	row := func(text string) *tapRow {
		for _, object := range test.LaidOutObjects(files.content) {
			if row, ok := object.(*tapRow); ok && row.text == text {
				return row
			}
		}
		return nil
	}
	page := func(name string) remoteapi.FileEntry { return remoteapi.FileEntry{Name: name, Path: name} }
	files.show(page("index.html"))
	if row("Preview") != nil {
		t.Error("a preview is offered with nothing to make it")
	}
	files.source.open = localPreviewFile(t.TempDir())
	made := 0
	ui := &desktopUI{desktopApp: &desktopApp{ctx: ctx}, window: window}
	files.previewer = func(source fileSource, file string) (*htmlPreview, error) {
		made++
		return newHTMLPreview(ui, source, file)
	}
	t.Setenv("ONELOOP_BROWSER", "none") // no browser here: the preview says so
	files.show(page("app.js"))
	if row("Preview") != nil {
		t.Error("a script has a preview")
	}
	files.setVisible(true)
	files.show(page("index.html"))
	if row("Preview") == nil || row("Code") == nil {
		t.Fatal("no preview offered")
	}
	row("Preview").onTap()
	shown := files.page
	if shown == nil || !shown.visible || !row("Preview").selected || row("Code").selected {
		t.Fatal("the page does not show")
	}
	deadline := time.Now().Add(10 * time.Second)
	for row("Try again") == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		fyne.DoAndWait(func() {})
	}
	if row("Try again") == nil {
		t.Error("no way to try again without a browser")
	}
	files.setVisible(false)
	if shown.visible {
		t.Error("the page draws while its tab is hidden")
	}
	files.setVisible(true)
	row("Code").onTap()
	if shown.visible || files.page != shown {
		t.Error("the page should wait behind the code")
	}
	row("Preview").onTap()
	if made != 1 || !shown.visible {
		t.Errorf("made %d times", made)
	}
	files.show(page("app.js"))
	if files.page != nil || shown.page.Life.Err() == nil {
		t.Error("the page outlives its file")
	}
}
