// SPDX-License-Identifier: MPL-2.0

package ui

// A headless server's side panel in the desktop client: its terminals and
// browser tabs, streamed from the server.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/browser"
	"1loop/internal/remoteapi"
	fyneterm "1loop/internal/termwidget"
)

func (remote *remoteDesktop) panelContent(tab remoteapi.Tab) (fyne.CanvasObject, context.CancelFunc, func(bool)) {
	ctx, cancel := context.WithCancel(remote.ctx)
	chat := remote.current
	path := "/api/chats/" + chat + "/panel/" + tab.Key
	switch tab.Kind {
	case "todo":
		remote.todoTasks = container.NewVBox()
		remote.todoFooter = container.NewVBox()
		remote.todoFooterKey, remote.todoUsage = "", &contextUsageState{}
		remote.todoTimes = map[string]*canvas.Text{}
		remote.todoSignature = ""
		// The same frame as this computer's Tasks tab (todoTab).
		return container.NewStack(container.NewBorder(nil, padded(12, 14, 18, 18, remote.todoFooter), nil, nil, newKineticVScroll(padded(16, 18, 18, 18, remote.todoTasks)))), cancel, func(bool) {}
	case "browser":
		screen := newRemoteBrowserScreen(remote, ctx, path)
		address := widget.NewEntry()
		address.SetText(tab.URL)
		address.OnSubmitted = func(text string) { screen.input(map[string]any{"action": "navigate", "text": text}) }
		navigate := func(label, action string) fyne.CanvasObject {
			return newRow(label, nil, styleChip, func() { screen.input(map[string]any{"action": action}) })
		}
		nav := container.NewHBox(navigate("←", "back"), navigate("→", "forward"), navigate("Reload", "reload"))
		viewport := widget.NewEntry()
		viewport.SetText("1280 × 800")
		screen.viewportEntry = viewport
		resize := newRow("Apply", nil, styleChip, func() {
			var width, height int
			fmt.Sscanf(viewport.Text, "%d × %d", &width, &height)
			screen.input(map[string]any{"action": "resize", "width": width, "height": height, "pixelRatio": float64(remote.window.Canvas().Scale())})
		})
		console := container.NewVBox()
		console.Hide()
		expression := widget.NewEntry()
		expression.SetPlaceHolder("JavaScript expression")
		output := widget.NewMultiLineEntry()
		output.Disable()
		output.SetMinRowsVisible(5)
		expression.OnSubmitted = func(text string) {
			go func() {
				var result map[string]any
				err := remote.client.json(ctx, "POST", path+"/input", map[string]string{"action": "evaluate", "text": text}, &result)
				fyne.Do(func() {
					if err != nil {
						output.SetText(err.Error())
					} else {
						data, _ := json.MarshalIndent(result, "", "  ")
						output.SetText(string(data))
					}
				})
			}()
		}
		logs := newRow("Read logs", nil, styleChip, func() {
			go func() {
				var result map[string]any
				err := remote.client.json(ctx, "POST", path+"/input", map[string]string{"action": "logs"}, &result)
				fyne.Do(func() {
					if err != nil {
						output.SetText(err.Error())
					} else {
						data, _ := json.MarshalIndent(result, "", "  ")
						output.SetText(string(data))
					}
				})
			}()
		})
		console.Objects = []fyne.CanvasObject{expression, logs, output}
		toggle := newRow("Console", nil, styleChip, func() {
			if console.Visible() {
				console.Hide()
			} else {
				console.Show()
			}
		})
		adaptive := newRow("Adaptive", nil, styleChip, func() {
			screen.requestedSize = fyne.Size{}
			screen.viewport.Adaptive = true
			screen.adaptViewport()
		})
		sizeRow := container.NewBorder(nil, nil, textLine("Viewport", 12, colMuted), container.NewHBox(adaptive, resize), viewport)
		toolbar := container.NewVBox(container.NewBorder(nil, nil, nav, toggle, address), sizeRow)
		return container.NewBorder(toolbar, console, nil, nil, screen), cancel, func(active bool) { screen.setActive(active, address) }
	case "terminal":
		reader, writer := io.Pipe()
		shell := fyneterm.New()
		shell.Resize(fyne.NewSize(600, 400))
		connection := newRemoteTerminalWriter(remote, ctx, path)
		active := &atomic.Bool{}
		configurations := make(chan fyneterm.Config, 4)
		shell.AddListener(configurations)
		go func() {
			defer shell.RemoveListener(configurations)
			for {
				select {
				case <-ctx.Done():
					return
				case config := <-configurations:
					connection.enqueue(map[string]any{"action": "resize", "width": config.Columns, "height": config.Rows})
				}
			}
		}()
		go func() { shell.RunWithConnection(connection, reader) }()
		go func() {
			defer writer.Close()
			offset := int64(0)
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return // the deferred Close: the terminal reads EOF and stops
				case <-ticker.C:
				}
				if !active.Load() {
					continue
				}
				var result struct {
					Output        string `json:"output"`
					NextOffset    int64  `json:"next_offset"`
					AvailableFrom int64  `json:"available_from"`
					ExitCode      *int   `json:"exit_code"`
				}
				if err := remote.client.json(ctx, "GET", fmt.Sprintf("%s?raw=1&offset=%d", path, offset), nil, &result); err != nil {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
						continue
					}
				}
				if result.Output != "" {
					if _, err := io.WriteString(writer, result.Output); err != nil {
						return
					}
				}
				offset = result.NextOffset
				if result.ExitCode != nil {
					return
				}
			}
		}()
		// Closing the writer ends the terminal's reads with EOF. A closed
		// reader made it read "closed pipe" again and again, logging each
		// one: the window stopped answering.
		return shell, func() { cancel(); writer.Close() }, active.Store
	default:
		body := container.NewStack(note("Loading changes…"))
		mode := newPicker(remote.window, "Changes", styleChip, nil)
		mode.Options = []string{"Unstaged", "Staged"}
		mode.SetSelected(mode.Options[0])
		stats := textLine("", 12, colMuted)
		var generation int
		var refresh *tapRow
		load := func() {
			generation++
			current := generation
			staged := mode.Selected == "Staged"
			refresh.Disable()
			go func() {
				var result struct{ Diff string }
				endpoint := path
				if staged {
					endpoint += "?staged=1"
				}
				err := remote.client.json(ctx, "GET", endpoint, nil, &result)
				fyne.Do(func() {
					if ctx.Err() != nil || current != generation {
						return
					}
					refresh.Enable()
					added, removed := diffStat(result.Diff)
					stats.Text = fmt.Sprintf("+%d  −%d", added, removed)
					stats.Refresh()
					switch {
					case err != nil:
						body.Objects = []fyne.CanvasObject{padded(20, 20, 18, 18, note(err.Error()))}
					case strings.TrimSpace(result.Diff) == "":
						body.Objects = []fyne.CanvasObject{padded(20, 20, 18, 18, note("No changes in this view."))}
					default:
						body.Objects = []fyne.CanvasObject{newDiffView(result.Diff)}
					}
					body.Refresh()
				})
			}()
		}
		refresh = newRow("Refresh", nil, styleOutline, load)
		mode.onChanged = func(string) { load() }
		header := padded(10, 10, 12, 12, container.NewBorder(nil, nil, mode.row, refresh, container.NewCenter(stats)))
		load()
		return container.NewBorder(header, nil, nil, nil, body), cancel, func(bool) {}
	}

}

type remoteTerminalWriter struct {
	remote   *remoteDesktop
	ctx      context.Context
	path     string
	commands chan map[string]any
}

func newRemoteTerminalWriter(remote *remoteDesktop, ctx context.Context, path string) *remoteTerminalWriter {
	writer := &remoteTerminalWriter{remote: remote, ctx: ctx, path: path, commands: make(chan map[string]any, 128)}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case args := <-writer.commands:
				request, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := remote.client.json(request, "POST", path+"/input", args, nil)
				cancel()
				if err != nil && ctx.Err() == nil {
					fyne.Do(func() { remote.status.SetText(err.Error()) })
				}
			}
		}
	}()
	return writer
}

func (writer *remoteTerminalWriter) enqueue(args map[string]any) error {
	select {
	case <-writer.ctx.Done():
		return writer.ctx.Err()
	case writer.commands <- args:
		return nil
	default:
		return fmt.Errorf("Terminal input queue is full")
	}
}

func (writer *remoteTerminalWriter) Write(data []byte) (int, error) {
	if err := writer.enqueue(map[string]any{"action": "write", "text": string(data)}); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (writer *remoteTerminalWriter) Close() error { return nil }

type remoteBrowserScreen struct {
	modifiers     fyne.KeyModifier
	requestedSize fyne.Size
	viewportEntry *widget.Entry
	active        context.CancelFunc
	widget.BaseWidget
	remote    *remoteDesktop
	ctx       context.Context
	path      string
	image     *canvas.Image
	cursor    *canvas.Circle
	viewport  browser.PhoneState
	commands  chan map[string]any
	zoom      viewZoom // the reader's own zoom and pan: read-only while zoomed
	zoomBadge *fyne.Container
	zoomText  *canvas.Text
}

func newRemoteBrowserScreen(remote *remoteDesktop, ctx context.Context, path string) *remoteBrowserScreen {
	screen := &remoteBrowserScreen{
		remote:   remote,
		ctx:      ctx,
		path:     path,
		image:    canvas.NewImageFromImage(nil),
		cursor:   canvas.NewCircle(colAmber),
		commands: make(chan map[string]any, 128),
	}
	screen.image.FillMode = canvas.ImageFillContain
	screen.cursor.Hide()
	screen.zoomBadge, screen.zoomText = newZoomBadge(func() { screen.zoom.reset(); screen.Refresh() })
	screen.ExtendBaseWidget(screen)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case args := <-screen.commands:
				request, cancel := context.WithTimeout(ctx, 15*time.Second)
				err := remote.client.json(request, "POST", path+"/input", args, nil)
				cancel()
				if err != nil && ctx.Err() == nil {
					fyne.Do(func() { remote.status.SetText(err.Error()) })
				}
			}
		}
	}()
	return screen
}

func (screen *remoteBrowserScreen) input(args map[string]any) {
	select {
	case <-screen.ctx.Done():
	case screen.commands <- args:
	default:
		screen.remote.status.SetText("Browser input queue is full; wait for the server.")
	}
}

func (screen *remoteBrowserScreen) setActive(active bool, address *widget.Entry) {
	if screen.active != nil && !active {
		screen.active()
		screen.active = nil
	}
	if active && screen.active == nil {
		ctx, cancel := context.WithCancel(screen.ctx)
		screen.active = cancel
		screen.adaptViewport()
		go screen.stream(ctx, address)
	}
}

func (screen *remoteBrowserScreen) stream(ctx context.Context, address *widget.Entry) {
	for ctx.Err() == nil {
		response, err := screen.remote.client.request(ctx, "GET", screen.path+"/stream?format=png", nil)
		if err == nil {
			for {
				var header [5]byte
				if _, err = io.ReadFull(response.Body, header[:]); err != nil {
					break
				}
				length := binary.BigEndian.Uint32(header[1:])
				if length > 32<<20 {
					break
				}
				payload := make([]byte, int(length))
				if _, err = io.ReadFull(response.Body, payload); err != nil {
					break
				}
				switch header[0] {
				case 'F':
					img, _, err := image.Decode(bytes.NewReader(payload))
					if err == nil {
						fyne.DoAndWait(func() {
							if ctx.Err() == nil {
								screen.image.Image = img
								screen.Refresh()
							}
						})
					}
				case 'S':
					var state browser.PhoneState
					if json.Unmarshal(payload, &state) == nil {
						fyne.DoAndWait(func() {
							if ctx.Err() == nil {
								screen.viewport = state
								screen.zoom.follow(state.URL)
								if entry := screen.viewportEntry; entry != nil && screen.remote.window.Canvas().Focused() != entry {
									entry.SetText(fmt.Sprintf("%d × %d", state.Width, state.Height))
								}
								screen.adaptViewport()
								if screen.remote.window.Canvas().Focused() != address {
									address.SetText(state.URL)
								}
								screen.Refresh()
							}
						})
					}
				}
			}
			response.Body.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (screen *remoteBrowserScreen) Resize(size fyne.Size) {
	screen.BaseWidget.Resize(size)
	screen.adaptViewport()
}

func (screen *remoteBrowserScreen) adaptViewport() {
	size := screen.Size()
	if !screen.viewport.Adaptive || screen.active == nil || size.Width < 160 || size.Height < 120 || screen.requestedSize == size {
		return
	}
	screen.requestedSize = size
	screen.input(map[string]any{
		"action":     "resize",
		"width":      max(240, min(3840, int(size.Width))),
		"height":     max(200, min(2160, int(size.Height))),
		"adaptive":   true,
		"pixelRatio": float64(screen.remote.window.Canvas().Scale()),
	})
}

func (screen *remoteBrowserScreen) frame() (x, y, width, height float32) {
	size := screen.Size()
	width, height = size.Width, size.Height
	if screen.viewport.Width <= 0 || screen.viewport.Height <= 0 {
		return 0, 0, width, height
	}
	ratio := float32(screen.viewport.Width) / float32(screen.viewport.Height)
	if width/height > ratio {
		width = height * ratio
	} else {
		height = width / ratio
	}
	return (size.Width - width) / 2, (size.Height - height) / 2, width, height
}

func (screen *remoteBrowserScreen) coords(position fyne.Position) (float64, float64, bool) {
	x, y, width, height := screen.frame()
	if width <= 0 || height <= 0 {
		return 0, 0, false
	}
	px, py := float64((position.X-x)/width), float64((position.Y-y)/height)
	return px, py, px >= 0 && px <= 1 && py >= 0 && py <= 1
}

func (screen *remoteBrowserScreen) Tapped(event *fyne.PointEvent) {
	screen.remote.window.Canvas().Focus(screen)
	if screen.zoom.active() {
		return // a zoomed view is read-only: the reader's zoom never moves the page's coordinates
	}
	x, y, ok := screen.coords(event.Position)
	if ok {
		screen.input(map[string]any{"action": "tap", "x": x, "y": y})
	}
}

// Ctrl+scroll (and a pinch the system reports as one) zooms the view, a drag
// or a scroll pans it while zoomed: none of it reaches the page.
func (screen *remoteBrowserScreen) Scrolled(event *fyne.ScrollEvent) {
	if zoomModifier(screen.modifiers&(fyne.KeyModifierControl|fyne.KeyModifierSuper) != 0) {
		screen.remote.window.Canvas().Focus(screen) // so Escape resets the view
		screen.zoom.zoomAt(wheelFactor(event.Scrolled.DY), event.Position, screen.Size())
		screen.Refresh()
		return
	}
	if screen.zoom.active() {
		screen.zoom.pan(event.Scrolled, screen.Size())
		screen.Refresh()
		return
	}
	x, y, ok := screen.coords(event.Position)
	if ok {
		screen.input(map[string]any{"action": "scroll", "x": x, "y": y, "dy": -float64(event.Scrolled.DY) * .1, "dx": -float64(event.Scrolled.DX) * .1})
	}
}

func (screen *remoteBrowserScreen) Dragged(event *fyne.DragEvent) {
	if screen.zoom.active() {
		screen.zoom.pan(event.Dragged, screen.Size())
		screen.Refresh()
	}
}

func (screen *remoteBrowserScreen) DragEnd() {}

func (screen *remoteBrowserScreen) TypedRune(value rune) {
	if screen.zoom.active() || screen.modifiers&(fyne.KeyModifierControl|fyne.KeyModifierAlt|fyne.KeyModifierSuper) != 0 {
		return
	}
	screen.input(map[string]any{"action": "text", "text": string(value)})
}

func browserRemoteChord(key fyne.KeyName, modifiers fyne.KeyModifier) string {
	parts := []string{}
	for _, modifier := range []struct {
		flag fyne.KeyModifier
		name string
	}{{fyne.KeyModifierControl, "Control"}, {fyne.KeyModifierAlt, "Alt"}, {fyne.KeyModifierShift, "Shift"}, {fyne.KeyModifierSuper, "Meta"}} {
		if modifiers&modifier.flag != 0 {
			parts = append(parts, modifier.name)
		}
	}
	return strings.Join(append(parts, string(key)), "+")
}

func (screen *remoteBrowserScreen) TypedKey(event *fyne.KeyEvent) {
	if screen.zoom.active() {
		if event.Name == fyne.KeyEscape {
			screen.zoom.reset()
			screen.Refresh()
		}
		return
	}
	// Printable characters arrive through TypedRune; forwarding both doubles text.
	if browser.NamedKey(string(event.Name)) != "" {
		screen.input(map[string]any{"action": "key", "text": browserRemoteChord(event.Name, screen.modifiers)})
	}
}

func (screen *remoteBrowserScreen) TypedShortcut(shortcut fyne.Shortcut) {
	if screen.zoom.active() {
		return
	}
	switch shortcut.(type) {
	case *fyne.ShortcutPaste:
		screen.input(map[string]any{"action": "text", "text": fyne.CurrentApp().Clipboard().Content()})
	case *fyne.ShortcutSelectAll:
		screen.input(map[string]any{"action": "key", "text": "Control+A"})
	case *fyne.ShortcutCopy, *fyne.ShortcutCut:
		_, cut := shortcut.(*fyne.ShortcutCut)
		go func() {
			var result struct{ Result string }
			err := screen.remote.client.json(screen.ctx, "POST", screen.path+"/input", map[string]string{"action": "evaluate", "text": browserSelectionJS}, &result)
			if err == nil {
				fyne.Do(func() {
					fyne.CurrentApp().Clipboard().SetContent(result.Result)
					if cut {
						screen.input(map[string]any{"action": "evaluate", "text": browserCutJS})
					}
				})
			}
		}()
	}
}

func browserModifier(key fyne.KeyName) fyne.KeyModifier {
	switch key {
	case desktop.KeyControlLeft, desktop.KeyControlRight:
		return fyne.KeyModifierControl
	case desktop.KeyAltLeft, desktop.KeyAltRight:
		return fyne.KeyModifierAlt
	case desktop.KeyShiftLeft, desktop.KeyShiftRight:
		return fyne.KeyModifierShift
	case desktop.KeySuperLeft, desktop.KeySuperRight:
		return fyne.KeyModifierSuper
	}
	return 0
}

func (screen *remoteBrowserScreen) KeyDown(event *fyne.KeyEvent) {
	screen.modifiers |= browserModifier(event.Name)
}

func (screen *remoteBrowserScreen) KeyUp(event *fyne.KeyEvent) {
	screen.modifiers &^= browserModifier(event.Name)
}

func (screen *remoteBrowserScreen) FocusGained()           {}
func (screen *remoteBrowserScreen) FocusLost()             { screen.modifiers = 0 }
func (screen *remoteBrowserScreen) FocusChanged(bool)      {}
func (screen *remoteBrowserScreen) AcceptsTab() bool       { return true }
func (screen *remoteBrowserScreen) Cursor() desktop.Cursor { return desktop.DefaultCursor }
func (screen *remoteBrowserScreen) CreateRenderer() fyne.WidgetRenderer {
	return &remoteBrowserRenderer{screen: screen}
}

type remoteBrowserRenderer struct{ screen *remoteBrowserScreen }

func (renderer *remoteBrowserRenderer) MinSize() fyne.Size { return fyne.NewSize(300, 300) }
func (renderer *remoteBrowserRenderer) Layout(size fyne.Size) {
	screen := renderer.screen
	screen.zoom.clamp(size)
	screen.image.Move(screen.zoom.at(fyne.NewPos(0, 0)))
	screen.image.Resize(screen.zoom.sized(size))
	placeZoomBadge(screen.zoomBadge, screen.zoomText, &screen.zoom, size)
	x, y, width, height := screen.frame()
	if cursor := screen.viewport.Cursor; cursor != nil && screen.viewport.Width > 0 && screen.viewport.Height > 0 {
		screen.cursor.Resize(fyne.NewSquareSize(9))
		screen.cursor.Move(screen.zoom.at(fyne.NewPos(x+float32(cursor.X)*width/float32(screen.viewport.Width), y+float32(cursor.Y)*height/float32(screen.viewport.Height))).SubtractXY(4, 4))
		screen.cursor.Show()
	} else {
		screen.cursor.Hide()
	}
}

func (renderer *remoteBrowserRenderer) Refresh() {
	renderer.Layout(renderer.screen.Size())
	renderer.screen.image.Refresh()
	renderer.screen.cursor.Refresh()
}

func (renderer *remoteBrowserRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{renderer.screen.image, renderer.screen.cursor, renderer.screen.zoomBadge}
}

func (renderer *remoteBrowserRenderer) Destroy() {}
