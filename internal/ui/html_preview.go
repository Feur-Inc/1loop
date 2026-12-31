// SPDX-License-Identifier: MPL-2.0

package ui

// The Files tab's preview of an HTML file: the page itself, to look at and
// use, in a Chromium of its own (internal/htmlpreview says what the page can
// reach). On the desktop only: the browser client has no Chromium to run.

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/chromedp/cdproto/target"

	"1loop/internal/agent"
	"1loop/internal/browser"
	"1loop/internal/htmlpreview"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
)

// How often a shown preview looks for changes of its files: on this
// computer, and on a machine or a server, where each look is a request.
const (
	previewLocalEvery  = time.Second
	previewRemoteEvery = 3 * time.Second
	previewQuiet       = 1500 * time.Millisecond // no reload under the reader's hands
)

// htmlPreviews is what the window's previews share.
type htmlPreviews struct {
	proxy  *htmlpreview.Proxy
	engine *browser.Engine
}

// isHTML says whether a file is a page the preview shows.
func isHTML(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm", ".xhtml":
		return runtime.GOOS != "js"
	}
	return false
}

// previewEngine is the previews' Chromium, apart from Browser Use's: another
// process, a profile that goes with it, and no way out but the proxy.
func (ui *desktopUI) previewEngine() (*browser.Engine, *htmlpreview.Proxy, error) {
	if ui.previews.engine == nil {
		proxy, err := htmlpreview.Start(ui.ctx)
		if err != nil {
			return nil, nil, err
		}
		engine := browser.NewBrowserEngine(ui.ctx)
		engine.Proxy = proxy.Address()
		engine.Scale = float64(ui.window.Canvas().Scale())
		engine.IdleTimeout = browser.DefaultIdleTimeout
		ui.previews = htmlPreviews{proxy: proxy, engine: engine}
	}
	return ui.previews.engine, ui.previews.proxy, nil
}

// previewScope is the folder a page of the project root may read, relative
// to root: the project ("") unless that is the user's home folder or holds
// it, where the page gets its own folder only, or nothing beside itself.
func previewScope(root, home, file string) string {
	clean := func(name string) string {
		name = path.Clean(strings.ReplaceAll(name, `\`, "/"))
		if runtime.GOOS == "windows" {
			name = strings.ToLower(name)
		}
		return name
	}
	holds := func(folder string) bool {
		folder, home := clean(folder), clean(home)
		return folder == home || strings.HasPrefix(home, strings.TrimSuffix(folder, "/")+"/")
	}
	if home == "" || !holds(root) {
		return ""
	}
	if dir := path.Dir(file); dir != "." && !holds(path.Join(clean(root), dir)) {
		return dir
	}
	return file
}

// serverPreviewScope is previewScope for a server's project: root and home as
// the server says them. One that does not say its home folder (an older
// version, or not answered yet) may be giving it: the page gets its own
// folder only.
func serverPreviewScope(root, home, file string) string {
	if home == "" {
		root, home = "/", "/"
	}
	return previewScope(root, home, file)
}

// previewEntries are a folder's files, as the preview reads them.
func previewEntries(list func(context.Context, string) ([]remoteapi.FileEntry, error)) func(context.Context, string) ([]htmlpreview.Entry, error) {
	return func(ctx context.Context, folder string) ([]htmlpreview.Entry, error) {
		files, err := list(ctx, folder)
		if err != nil {
			return nil, err
		}
		entries := make([]htmlpreview.Entry, len(files))
		for i, file := range files {
			entries[i] = htmlpreview.Entry{Path: file.Path, Dir: file.Dir, Size: file.Size, Modified: file.Modified}
		}
		return entries, nil
	}
}

// htmlPreview is a page shown in the Files tab.
type htmlPreview struct {
	ui      *desktopUI
	file    string
	every   time.Duration
	site    *htmlpreview.Site
	page    *browser.Page
	view    *browserView // the page's screen, without the Browser tab's bars
	content *fyne.Container
	body    *fyne.Container // the screen, and what covers it
	cover   *fyne.Container // what the preview waits for, or why it is not there
	asking  *fyne.Container // the page's alert, confirm or prompt
	address *fitLabel
	size    *picker
	visible bool
	watch   context.CancelFunc
}

func newHTMLPreview(ui *desktopUI, source fileSource, file string) (*htmlPreview, error) {
	_, proxy, err := ui.previewEngine()
	if err != nil {
		return nil, err
	}
	files := htmlpreview.Source{List: previewEntries(source.list), Open: source.open, FoldCase: source.local && runtime.GOOS != "linux"}
	scope := ""
	if source.scope != nil {
		scope = source.scope(file)
	}
	preview := &htmlPreview{ui: ui, file: file, every: previewRemoteEvery, site: proxy.Add(files, file, scope)}
	if source.local {
		preview.every = previewLocalEvery
	}
	preview.address = newFitLabel(file, 12, colMuted)
	back := newRow("", iconBack, styleWindow, func() {
		preview.page.Async(preview.page.Back)
	})
	reload := newRow("", iconReload, styleWindow, func() {
		preview.site.Forget()
		preview.reload()
	})
	preview.size = newPicker(ui.window, "Fit panel", styleChip, nil)
	preview.size.Options = []string{"Fit panel", "Desktop", "Tablet", "Mobile"}
	preview.size.Details = map[string]string{"Fit panel": "Follow the panel size", "Desktop": "1280 × 800", "Tablet": "768 × 1024", "Mobile": "390 × 844"}
	preview.size.SetSelected("Fit panel")
	preview.size.onChanged = preview.resize
	bar := padded(0, 6, 10, 10, container.NewBorder(nil, nil, container.NewHBox(back, reload), preview.size.row, preview.address))
	preview.cover, preview.asking = container.NewStack(), container.NewStack()
	preview.body = container.NewStack()
	preview.content = container.NewBorder(bar, nil, nil, nil, preview.body)
	preview.start()
	return preview, nil
}

// start opens the page in a new tab of the previews' Chromium.
func (preview *htmlPreview) start() {
	ui := preview.ui
	page := browser.NewBrowserPage(browser.NewBrowserSession(ui.previews.engine), browser.Info{Adaptive: true, PixelRatio: float64(ui.window.Canvas().Scale())})
	preview.page = page
	preview.view = &browserView{window: ui.window, page: page, inputAllowed: func() bool { return !preview.asking.Visible() }}
	preview.view.screen = newBrowserScreen(preview.view)
	preview.asking.Hide()
	preview.body.Objects = []fyne.CanvasObject{preview.view.screen, preview.cover, preview.asking}
	preview.body.Refresh()
	preview.say("Opening the page…", false)
	here := func(run func()) {
		fyne.Do(func() {
			if page.Life.Err() == nil && preview.page == page {
				run()
			}
		})
	}
	page.Script = browser.SelectMenus
	page.OnFrame = preview.view.frame
	page.OnChange = func(info browser.Info) { here(func() { preview.changed(info) }) }
	page.OnDialog = func(dialog *browser.PageDialog) { here(func() { preview.ask(dialog) }) }
	page.OnClosed = func() { here(func() { preview.say("The page closed.", true) }) }
	// A link that opens a window opens here: there is one page to look at.
	page.OnPopup = func(id target.ID, _ string) { go page.CloseTarget(id) }
	page.OnWindowOpen = func(address string) {
		if strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://") {
			page.Async(func(ctx context.Context) error { return page.Open(ctx, address) })
		}
	}
	page.SetVisible(preview.visible)
	go page.Start()
	page.Async(func(ctx context.Context) error { return page.Open(ctx, preview.site.URL()) })
	preview.resize(preview.size.Selected)
}

func (preview *htmlPreview) resize(choice string) {
	width, height, mobile, adaptive := 0, 0, false, false
	switch choice {
	case "Desktop":
		width, height = 1280, 800
	case "Tablet":
		width, height = 768, 1024
	case "Mobile":
		width, height, mobile = 390, 844, true
	default:
		size := preview.view.screen.Size()
		if size.Width <= 0 { // its first layout sizes the page
			return
		}
		width, height, adaptive = max(240, min(3840, int(size.Width))), max(200, min(2160, int(size.Height))), true
	}
	page := preview.page
	page.Async(func(ctx context.Context) error { return page.Resize(ctx, width, height, mobile, adaptive) })
}

func (preview *htmlPreview) reload() {
	if preview.page.Failure() != "" || preview.page.Life.Err() != nil {
		preview.retry()
		return
	}
	page := preview.page
	if preview.asking.Visible() {
		preview.asking.Hide()
		go page.AnswerDialog(false, "")
	}
	page.Async(func(ctx context.Context) error { return page.Navigate(ctx, "reload", "") })
}

func (preview *htmlPreview) retry() {
	preview.page.Close()
	preview.say("Opening the page…", false)
	engine := preview.ui.previews.engine
	closed := preview.page
	go func() {
		engine.Retry()
		fyne.Do(func() {
			if preview.page == closed && preview.site != nil {
				preview.start()
			}
		})
	}()
}

// changed follows the page: its address, and its browser starting.
func (preview *htmlPreview) changed(info browser.Info) {
	screen := preview.view.screen
	screen.setWaking(info.Waking)
	screen.zoom.follow(info.URL)
	screen.Refresh()
	if file, ours := preview.site.File(info.URL); ours {
		preview.address.SetText(file)
	} else if info.URL != "about:blank" {
		preview.address.SetText(info.URL)
	}
	switch {
	case preview.page.Failure() != "":
		preview.say("The preview needs a browser, and it did not start: "+info.Error, true)
	case info.Status != "": // Chromium's first download
		preview.say(info.Status, false)
	case info.URL != "about:blank":
		preview.cover.Hide()
	}
}

// say covers the page with what is happening; again offers another try.
func (preview *htmlPreview) say(text string, again bool) {
	message := note(text)
	message.Alignment = fyne.TextAlignCenter
	column := container.NewVBox(message)
	if again {
		column.Add(container.NewCenter(newRow("Try again", nil, styleOutline, preview.retry)))
	}
	preview.cover.Objects = []fyne.CanvasObject{canvas.NewRectangle(colSurface), container.NewBorder(padded(60, 0, 24, 24, column), nil, nil, nil)}
	preview.cover.Show()
	preview.cover.Refresh()
}

// ask shows the page's dialog over it; the page stands still meanwhile.
func (preview *htmlPreview) ask(dialog *browser.PageDialog) {
	if dialog == nil {
		preview.asking.Hide()
		return
	}
	page := preview.page
	entry := widget.NewEntry()
	answer := func(accept bool) {
		preview.asking.Hide()
		text := entry.Text
		go func() {
			if err := page.AnswerDialog(accept, text); err != nil {
				platform.Devf("ui", "preview dialog: %v", err)
			}
		}()
	}
	buttons := container.NewHBox()
	message := note(dialog.Message)
	message.Importance = widget.MediumImportance
	column := container.NewVBox(textLine("The page says", 12, colMuted), message)
	if dialog.Kind == "prompt" {
		entry.SetText(dialog.Default)
		entry.OnSubmitted = func(string) { answer(true) }
		column.Add(entry)
	}
	if dialog.Kind != "alert" {
		buttons.Add(newRow("Cancel", nil, styleOutline, func() { answer(false) }))
	}
	buttons.Add(newRow("OK", nil, stylePrimary, func() { answer(true) }))
	column.Add(container.NewBorder(nil, nil, nil, buttons))
	card := surface(column, colPopover, colPopBorder, 12, 14)
	preview.asking.Objects = []fyne.CanvasObject{canvas.NewRectangle(withAlpha(colBackground, 0.45)), container.NewBorder(padded(24, 0, 24, 24, card), nil, nil, nil)}
	preview.asking.Show()
	preview.asking.Refresh()
	if dialog.Kind == "prompt" && preview.visible {
		preview.ui.window.Canvas().Focus(entry)
	}
}

// show says whether the preview is on screen: hidden, its page draws
// nothing and its files are not looked at.
func (preview *htmlPreview) show(visible bool) {
	if visible == preview.visible {
		return
	}
	preview.visible = visible
	preview.page.SetVisible(visible)
	if !visible {
		preview.watch()
		return
	}
	ctx, cancel := context.WithCancel(preview.ui.ctx)
	preview.watch = cancel
	go preview.site.Watch(ctx, preview.every, func() {
		// Not while the reader types or clicks in the page.
		for ctx.Err() == nil {
			var page *browser.Page
			fyne.DoAndWait(func() { page = preview.page })
			if last, _ := page.Used(); time.Since(last) >= previewQuiet {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		fyne.Do(func() {
			if ctx.Err() != nil {
				return
			}
			if _, ours := preview.site.File(preview.page.Snapshot().URL); ours { // not a site a link led to
				preview.reload()
			}
		})
	})
}

func (preview *htmlPreview) close() {
	if preview.site == nil {
		return
	}
	preview.show(false)
	preview.site.Close()
	preview.site = nil // a retry under way opens nothing any more
	preview.page.Close()
}

func (ui *desktopUI) previewFile(source fileSource, file string) (*htmlPreview, error) {
	return newHTMLPreview(ui, source, file)
}

// followed is a folder's path with its links followed, when it has any.
func followed(folder string) string {
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		return real
	}
	return folder
}

// localPreviewFile opens a file of a project of this computer for its page.
func localPreviewFile(root string) func(context.Context, string) (htmlpreview.Content, error) {
	return func(_ context.Context, file string) (htmlpreview.Content, error) {
		full, err := agent.WorkspacePath(root, file)
		if err != nil {
			return htmlpreview.Content{}, err
		}
		return openPreviewed(root, full)
	}
}

// openPreviewed opens a file of the project root, already resolved to full.
// os.Root follows no link out of the project, should one appear meanwhile.
func openPreviewed(root, full string) (htmlpreview.Content, error) {
	root = followed(root)
	relative, err := filepath.Rel(root, full)
	if err != nil {
		return htmlpreview.Content{}, err
	}
	folder, err := os.OpenRoot(root)
	if err != nil {
		return htmlpreview.Content{}, err
	}
	defer folder.Close()
	if info, err := folder.Stat(relative); err != nil || !info.Mode().IsRegular() { // opening a pipe would wait
		return htmlpreview.Content{}, fmt.Errorf("This file cannot be read")
	}
	file, err := folder.Open(relative)
	if err != nil {
		return htmlpreview.Content{}, err
	}
	return htmlpreview.Content{ReadSeekCloser: file, Path: filepath.ToSlash(relative)}, nil
}
