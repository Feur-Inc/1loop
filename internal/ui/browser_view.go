// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"strconv"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"1loop/internal/browser"
)

var (
	iconBrowser = lineIcon("browser", `<circle cx="8" cy="8" r="5.5"/><path d="M2.5 8h11M8 2.5c3 3 3 8 0 11-3-3-3-8 0-11"/>`)
	iconBack    = lineIcon("back", `<path d="m9.5 3.5-4.5 4.5 4.5 4.5"/>`)
	iconForward = lineIcon("forward", `<path d="m6.5 3.5 4.5 4.5-4.5 4.5"/>`)
	iconReload  = lineIcon("reload", `<path d="M12.7 6A5 5 0 1 0 13 9M12.7 2.7V6H9.4"/>`)
	// The agent's pointer: rounded, amber, with a dark edge and a soft
	// shadow; the phone draws the same (android Panel.kt, AgentCursor).
	iconModelCursor = fyne.NewStaticResource("model-browser-cursor.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`+
		`<path fill="#000000" fill-opacity="0.35" d="M2.00 3.00 L21.50 12.12 Q23.12 12.88 21.38 13.62 L13.75 16.25 L10.38 23.75 Q9.62 25.38 9.00 23.62 Z"/>`+
		`<path fill="#FFB000" stroke="#121212" stroke-width="1.5" stroke-linejoin="round" d="M1.00 1.00 L20.50 10.12 Q22.12 10.88 20.38 11.62 L12.75 14.25 L9.38 21.75 Q8.62 23.38 8.00 21.62 Z"/></svg>`))
)

type browserView struct {
	inputAllowed  func() bool
	window        fyne.Window
	clipboardMenu bool
	widget.BaseWidget
	page           *browser.Page
	panel          *toolPanel
	chat           *conversation
	content        fyne.CanvasObject
	screen         *browserScreen
	address        *widget.Entry
	dimensions     *widget.Entry
	mode           *picker
	status         *canvas.Text
	console        *fyne.Container
	consoleScroll  *container.Scroll
	consoleVisible bool
	frameMu        sync.Mutex
	latest         image.Image
	framePending   bool
	logPending     bool
}

func (panel *toolPanel) browserTab(chat *conversation, info browser.Info, tabs []panelTab) panelTab {
	return panel.browserTabAttached(chat, info, tabs, "")
}

func (panel *toolPanel) browserTabAttached(chat *conversation, info browser.Info, tabs []panelTab, attach target.ID) panelTab {
	info.PixelRatio = float64(panel.ui.window.Canvas().Scale())
	if panel.ui.browser == nil {
		panel.ui.browser = browser.NewBrowserEngine(panel.ui.ctx)
		panel.ui.browser.Scale = float64(panel.ui.window.Canvas().Scale())
		panel.ui.browser.IdleTimeout = browser.DefaultIdleTimeout // its tabs sleep, Chrome closes
	}
	var session *browser.Session
	for _, tab := range tabs {
		if tab.browser != nil && tab.browser.Life.Err() == nil {
			session = tab.browser.Session
			break
		}
	}
	if session == nil {
		engine := panel.ui.browser
		if chat != nil && chat.ID == loopyChatID {
			engine = panel.ui.loopyBrowser()
		}
		session = browser.NewBrowserSession(engine)
	}
	page := browser.NewBrowserPage(session, info)
	page.AttachTarget = attach
	if chat != nil && chat.ID == loopyChatID {
		page.Record() // for its inspector and its scripts
	}
	view := newBrowserView(panel, chat, page)
	page.View = view
	page.OnFrame = view.frame
	page.OnChange = func(info browser.Info) {
		fyne.Do(func() {
			if page.Life.Err() != nil {
				return
			}
			view.changed(info)
		})
	}
	page.OnCursor = func(x, y float64) {
		fyne.Do(func() {
			if page.Life.Err() != nil {
				return
			}
			view.screen.glide(x, y)
		})
	}
	page.OnPopup = func(id target.ID, url string) {
		fyne.Do(func() {
			if page.Life.Err() != nil {
				return
			}
			state := panel.stateOf(view.chat)
			tabs, active := state.tabs, state.active
			if view.chat == panel.owner {
				tabs, active = panel.tabs, panel.active
			}
			// It comes in front only of the page that opened it: a click of the
			// model behind another tab must not take the user off that tab.
			front := active >= 0 && active < len(tabs) && tabs[active].browser == page
			tab := panel.browserTabAttached(view.chat, browser.Info{URL: url, Adaptive: true}, tabs, id)
			tabs = append(tabs, tab)
			if front {
				active = len(tabs) - 1
			}
			state.tabs, state.active = tabs, active
			if view.chat == panel.owner {
				panel.tabs, panel.active = tabs, active
				panel.render()
			}
			panel.ui.save()
		})
	}
	page.OnClosed = func() { fyne.Do(func() { panel.removeBrowser(view.chat, page) }) }
	page.OnLogs = view.logsChanged
	go page.Start()
	workspace := panel.ui.cfg.Workspace
	if chat != nil {
		workspace = chat.Config.Workspace
	}
	return panelTab{kind: "browser", title: "Browser", icon: iconBrowser, browser: page, workspace: workspace, content: view}
}

func (panel *toolPanel) openBrowser() {
	tab := panel.browserTab(panel.owner, browser.Info{URL: "about:blank", Adaptive: true}, panel.tabs)
	panel.tabs = append(panel.tabs, tab)
	panel.choose(len(panel.tabs) - 1)
	panel.unfold()
	panel.ui.window.Canvas().Focus(tab.browser.View.(*browserView).address)
}

func newBrowserView(panel *toolPanel, chat *conversation, browser *browser.Page) *browserView {
	view := &browserView{window: panel.ui.window, page: browser, panel: panel, chat: chat, status: textLine("Starting browser…", 11, colMuted)}
	view.ExtendBaseWidget(view)
	view.screen = newBrowserScreen(view)
	view.address = widget.NewEntry()
	view.address.PlaceHolder = "Enter a URL"
	view.address.SetText(browser.Snapshot().URL)
	navigate := func(action, url string) {
		browser.Async(func(ctx context.Context) error { return browser.Navigate(ctx, action, url) })
	}
	view.address.OnSubmitted = func(url string) { navigate("navigate", url); panel.ui.window.Canvas().Focus(view.screen) }
	back := newRow("", iconBack, styleWindow, func() { navigate("back", "") })
	forward := newRow("", iconForward, styleWindow, func() { navigate("forward", "") })
	reload := newRow("", iconReload, styleWindow, func() { navigate("reload", "") })
	consoleToggle := newRow("Console", iconTerminal, styleChip, nil)
	consoleToggle.onTap = func() {
		view.consoleVisible = !view.consoleVisible
		consoleToggle.SetSelected(view.consoleVisible)
		if view.consoleVisible {
			view.console.Show()
			view.refreshLogs()
		} else {
			view.console.Hide()
		}
		view.Refresh()
	}
	nav := container.NewBorder(nil, nil, container.NewHBox(back, forward, reload), consoleToggle, view.address)
	view.mode = newPicker(panel.ui.window, "Viewport", styleChip, nil)
	view.mode.Options = []string{"Adaptive", "Desktop", "Tablet", "Mobile", "Custom"}
	view.mode.Details = map[string]string{
		"Adaptive": "Follow the panel size",
		"Desktop":  "1280 × 800",
		"Tablet":   "768 × 1024",
		"Mobile":   "390 × 844",
		"Custom":   "Choose CSS viewport dimensions",
	}
	view.dimensions = widget.NewEntry()
	view.dimensions.SetPlaceHolder("width × height")
	view.dimensions.SetText(fmt.Sprintf("%d × %d", browser.Snapshot().Width, browser.Snapshot().Height))
	view.mode.onChanged = func(value string) {
		width, height, mobile, adaptive := 1280, 800, false, false
		switch value {
		case "Adaptive":
			width, height = int(view.screen.Size().Width), int(view.screen.Size().Height)
			adaptive = true
		case "Tablet":
			width, height = 768, 1024
		case "Mobile":
			width, height, mobile = 390, 844, true
		case "Custom":
			return
		}
		width = max(240, min(3840, width))
		height = max(200, min(2160, height))
		browser.Async(func(ctx context.Context) error { return browser.Resize(ctx, width, height, mobile, adaptive) })
	}
	apply := func() {
		parts := strings.FieldsFunc(view.dimensions.Text, func(r rune) bool { return r == 'x' || r == '×' || r == ',' || r == ' ' })
		if len(parts) != 2 {
			view.status.Text = "Use width × height"
			view.status.Refresh()
			return
		}
		w, e1 := strconv.Atoi(parts[0])
		h, e2 := strconv.Atoi(parts[1])
		if e1 != nil || e2 != nil {
			view.status.Text = "Use numeric dimensions"
			view.status.Refresh()
			return
		}
		browser.Async(func(ctx context.Context) error { return browser.Resize(ctx, w, h, false, false) })
	}
	view.dimensions.OnSubmitted = func(string) { apply() }
	viewport := container.NewBorder(nil, nil, view.mode.row, newRow("Apply", nil, styleOutline, apply), view.dimensions)
	logs := container.NewVBox()
	view.consoleScroll = container.NewVScroll(logs)
	js := widget.NewMultiLineEntry()
	js.SetMinRowsVisible(2)
	js.SetPlaceHolder("JavaScript expression")
	execute := func() {
		expression := strings.TrimSpace(js.Text)
		if expression == "" {
			return
		}
		browser.AddLog("command", expression, "JavaScript")
		browser.Async(func(ctx context.Context) error {
			value, err := browser.Evaluate(ctx, expression)
			if err == nil {
				browser.AddLog("result", string(value), "JavaScript")
			}
			return err
		})
	}
	run := newRow("Run JS", iconSend, styleOutline, execute)
	view.console = container.NewBorder(nil, container.NewBorder(nil, nil, nil, run, js), nil, nil, view.consoleScroll)
	view.console.Hide()
	view.content = container.NewBorder(padded(6, 6, 8, 8, container.NewVBox(nav, viewport)), padded(4, 5, 10, 10, view.status), nil, nil, container.New(browserBodyLayout{view}, view.screen, view.console))
	view.changed(browser.Snapshot())
	return view
}

func (view *browserView) MinSize() fyne.Size { return fyne.NewSize(240, 200) }

func (view *browserView) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(view.content)
}

func (view *browserView) frame(img image.Image) {
	view.frameMu.Lock()
	view.latest = img
	if view.framePending {
		view.frameMu.Unlock()
		return
	}
	view.framePending = true
	view.frameMu.Unlock()
	fyne.Do(func() {
		view.frameMu.Lock()
		latest := view.latest
		view.framePending = false
		view.frameMu.Unlock()
		if view.page.Life.Err() != nil {
			return
		}
		resized := view.screen.image.Image == nil || view.screen.image.Image.Bounds() != latest.Bounds()
		view.screen.image.Image = latest
		view.screen.image.Refresh()
		if resized {
			view.screen.Refresh()
		}
	})
}

func (view *browserView) changed(info browser.Info) {
	if view.window.Canvas().Focused() != view.address {
		view.address.SetText(info.URL)
	}
	if view.window.Canvas().Focused() != view.dimensions {
		view.dimensions.SetText(fmt.Sprintf("%d × %d", info.Width, info.Height))
	}
	selected := "Custom"
	switch {
	case info.Adaptive:
		selected = "Adaptive"
	case info.Mobile && info.Width == 390 && info.Height == 844:
		selected = "Mobile"
	case info.Width == 768 && info.Height == 1024:
		selected = "Tablet"
	case info.Width == 1280 && info.Height == 800:
		selected = "Desktop"
	}
	// Update the picker display without invoking a second resize.
	view.mode.Selected = selected
	view.mode.row.SetText(selected)
	if info.Error != "" {
		view.status.Text = info.Error
		view.status.Color = colDanger
	} else if info.Status != "" {
		view.status.Text = info.Status
		view.status.Color = colMuted
	} else if info.Waking {
		view.status.Text = "Waking the browser: it closed while no tab was in use"
		view.status.Color = colMuted
	} else {
		view.status.Text = fmt.Sprintf("%d × %d CSS px", info.Width, info.Height)
		view.status.Color = colMuted
	}
	view.status.Refresh()
	view.screen.setWaking(info.Waking)
	view.screen.zoom.follow(info.URL)
	view.screen.Refresh()
	tabs := view.panel.tabs
	if view.chat != view.panel.owner && view.chat != nil && view.chat.panel != nil {
		tabs = view.chat.panel.tabs
	}
	for i := range tabs {
		if tabs[i].browser == view.page {
			tabs[i].title = info.Title
			if tabs[i].title == "" {
				tabs[i].title = "Browser"
			}
		}
	}
	if view.chat == view.panel.owner {
		view.panel.renderStrip()
	}
	view.panel.ui.save()
}

func (view *browserView) logsChanged() {
	view.frameMu.Lock()
	if view.logPending {
		view.frameMu.Unlock()
		return
	}
	view.logPending = true
	view.frameMu.Unlock()
	time.AfterFunc(100*time.Millisecond, func() {
		fyne.Do(func() {
			view.frameMu.Lock()
			view.logPending = false
			view.frameMu.Unlock()
			if view.page.Life.Err() == nil && view.consoleVisible {
				view.refreshLogs()
			}
		})
	})
}

func (view *browserView) refreshLogs() {
	entries := view.page.LogSnapshot(0)
	rows := []fyne.CanvasObject{}
	for _, entry := range entries {
		ink := colMuted
		if entry.Level == "error" {
			ink = colDanger
		} else if entry.Level == "warn" || entry.Level == "warning" {
			ink = colAmber
		} else if entry.Level == "result" {
			ink = colText
		}
		rows = append(rows, newFlowText([]span{{text: entry.Time + "  " + entry.Level + "  " + entry.Text, code: false}}, 11.5, ink))
	}
	if len(rows) == 0 {
		rows = append(rows, note("No browser logs yet."))
	}
	view.consoleScroll.Content = container.NewVBox(rows...)
	view.consoleScroll.Refresh()
	view.consoleScroll.ScrollToBottom()
}

type browserBodyLayout struct{ view *browserView }

func (layoutSpec browserBodyLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(240, 200)
}

func (layoutSpec browserBodyLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	height := float32(0)
	if layoutSpec.view.consoleVisible {
		height = fyne.Min(300, size.Height*.45)
		objects[1].Move(fyne.NewPos(0, size.Height-height))
		objects[1].Resize(fyne.NewSize(size.Width, height))
	}
	objects[0].Move(fyne.NewPos(0, 0))
	objects[0].Resize(fyne.NewSize(size.Width, size.Height-height))
}

type browserScreen struct {
	widget.BaseWidget
	view             *browserView
	image            *canvas.Image
	background       *canvas.Rectangle
	modelCursor      *fyne.Container // the agent's pointer and its name
	cursorX, cursorY float64
	cursorGlide      *fyne.Animation // the pointer on its way to where the agent acts
	position         fyne.Position
	rendered         fyne.Size
	resizeTimer      *time.Timer
	buttons          int64
	modifiers        int64
	altGr            bool
	zoom             viewZoom // the reader's own zoom and pan: read-only while zoomed
	zoomBadge        *fyne.Container
	zoomText         *canvas.Text
	panning          bool
	panFrom          fyne.Position
	// While its browser starts again after sleeping (browser/idle.go), the
	// tab's last frame stays, shaded, with the turning ring.
	waking      *fyne.Container
	wakingShade *canvas.Rectangle
	wakingBadge *fyne.Container
	wakingMark  *loopMark
}

func newBrowserScreen(view *browserView) *browserScreen {
	screen := &browserScreen{
		view:        view,
		image:       canvas.NewImageFromImage(nil),
		background:  canvas.NewRectangle(colBackground),
		modelCursor: newAgentCursor(),
	}
	screen.image.FillMode = canvas.ImageFillStretch
	screen.modelCursor.Hide()
	screen.zoomBadge, screen.zoomText = newZoomBadge(screen.resetZoom)
	screen.wakingShade = canvas.NewRectangle(withAlpha(colBackground, 0.55))
	screen.wakingBadge = container.NewStack()
	screen.waking = container.NewWithoutLayout(screen.wakingShade, screen.wakingBadge)
	screen.waking.Hide()
	screen.ExtendBaseWidget(screen)
	return screen
}

// setWaking shows or hides that the page's browser starts again.
func (screen *browserScreen) setWaking(waking bool) {
	if waking == screen.waking.Visible() {
		return
	}
	if !waking {
		screen.waking.Hide()
		screen.wakingMark.setState("brand") // stops its animation
		return
	}
	if screen.wakingMark == nil { // made the first time: each mark is redrawn on every accent change
		screen.wakingMark = newLoopMark(22)
		background := canvas.NewRectangle(colPopover)
		background.StrokeColor, background.StrokeWidth, background.CornerRadius = colPopBorder, 1, rounded(16)
		row := container.NewHBox(screen.wakingMark.image, container.NewCenter(textLine("Waking the browser…", 12, colText)))
		screen.wakingBadge.Objects = []fyne.CanvasObject{background, padded(5, 5, 8, 14, row)}
	}
	screen.wakingShade.FillColor = withAlpha(colBackground, 0.55)
	screen.waking.Show()
	screen.wakingMark.setState("wait")
	screen.Refresh()
}

// viewOnly: nothing reaches the page, while it is locked or zoomed.
func (screen *browserScreen) viewOnly() bool {
	return screen.zoom.active() || screen.view.inputAllowed != nil && !screen.view.inputAllowed()
}

func (screen *browserScreen) resetZoom() {
	screen.zoom.reset()
	screen.panning = false
	screen.Refresh()
}

func (screen *browserScreen) CreateRenderer() fyne.WidgetRenderer {
	return &browserScreenRenderer{screen: screen, objects: []fyne.CanvasObject{screen.background, screen.image, screen.modelCursor, screen.zoomBadge, screen.waking}}
}

type browserScreenRenderer struct {
	screen  *browserScreen
	objects []fyne.CanvasObject
}

func (renderer *browserScreenRenderer) MinSize() fyne.Size           { return fyne.NewSize(240, 200) }
func (renderer *browserScreenRenderer) Objects() []fyne.CanvasObject { return renderer.objects }
func (renderer *browserScreenRenderer) Destroy() {
	if renderer.screen.resizeTimer != nil {
		renderer.screen.resizeTimer.Stop()
	}
}

func (renderer *browserScreenRenderer) Refresh() {
	renderer.Layout(renderer.screen.Size())
	canvas.Refresh(renderer.screen)
}

func (renderer *browserScreenRenderer) Layout(size fyne.Size) {
	screen := renderer.screen
	info := screen.view.page.Snapshot()
	screen.background.Resize(size)
	// Drawn at the frame's own proportions: a frame from before a resize
	// is shown as it is until the next one, never stretched to the new size.
	frame := fyne.NewSize(float32(info.Width), float32(info.Height))
	if img := screen.image.Image; img != nil && img.Bounds().Dx() > 0 && img.Bounds().Dy() > 0 {
		frame = fyne.NewSize(float32(img.Bounds().Dx()), float32(img.Bounds().Dy()))
	}
	screen.position, screen.rendered = fitFrame(size, frame)
	screen.zoom.clamp(size)
	screen.image.Move(screen.zoom.at(screen.position))
	screen.image.Resize(screen.zoom.sized(screen.rendered))
	if screen.cursorGlide == nil {
		screen.modelCursor.Move(screen.cursorTarget())
	}
	placeZoomBadge(screen.zoomBadge, screen.zoomText, &screen.zoom, size)
	screen.waking.Resize(size)
	screen.wakingShade.Resize(size)
	badge := screen.wakingBadge.MinSize()
	screen.wakingBadge.Resize(badge)
	screen.wakingBadge.Move(fyne.NewPos((size.Width-badge.Width)/2, (size.Height-badge.Height)/2))
	width, height := max(240, min(3840, int(size.Width))), max(200, min(2160, int(size.Height)))
	ratio := float64(screen.view.window.Canvas().Scale())
	if ratio != info.PixelRatio || (info.Adaptive && (width != info.Width || height != info.Height)) {
		if screen.resizeTimer != nil {
			screen.resizeTimer.Stop()
		}
		screen.resizeTimer = time.AfterFunc(250*time.Millisecond, func() {
			if screen.view.page.Life.Err() == nil {
				screen.view.page.Async(func(ctx context.Context) error {
					latest := screen.view.page.Snapshot()
					if !latest.Adaptive {
						width, height = latest.Width, latest.Height
					}
					return screen.view.page.Resize(ctx, width, height, latest.Mobile, latest.Adaptive, ratio)
				})
			}
		})
	}
}

func (screen *browserScreen) coords(pos fyne.Position) (float64, float64, bool) {
	if screen.viewOnly() { // the reader's zoom never moves the agent's coordinates: no input at all
		return 0, 0, false
	}
	if screen.rendered.Width <= 0 || screen.rendered.Height <= 0 {
		return 0, 0, false
	}
	info := screen.view.page.Snapshot()
	x := float64((pos.X-screen.position.X)/screen.rendered.Width) * float64(info.Width)
	y := float64((pos.Y-screen.position.Y)/screen.rendered.Height) * float64(info.Height)
	return x, y, x >= 0 && y >= 0 && x < float64(info.Width) && y < float64(info.Height)
}

func (screen *browserScreen) FocusGained()     {}
func (screen *browserScreen) FocusLost()       { screen.modifiers = 0; screen.altGr = false }
func (screen *browserScreen) AcceptsTab() bool { return true }
func (screen *browserScreen) TypedRune(r rune) {
	if screen.viewOnly() {
		return
	}
	if screen.modifiers&7 != 0 && !screen.altGr {
		return
	}
	text := string(r)
	screen.view.page.Input(input.InsertText(text))
}

func browserKey(key fyne.KeyName) string { return browser.NamedKey(string(key)) }
func (screen *browserScreen) TypedKey(e *fyne.KeyEvent) {
	if screen.zoom.active() && e.Name == fyne.KeyEscape {
		screen.resetZoom()
		return
	}
	if screen.viewOnly() {
		return
	}
	if key := browserKey(e.Name); key != "" {
		modifiers := screen.modifiers
		screen.view.page.Input(chromedp.KeyEvent(key, func(p *input.DispatchKeyEventParams) *input.DispatchKeyEventParams {
			p.Modifiers = input.Modifier(modifiers)
			return p
		}))
	}
}

func (screen *browserScreen) TypedShortcut(shortcut fyne.Shortcut) {
	if screen.viewOnly() {
		return
	}
	switch value := shortcut.(type) {
	case *fyne.ShortcutPaste:
		clipboard := value.Clipboard
		if clipboard == nil {
			clipboard = fyne.CurrentApp().Clipboard()
		}
		screen.view.page.Input(input.InsertText(clipboard.Content()))
	case *fyne.ShortcutCopy, *fyne.ShortcutCut:
		_, cut := shortcut.(*fyne.ShortcutCut)
		screen.view.page.Async(func(ctx context.Context) error {
			value, err := screen.view.page.Evaluate(ctx, browserSelectionJS)
			if err != nil {
				return err
			}
			var text string
			if json.Unmarshal(value, &text) != nil {
				return nil
			}
			fyne.Do(func() { fyne.CurrentApp().Clipboard().SetContent(text) })
			if cut {
				_, err = screen.view.page.Evaluate(ctx, browserCutJS)
			}
			return err
		})
	case *fyne.ShortcutSelectAll:
		screen.view.page.Input(input.DispatchKeyEvent(input.KeyDown).WithKey("a").WithModifiers(2).WithWindowsVirtualKeyCode(65))
		screen.view.page.Input(input.DispatchKeyEvent(input.KeyUp).WithKey("a").WithModifiers(2).WithWindowsVirtualKeyCode(65))
	}
}

func (screen *browserScreen) MouseIn(e *desktop.MouseEvent) { screen.MouseMoved(e) }
func (screen *browserScreen) MouseOut()                     {}
func (screen *browserScreen) MouseMoved(e *desktop.MouseEvent) {
	if screen.panning {
		screen.zoom.pan(fyne.NewDelta(e.Position.X-screen.panFrom.X, e.Position.Y-screen.panFrom.Y), screen.Size())
		screen.panFrom = e.Position
		screen.Refresh()
		return
	}
	x, y, ok := screen.coords(e.Position)
	if !ok {
		return
	}
	screen.view.page.Pointer(x, y, screen.buttons)
}

func (screen *browserScreen) MouseDown(e *desktop.MouseEvent) {
	if screen.zoom.active() && e.Button == desktop.MouseButtonPrimary {
		screen.view.window.Canvas().Focus(screen)         // so Escape resets the view; nothing reaches the page
		screen.panning, screen.panFrom = true, e.Position // a drag moves the zoomed view
		return
	}
	if screen.viewOnly() {
		return
	}
	screen.view.window.Canvas().Focus(screen)
	if e.Button == desktop.MouseButtonSecondary && screen.view.clipboardMenu {
		menu := fyne.NewMenu("",
			fyne.NewMenuItem("Cut", func() { screen.TypedShortcut(&fyne.ShortcutCut{}) }),
			fyne.NewMenuItem("Copy", func() { screen.TypedShortcut(&fyne.ShortcutCopy{}) }),
			fyne.NewMenuItem("Paste", func() { screen.TypedShortcut(&fyne.ShortcutPaste{Clipboard: fyne.CurrentApp().Clipboard()}) }),
			fyne.NewMenuItem("Select all", func() { screen.TypedShortcut(&fyne.ShortcutSelectAll{}) }),
		)
		widget.NewPopUpMenu(menu, screen.view.window.Canvas()).ShowAtPosition(e.AbsolutePosition)
		return
	}
	screen.modelCursor.Hide()
	screen.buttons = 1
	screen.mouse(e, input.MousePressed)
}

func (screen *browserScreen) MouseUp(e *desktop.MouseEvent) {
	if screen.panning {
		screen.panning = false
		return
	}
	if e.Button == desktop.MouseButtonSecondary && screen.view.clipboardMenu {
		return
	}
	if screen.viewOnly() {
		return
	}
	screen.mouse(e, input.MouseReleased)
	screen.buttons = 0
}

func (screen *browserScreen) mouse(e *desktop.MouseEvent, kind input.MouseType) {
	x, y, ok := screen.coords(e.Position)
	if !ok {
		return
	}
	button := input.Left
	if e.Button == desktop.MouseButtonSecondary {
		button = input.Right
	}
	if e.Button == desktop.MouseButtonTertiary {
		button = input.Middle
	}
	screen.view.page.Input(input.DispatchMouseEvent(kind, x, y).WithButton(button).WithClickCount(1))
}

func (screen *browserScreen) Scrolled(e *fyne.ScrollEvent) {
	// Ctrl+scroll (and a trackpad's pinch, where the system reports it so)
	// zooms the view; scrolling a zoomed view pans it. Neither reaches the page.
	if zoomModifier(screen.modifiers&2 != 0) {
		if screen.buttons != 0 {
			// A button pressed on the page: zooming now would make the view
			// read-only before its release reaches the page, leaving it held.
			return
		}
		screen.view.window.Canvas().Focus(screen) // so Escape resets the view
		screen.zoom.zoomAt(wheelFactor(e.Scrolled.DY), e.Position, screen.Size())
		screen.panning = false
		screen.Refresh()
		return
	}
	if screen.zoom.active() {
		screen.zoom.pan(fyne.NewDelta(e.Scrolled.DX, e.Scrolled.DY), screen.Size())
		screen.Refresh()
		return
	}
	if screen.viewOnly() {
		return
	}
	x, y, ok := screen.coords(e.Position)
	if !ok {
		return
	}
	screen.view.page.Input(input.DispatchMouseEvent(input.MouseWheel, x, y).WithDeltaX(float64(-e.Scrolled.DX) * 20).WithDeltaY(float64(-e.Scrolled.DY) * 20))
}

func (panel *toolPanel) syncBrowsers() {
	var active *browser.Page
	if panel.target > 0 && panel.active >= 0 && panel.active < len(panel.tabs) {
		active = panel.tabs[panel.active].browser
	}
	visit := func(tabs []panelTab) {
		for _, tab := range tabs {
			if tab.browser != nil {
				tab.browser.SetVisible(tab.browser == active)
			}
		}
	}
	visit(panel.tabs)
	visit(panel.home.tabs)
	for _, chat := range panel.ui.chats {
		if chat.panel != nil {
			visit(chat.panel.tabs)
		}
	}
}

func (panel *toolPanel) removeBrowser(chat *conversation, browser *browser.Page) {
	panel = panel.of(chat)
	if chat == panel.owner {
		for i, tab := range panel.tabs {
			if tab.browser == browser {
				panel.close(i)
				return
			}
		}
		return
	}
	state := panel.stateOf(chat)
	for i, tab := range state.tabs {
		if tab.browser == browser {
			tab.dispose()
			state.tabs = append(state.tabs[:i], state.tabs[i+1:]...)
			state.active = activeAfterClose(state.active, i, len(state.tabs))
			if chat != nil {
				chat.Panel = state.saved()
			}
			panel.ui.save()
			return
		}
	}
}

func (screen *browserScreen) KeyDown(e *fyne.KeyEvent) {
	switch e.Name {
	case desktop.KeyControlLeft, desktop.KeyControlRight:
		screen.modifiers |= 2
	case desktop.KeyAltLeft:
		screen.modifiers |= 1
	case desktop.KeyAltRight:
		screen.altGr = true
	case desktop.KeyShiftLeft, desktop.KeyShiftRight:
		screen.modifiers |= 8
	case desktop.KeySuperLeft, desktop.KeySuperRight:
		screen.modifiers |= 4
	}
}

func (screen *browserScreen) KeyUp(e *fyne.KeyEvent) {
	switch e.Name {
	case desktop.KeyControlLeft, desktop.KeyControlRight:
		screen.modifiers &^= 2
	case desktop.KeyAltLeft:
		screen.modifiers &^= 1
	case desktop.KeyAltRight:
		screen.altGr = false
	case desktop.KeyShiftLeft, desktop.KeyShiftRight:
		screen.modifiers &^= 8
	case desktop.KeySuperLeft, desktop.KeySuperRight:
		screen.modifiers &^= 4
	}
}

// newAgentCursor builds the agent's pointer with its name tag beside it,
// like a collaborator's cursor. Its tip is the container's origin.
func newAgentCursor() *fyne.Container {
	arrow := canvas.NewImageFromResource(iconModelCursor)
	arrow.Move(fyne.NewPos(-1, -1))
	arrow.Resize(fyne.NewSize(26, 26))
	label := canvas.NewText("1loop", colInk)
	label.TextSize, label.TextStyle = 9.5, fyne.TextStyle{Bold: true}
	size := textSize(label.Text, label.TextSize, label.TextStyle)
	pill := canvas.NewRectangle(colAmber)
	pill.CornerRadius = (size.Height + 3) / 2
	pill.Move(fyne.NewPos(17, 21))
	pill.Resize(fyne.NewSize(size.Width+12, size.Height+3))
	label.Move(fyne.NewPos(23, 22.5))
	label.Resize(size)
	cursor := container.NewWithoutLayout(arrow, pill, label)
	cursor.Resize(fyne.NewSize(28+size.Width, 23+size.Height))
	cursor.Hide()
	return cursor
}

func (screen *browserScreen) cursorTarget() fyne.Position {
	info := screen.view.page.Snapshot()
	if info.Width <= 0 || info.Height <= 0 {
		return screen.zoom.at(screen.position)
	}
	x := float32(screen.cursorX) * screen.rendered.Width / float32(info.Width)
	y := float32(screen.cursorY) * screen.rendered.Height / float32(info.Height)
	return screen.zoom.at(screen.position.Add(fyne.NewPos(x, y)))
}

// glide moves the agent's pointer to a point of the page, smoothly, as a
// hand would; the first time it appears there.
func (screen *browserScreen) glide(x, y float64) {
	screen.cursorX, screen.cursorY = x, y
	to := screen.cursorTarget()
	if screen.cursorGlide != nil {
		screen.cursorGlide.Stop()
		screen.cursorGlide = nil
	}
	if !screen.modelCursor.Visible() {
		screen.modelCursor.Move(to)
		screen.modelCursor.Show()
		return
	}
	from := screen.modelCursor.Position()
	var glide *fyne.Animation
	glide = fyne.NewAnimation(260*time.Millisecond, func(t float32) {
		screen.modelCursor.Move(fyne.NewPos(from.X+(to.X-from.X)*t, from.Y+(to.Y-from.Y)*t))
		if t == 1 && screen.cursorGlide == glide {
			screen.cursorGlide = nil
		}
	})
	glide.Curve = fyne.AnimationEaseOut
	screen.cursorGlide = glide
	glide.Start()
}

// Copy and cut in a page: the selection of the focused field, or of the page.
const browserSelectionJS = `(()=>{const e=document.activeElement;if(e&&typeof e.selectionStart==='number')return e.value.slice(e.selectionStart,e.selectionEnd);return window.getSelection()?.toString()||''})()`

const browserCutJS = `(()=>{const e=document.activeElement;if(e&&typeof e.setRangeText==='function'){e.setRangeText('',e.selectionStart,e.selectionEnd,'end');e.dispatchEvent(new Event('input',{bubbles:true}))}})()`
