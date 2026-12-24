// SPDX-License-Identifier: MPL-2.0

package ui

// The Loopy space (#352): a personal agent apart from the projects, reached
// from the logo at the top of the sidebar, which switches between 1loop and
// Loopy as OpenAI's app switches between ChatGPT and Codex. Loopy has its
// own sidebar (its face and what it is doing, what waits for the user, the
// coding tasks it handed over, its routines, its memory and its folder) and
// one continuous conversation in text-message bubbles, with reactions and
// cards (loopy_cards.go). It works in internal/loopy/engine, on this
// computer or on a server (loopy_client.go): this only shows it. Its face is
// in loopy_face.go, its pages in loopy_pages.go.

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/browser"
	"1loop/internal/core"
	"1loop/internal/loopy"
	"1loop/internal/remoteapi"
)

// loopyMode is the Loopy space of a window, built the first time it opens.
type loopyMode struct {
	ui        *desktopUI
	dictation *dictation // its microphone (dictation.go)
	view      loopy.View // the last one read, kept up to date by apply
	loaded    bool
	load      int // the latest reload: an older answer is dropped

	sidebar, main  fyne.CanvasObject
	mainFill       *canvas.Rectangle // the window colour behind the conversation, clear over a shader
	browserBg      fyne.CanvasObject // blurred panel backdrop for the browser pane
	bigFace        *loopyFace
	status         *moodPill
	sleepZ         *sleepZ
	onScreen       bool
	hourly         *time.Ticker      // while on screen: Loopy falls asleep at 23:00, wakes at 07:00, with nothing else happening
	hourlyStop     chan struct{}     // closes the hourly goroutine when Loopy leaves the screen
	feedRoom       *canvas.Rectangle // the composer's height at the feed's end
	pageRoom       *canvas.Rectangle // the same at a page's end: one, moved into each page opened (the page before is dropped)
	waiting        *fyne.Container
	tasks          *fyne.Container
	routines       *fyne.Container
	memoryRow      *tapRow
	sideList       *fyne.Container // everything under the face, laid out again when a list changes
	welcomeBubbles []*loopyBubble

	feed        *fyne.Container
	rows        map[string]*loopyRow // what is drawn, by message
	order       []string
	scroll      *kineticScroll
	body        *fyne.Container // the conversation, or a page over it
	page        func()          // draws the page over it again, nil for none
	typing      *fyne.Container
	typeFace    *loopyFace
	brand       *brandMark
	typeLabel   *canvas.Text
	problem     *fyne.Container
	prompt      *chatEntry
	files       []string               // names in Loopy's folder, to send with the next message
	previews    map[string]image.Image // those that are pictures, as small tiles (the file is read again to open one)
	fileRow     *fyne.Container
	fileTray    *fyne.Container // fileRow in its strip, hidden with its margins when empty
	sendBtn     *tapRow
	stopBtn     *tapRow
	modelChip   *tapRow
	expand      *tapRow // brings the folded sidebar back, as the 1loop title bar's does
	browserBtn  *tapRow // shows or hides the browser pane, as 1loop's side panel toggle
	browserPane *fyne.Container
	browserTab  fyne.CanvasObject
	browserBar  *fyne.Container // who has it
	browserOn   bool            // the user asked for the pane; a page alone never opens it
	remoteTab   string
	closeRemote context.CancelFunc
	remoteShow  func(bool)             // streams a server's page while it is shown
	drafts      map[string]*loopyDraft // what is typed in the cards' fields, by message
}

// loopyRow is a message as drawn.
type loopyRow struct {
	version int64
	task    string // a task card's state when it was drawn
	object  fyne.CanvasObject
	day     fyne.CanvasObject // the line above the first of a day
	bubble  *loopyBubble
	glass   *loopyResponseGlass // backdrop for a markdown response
}

// openLoopy is the switch's Loopy: built once, then shown.
func (ui *desktopUI) openLoopy() {
	if ui.loopy == nil {
		ui.loopy = newLoopyMode(ui)
	} else if !ui.inLoopy {
		ui.loopy.reload()
	}
	ui.showSpace(true)
}

// showSpace puts Loopy's sidebar and page in place of 1loop's, or back.
func (ui *desktopUI) showSpace(loopySpace bool) {
	if ui.root == nil || len(ui.root.Objects) < 2 {
		return
	}
	mode := ui.loopy
	on := loopySpace && mode != nil
	if on == ui.inLoopy {
		return
	}
	if on {
		ui.oneloopSide, ui.oneloopMain = ui.root.Objects[0], ui.root.Objects[1]
		ui.root.Objects[0], ui.root.Objects[1] = mode.sidebar, mode.main
	} else {
		ui.root.Objects[0], ui.root.Objects[1] = ui.oneloopSide, ui.oneloopMain
	}
	ui.inLoopy = on
	// The sidebar swapped in folds as the one it replaces was: the slide
	// hides only the sidebar shown when it ends.
	if ui.pane.shown < 0.5 {
		ui.root.Objects[0].Hide()
	} else {
		ui.root.Objects[0].Show()
	}
	if mode != nil {
		mode.shown(on)
	}
	ui.syncExpand(ui.pane.shown < 0.5)
	if on {
		mode.brand.reveal()
	} else if ui.brand != nil {
		ui.brand.reveal()
	}
	ui.loopyShown = on
	ui.save()
	ui.root.Refresh()
	if on {
		ui.window.Canvas().Focus(mode.prompt)
	}
}

// spaceSwitch is the logo at the top of the sidebar, with its menu: 1loop
// or Loopy, as ChatGPT or Codex in OpenAI's app.
func (ui *desktopUI) spaceSwitch(mark fyne.CanvasObject) fyne.CanvasObject {
	chevron := canvas.NewImageFromResource(tinted(iconChevron, colMuted))
	chevron.SetMinSize(fyne.NewSquareSize(14))
	row := container.New(layout.NewCustomPaddedHBoxLayout(6), container.NewCenter(mark), container.NewCenter(chevron))
	var anchor fyne.CanvasObject
	tap := newTapArea(func() {
		if ui.prefs != nil && ui.prefs.open && !browserClient { // the settings: which space's are shown (settings_spaces.go)
			showMenu(ui.window, anchor, ui.settingsSpaceMenu())
			return
		}
		inLoopy := ui.inLoopy
		showMenu(ui.window, anchor, []menuAction{
			{label: "1loop", detail: "Build, debug and ship in your projects", icon: spaceIcon(false), checked: !inLoopy, run: func() { ui.showSpace(false) }},
			{label: "Loopy", detail: "Your personal agent: mail, errands, routines", icon: spaceIcon(true), checked: inLoopy, run: ui.openLoopy},
		})
	})
	anchor = container.NewStack(row, tap)
	return container.NewHBox(anchor)
}

func newLoopyMode(ui *desktopUI) *loopyMode {
	mode := &loopyMode{ui: ui, rows: map[string]*loopyRow{}, drafts: map[string]*loopyDraft{}}
	mode.buildSidebar()
	mode.buildMain()
	extraRoots = append(extraRoots, func() []fyne.CanvasObject {
		if ui.inLoopy {
			return []fyne.CanvasObject{ui.oneloopSide, ui.oneloopMain}
		}
		return []fyne.CanvasObject{mode.sidebar, mode.main}
	})
	onRepaint = append(onRepaint, mode.recolourFaces)
	onBlurSync = append(onBlurSync, mode.syncBubblesBlur)
	mode.renderSide()
	mode.reload()
	mode.dictation.sync()
	return mode
}

// recolourFaces redraws Loopy's faces (sidebar hero, typing indicator, and
// message avatars) in the active theme's accent and ink colours.
func (mode *loopyMode) recolourFaces() {
	mode.bigFace.recolour()
	mode.typeFace.recolour()
	for _, bubble := range mode.welcomeBubbles {
		bubble.recolour()
	}
	for _, row := range mode.rows {
		row.bubble.recolour()
	}
}

// syncBubblesBlur updates the live blur and tint of Loopy's bubbles and
// markdown response cards when the theme's [blur] settings change.
func (mode *loopyMode) syncBubblesBlur() {
	for _, bubble := range mode.welcomeBubbles {
		bubble.syncBlur()
	}
	for _, row := range mode.rows {
		row.bubble.syncBlur()
		row.glass.sync()
	}
}

// do asks something of Loopy, off the interface's thread; what goes wrong
// is said over the composer, then is called (nil for none).
func (mode *loopyMode) do(ask func(ctx context.Context, client loopy.Client) error, then func(err error)) {
	at := mode.ui.loopyServer()
	go func() {
		ctx, cancel := context.WithTimeout(mode.ui.ctx, 80*time.Second)
		defer cancel()
		client, err := mode.ui.loopyClient(at)
		if err == nil {
			err = ask(ctx, client)
		}
		if mode.ui.ctx.Err() != nil {
			return
		}
		fyne.Do(func() {
			if err != nil {
				mode.say(err.Error())
			}
			if then != nil {
				then(err)
			}
		})
	}()
}

// action is a change asked for from a page, after which it is drawn again.
func (mode *loopyMode) action(action loopy.Action, then func(err error)) {
	mode.do(func(ctx context.Context, client loopy.Client) error { return client.Do(ctx, action) }, func(err error) {
		mode.reload()
		if then != nil {
			then(err)
		}
	})
}

// say shows a problem over the composer, or takes it away ("").
func (mode *loopyMode) say(text string) {
	mode.problem.Objects = nil
	if text != "" {
		close := newRow("", iconClose, styleChip, func() { mode.say("") })
		mode.problem.Add(container.NewBorder(nil, nil, nil, container.NewCenter(close), plainFlow(text, 12.5, colDanger)))
	}
	mode.problem.Refresh()
	mode.main.Refresh()
}

// reload reads the whole view again.
func (mode *loopyMode) reload() {
	mode.load++
	ticket := mode.load
	at := mode.ui.loopyServer()
	go func() {
		ctx, cancel := context.WithTimeout(mode.ui.ctx, 30*time.Second)
		defer cancel()
		var view loopy.View
		client, err := mode.ui.loopyClient(at)
		if err == nil {
			view, err = client.View(ctx)
		}
		if mode.ui.ctx.Err() != nil {
			return
		}
		fyne.Do(func() {
			if ticket != mode.load || at != mode.ui.loopyServer() {
				return
			}
			if err != nil {
				mode.say("Loopy cannot be reached: " + err.Error())
				mode.face("blocked", "Out of reach")
				return
			}
			first := !mode.loaded
			mode.loaded = true
			old := mode.view
			mode.view = view
			if old.Host != view.Host { // another Loopy
				mode.rows, mode.order, mode.drafts = map[string]*loopyRow{}, nil, map[string]*loopyDraft{}
			}
			mode.renderFeed(first || old.Host != view.Host)
			mode.renderSide()
			if !first || !mode.ui.inLoopy {
				mode.show()
			}
			if mode.page != nil {
				mode.page()
			}
			for _, window := range mode.ui.windows { // Settings → Loopy
				if window.prefs != nil && loopyPage(window.prefs.page) && window == mode.ui && window.loopySettingsShown != nil {
					window.loopySettingsShown()
				}
			}
		})
	}()
}

// apply shows a change.
func (mode *loopyMode) apply(change loopy.Change) {
	if !mode.loaded || change.Version < 0 {
		mode.reload()
		return
	}
	for _, message := range change.Messages {
		at := slices.IndexFunc(mode.view.Messages, func(m loopy.Message) bool { return m.ID == message.ID })
		if at >= 0 {
			if message.Version >= mode.view.Messages[at].Version {
				mode.view.Messages[at] = message
			}
		} else {
			mode.view.Messages = append(mode.view.Messages, message)
		}
	}
	if len(change.Gone) > 0 {
		mode.view.Messages = slices.DeleteFunc(mode.view.Messages, func(m loopy.Message) bool { return slices.Contains(change.Gone, m.ID) })
	}
	mode.view.Version = max(mode.view.Version, change.Version)
	mode.view.State, mode.view.Label, mode.view.Running = change.State, change.Label, change.Running
	if change.Used > 0 {
		mode.view.Used = change.Used
	}
	if change.Window > 0 {
		mode.view.Window = change.Window
	}
	if len(change.Messages)+len(change.Gone) > 0 {
		mode.renderFeed(false)
	}
	mode.show()
	if change.All {
		mode.reloadSoon()
	}
}

// reloadSoon reads the rest of the view once the changes settle.
func (mode *loopyMode) reloadSoon() {
	mode.load++
	ticket := mode.load
	time.AfterFunc(150*time.Millisecond, func() {
		fyne.Do(func() {
			if ticket == mode.load {
				mode.reload()
			}
		})
	})
}

// shown starts or stops what only moves on screen.
func (mode *loopyMode) shown(on bool) {
	defer mode.syncBrowser()
	mode.onScreen = on
	mode.sleepZ.show(mode.bigFace.state == "sleep", on)
	for _, face := range []*loopyFace{mode.bigFace, mode.typeFace} {
		if on {
			face.start()
		} else {
			face.stop()
		}
	}
	if mode.hourly != nil {
		mode.hourly.Stop()
		mode.hourly = nil
	}
	if mode.hourlyStop != nil {
		close(mode.hourlyStop)
		mode.hourlyStop = nil
	}
	if on {
		ticker := time.NewTicker(time.Minute)
		stop := make(chan struct{})
		mode.hourly = ticker
		mode.hourlyStop = stop
		go func() {
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
					fyne.Do(func() {
						if mode.hourly == ticker && mode.bigFace.state != "hello" {
							mode.show()
						}
					})
				}
			}
		}()
	}
	if on && !mode.view.Running {
		mode.sleepZ.show(false, on) // it greets, eyes open: no zzZ meanwhile
		mode.bigFace.set("hello")   // it greets the user each time they come
		time.AfterFunc(3200*time.Millisecond, func() { fyne.Do(mode.show) })
	}
}

// show is the face and the words for what Loopy does.
func (mode *loopyMode) show() {
	state, label := mode.view.State, mode.view.Label
	if state == "" {
		state = "idle"
	}
	if state == "idle" {
		switch hour := time.Now().Hour(); {
		case len(mode.view.Waiting) > 0:
			state, label = "waiting", "Waiting for you"
		case hour >= 23 || hour < 7:
			state, label = "sleep", "Asleep"
		default:
			label = "Here when you need me"
		}
	}
	mode.face(state, label)
	if mode.view.Running {
		mode.typing.Show()
		mode.typeLabel.Text = label + "…"
		mode.typeLabel.Refresh()
		mode.stopBtn.Show()
	} else {
		mode.typing.Hide()
		mode.stopBtn.Hide()
	}
}

// face moves both faces and says what Loopy is doing.
func (mode *loopyMode) face(state, text string) {
	mode.bigFace.set(state)
	mode.typeFace.set(state)
	mode.status.set(moodOf(state, text))
	mode.sleepZ.show(state == "sleep", mode.onScreen)
}

func loopySectionHeader(text string) fyne.CanvasObject {
	label := textLine(text, 12.5, colMuted)
	label.TextStyle = fyne.TextStyle{Bold: true}
	return padded(16, 6, 10, 0, label)
}

func (mode *loopyMode) buildSidebar() {
	ui := mode.ui
	mode.bigFace = newLoopyFaceRoom(loopyHeroFace, bigFaceHead, "hello", false, false)
	mode.status = newMoodPill()
	mode.status.set(moodOf("idle", ""))
	mode.sleepZ = newSleepZ()
	name := textLine("Loopy", 16, colText)
	name.TextStyle = fyne.TextStyle{Bold: true}
	name.Alignment = fyne.TextAlignCenter
	face := container.NewStack(container.NewCenter(mode.bigFace.image), mode.sleepZ.layer) // its room above takes the top margin
	hero := container.NewVBox(face, spacer(0, 6), name, spacer(0, 2), mode.status.box, spacer(0, 10))

	mode.waiting = container.NewVBox()
	mode.tasks = container.NewVBox()
	mode.routines = container.NewVBox()
	mode.memoryRow = newRow("What I remember", iconMemory, styleNav, mode.openMemory)
	files := newRow("My folder", iconFolder, styleNav, func() { mode.openFiles("/") })
	summary := newRow("Sum up now", iconSun, styleNav, func() { mode.closePage(); mode.action(loopy.Action{Do: "summary"}, nil) })
	fresh := newRow("Start fresh", iconPlus, styleNav, mode.askClear)
	mode.sideList = container.NewVBox(hero,
		loopySectionHeader("Waiting for you"), mode.waiting,
		loopySectionHeader("Delegated tasks"), mode.tasks,
		loopySectionHeader("Routines"), mode.routines,
		loopySectionHeader("Loopy"), mode.memoryRow, files, summary, fresh)

	mode.brand = newBrandMark(true)
	collapse := newRow("", iconSidebar, styleWindow, ui.toggleSidebar)
	var brand fyne.CanvasObject = padded(10, 12, 0, 0, container.NewBorder(nil, nil, ui.spaceSwitch(mode.brand.object()), container.NewCenter(collapse)))
	if ui.chrome {
		brand = container.NewStack(newDragArea(ui.window), brand)
	}
	divider := canvas.NewRectangle(colBorderSoft)
	divider.SetMinSize(fyne.NewSize(0, 1))
	settings := newRow("Settings", theme.SettingsIcon(), styleNav, func() { mode.openSettings() })
	bottom := container.NewVBox(divider, padded(6, 8, 0, 0, settings))
	content := padded(0, 0, 12, 12, container.NewBorder(brand, bottom, nil, nil, newKineticVScroll(mode.sideList)))
	mode.sidebar = container.NewStack(blurBehind("sidebar", canvas.NewRectangle(colSidebar), &colSidebar), content)
}

func (mode *loopyMode) openSettings() {
	mode.ui.showSpace(false)
	mode.ui.settings()
	mode.ui.prefs.openOn(loopySettingsPage)
	mode.ui.prefs.toLoopy = true
	mode.ui.prefs.leave.SetText("Back to Loopy")
}

func (mode *loopyMode) buildMain() {
	ui := mode.ui
	mode.feed = container.NewVBox()
	// The composer floats over the conversation, which scrolls under it:
	// a room as tall as the composer ends the feed (and a page), so the
	// last message can come up above it (floatFooterLayout).
	mode.feedRoom, mode.pageRoom = canvas.NewRectangle(color.Transparent), canvas.NewRectangle(color.Transparent)
	mode.scroll = newKineticVScroll(container.New(columnLayout{width: 720, inset: 24}, padded(18, 0, 0, 0, container.NewVBox(mode.feed, mode.feedRoom))))
	mode.typeFace = newLoopyFace(22, "idle", false, false)
	mode.typeLabel = textLine("", 13, colMuted)
	mode.typing = container.NewHBox(container.NewCenter(mode.typeFace.image), container.NewCenter(mode.typeLabel))
	mode.typing.Hide()
	mode.problem = container.NewVBox()

	mode.prompt = newChatEntry()
	mode.prompt.SetPlaceHolder("Message Loopy…")
	mode.dictation = newDictation(ui, mode.prompt, func() {
		if mode.main != nil {
			mode.main.Refresh()
		}
	})
	submit := mode.dictation.before(mode.submit)
	mode.prompt.send = submit
	mode.prompt.escape = mode.dictation.drop
	// A picture in the clipboard joins the message, as in 1loop's composer;
	// text, the entry pastes itself.
	mode.prompt.paste = mode.pastePicture
	mode.prompt.resized = func() {
		if mode.main != nil {
			mode.main.Refresh()
		}
	}
	attach := newIconButton(iconPlus, overlay(0x0d), color.NRGBA{}, mode.attach)
	attach.iconPx, attach.padPx = 18, 6
	mode.sendBtn = newIconButton(iconSend, colAmber, colInk, submit)
	mode.sendBtn.iconPx = 20
	mode.stopBtn = newIconButton(iconStop, colText, colBackground, func() {
		mode.do(func(ctx context.Context, client loopy.Client) error { return client.Stop(ctx) }, nil)
	})
	mode.stopBtn.onHover = func(in bool) {
		if in {
			ui.tips.show(mode.stopBtn, "Stop what Loopy does")
		} else {
			ui.tips.hide()
		}
	}
	mode.stopBtn.Hide()
	// The field has no fill of its own: the card is its only background.
	input := container.NewThemeOverride(mode.prompt, bareInputTheme{loopTheme{theme.DefaultTheme()}})
	// As 1loop's composer shows them: a picture as a tile, a file as a chip.
	mode.fileRow = container.New(layout.NewCustomPaddedHBoxLayout(8))
	_, tray := stripScroll(mode.fileRow)
	mode.fileTray = padded(2, 4, 2, 0, tray)
	mode.fileTray.Hide()
	line := container.NewBorder(nil, nil, container.NewCenter(attach), container.NewHBox(container.NewCenter(mode.stopBtn), container.NewCenter(mode.dictation.object), container.NewCenter(mode.sendBtn)), input)
	card := canvas.NewRectangle(colSurface)
	card.CornerRadius = rounded(18)
	card.StrokeColor = colBorder
	card.StrokeWidth = 1
	drop, glow := newShadow(2.2), newGlow(colAmber, 0.28)
	onRepaint = append(onRepaint, func() { drop.setOpacity(1); drop.refresh() })
	var glowAnim *fyne.Animation
	glowLevel := float32(0)
	mode.prompt.onFocus = func(focused bool) {
		from, to := colBorder, colBorderHot
		if !focused {
			from, to = to, from
		}
		canvas.NewColorRGBAAnimation(from, to, 160*time.Millisecond, func(c color.Color) {
			card.StrokeColor = c
			card.Refresh()
		}).Start()
		if glowAnim != nil {
			glowAnim.Stop()
		}
		start, target := glowLevel, float32(0)
		if focused {
			target = 1
		}
		glowAnim = motion(200*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
			glowLevel = start + (target-start)*p
			glow.setOpacity(glowLevel)
			glow.refresh()
		})
	}
	composerBody := container.NewStack(blurBehind("composer", card, &colSurface), padded(6, 6, 8, 8, container.NewVBox(mode.fileTray, line)))
	composer := container.New(&haloLayout{drop: drop, glow: glow, radius: 18}, append(append(drop.objects(), glow.objects()...), composerBody)...)
	footer := container.New(columnLayout{width: 720, inset: 24}, container.NewVBox(mode.problem, padded(0, 6, 4, 0, mode.typing), padded(0, 16, 0, 0, composer)))

	mode.body = container.NewStack(mode.scroll)
	mode.modelChip = newRow("Model", nil, styleChip, mode.chooseModel)
	title := textLine("Loopy", 14, colMuted)
	mode.expand = newRow("", iconSidebar, styleWindow, ui.toggleSidebar)
	mode.expand.onHover = func(in bool) { hoverTip(ui, mode.expand, in, "Show sidebar") }
	mode.expand.Hide()
	right := container.New(layout.NewCustomPaddedHBoxLayout(2))
	// The browser Loopy uses stays out of the way: this button shows it.
	mode.browserBtn = newRow("", iconPanel, styleWindow, func() {
		ui.tips.hide() // it said what the click just did
		mode.browserOn = !mode.browserOn
		mode.syncBrowser()
	})
	mode.browserBtn.onHover = func(in bool) {
		tip := "Show Loopy's browser"
		if mode.browserOn {
			tip = "Hide Loopy's browser"
		}
		hoverTip(ui, mode.browserBtn, in, tip)
	}
	mode.browserBtn.Hide()
	right.Add(container.NewCenter(mode.modelChip))
	right.Add(container.NewCenter(mode.browserBtn))
	if ui.chrome {
		right.Add(windowControls(ui.window, ui.closeWindow, func() bool { return ui.inLoopy }))
	}
	left := container.NewHBox(padded(0, 0, 0, 8, container.NewCenter(mode.expand)), container.NewCenter(title))
	bar := container.NewBorder(nil, nil, left, right)
	var header fyne.CanvasObject = padded(14, 8, 24, 24, bar)
	if ui.chrome {
		header = container.NewStack(newDragArea(ui.window), padded(8, 4, 20, 8, bar))
	}
	mode.browserPane = container.NewStack()
	mode.browserPane.Hide()
	conversation := container.New(&floatFooterLayout{mode: mode}, mode.body, footer)
	mode.mainFill = canvas.NewRectangle(colBackground)
	if shaderBehind {
		mode.mainFill.FillColor = color.NRGBA{}
	}
	mode.main = container.NewStack(mode.mainFill,
		container.NewBorder(header, nil, nil, nil, container.New(&loopySplit{pane: mode.browserPane}, conversation, mode.browserPane)))
}

// hoverTip shows a button's hint while the pointer is on it.
func hoverTip(ui *desktopUI, button fyne.CanvasObject, in bool, tip string) {
	if in {
		ui.tips.show(button, tip)
	} else {
		ui.tips.hide()
	}
}

// submit sends what the user typed.
func (mode *loopyMode) submit() {
	text := strings.TrimSpace(mode.prompt.Text)
	files := mode.files
	if text == "" && len(files) == 0 {
		return
	}
	mode.prompt.SetText("")
	mode.files = nil
	mode.renderFiles()
	mode.closePage()
	mode.say("")
	if !mode.view.Running {
		mode.bigFace.set("ack")
	}
	mode.do(func(ctx context.Context, client loopy.Client) error { return client.Send(ctx, text, files) }, func(err error) {
		if err == nil {
			for _, name := range files {
				delete(mode.previews, name)
			}
		}
		if err != nil { // nothing is lost
			if mode.prompt.Text == "" {
				mode.prompt.SetText(text)
			}
			mode.files = append(files, mode.files...)
			mode.renderFiles()
		}
	})
}

// attach puts files in Loopy's inbox, to go with the next message.
func (mode *loopyMode) attach() {
	mode.ui.pick(pickRequest{title: "Give files to Loopy", multiple: true}, func(paths []string) { mode.give(paths) })
}

// pastePicture attaches the picture in the clipboard, if there is one.
func (mode *loopyMode) pastePicture() bool {
	raw, err := imageClipboardData()
	if err != nil {
		return false
	}
	ext := ".png"
	switch http.DetectContentType(raw) {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	}
	mode.giveData("pasted-"+time.Now().Format("2006-01-02-150405")+ext, raw)
	return true
}

// giveData puts a file made here (a pasted picture) in Loopy's inbox.
func (mode *loopyMode) giveData(name string, data []byte) {
	var at string
	mode.do(func(ctx context.Context, client loopy.Client) (err error) {
		at, err = client.Write(ctx, "/inbox", name, data)
		return err
	}, func(err error) {
		if err == nil {
			mode.preview(at, data)
			mode.files = append(mode.files, at)
			mode.renderFiles()
		}
	})
}

// preview keeps a small copy of a picture given to Loopy, for its tile.
func (mode *loopyMode) preview(at string, data []byte) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return
	}
	if mode.previews == nil {
		mode.previews = map[string]image.Image{}
	}
	mode.previews[at] = thumbnail(img, 2*composerPictureWidth) // never the whole photo while it waits here
}

// openGiven shows a picture given to Loopy whole, read again from its folder.
func (mode *loopyMode) openGiven(name string) {
	var data []byte
	mode.do(func(ctx context.Context, client loopy.Client) (err error) {
		data, err = client.Read(ctx, name)
		return err
	}, func(err error) {
		if err != nil {
			return
		}
		if img, _, err := image.Decode(bytes.NewReader(data)); err == nil {
			mode.ui.openImage(path.Base(name), img)
		}
	})
}

func (mode *loopyMode) give(paths []string) {
	for _, name := range paths {
		var at string
		var given []byte
		mode.do(func(ctx context.Context, client loopy.Client) error {
			info, err := os.Stat(name)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() > 32<<20 {
				return fmt.Errorf("%s is not a file of 32 MB at most", filepath.Base(name))
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			at, err = client.Write(ctx, "/inbox", filepath.Base(name), data)
			given = data
			return err
		}, func(err error) {
			if err == nil {
				mode.preview(at, given)
				mode.files = append(mode.files, at)
				mode.renderFiles()
			}
		})
	}
}

func (mode *loopyMode) renderFiles() {
	mode.fileRow.RemoveAll()
	for _, name := range mode.files {
		remove := func() {
			mode.files = slices.DeleteFunc(mode.files, func(f string) bool { return f == name })
			delete(mode.previews, name)
			mode.renderFiles()
		}
		if img := mode.previews[name]; img != nil { // its own shape, 64 high: the full picture opens in the viewer
			bounds := img.Bounds()
			size := fitPictureBox(bounds.Dx(), bounds.Dy(), composerPictureWidth, composerPictureHeight)
			mode.fileRow.Add(newPictureTile(img, size, func() { mode.openGiven(name) }, remove))
			continue
		}
		label := textLine(fitText(path.Base(name), 12.5, fyne.TextStyle{}, 180), 12.5, colText)
		mode.fileRow.Add(surface(container.NewHBox(label, newRow("", iconClose, styleWindow, remove)), colCode, colBorderSoft, 8, 6))
	}
	if len(mode.files) > 0 {
		mode.fileTray.Show()
	} else {
		mode.fileTray.Hide()
	}
	mode.main.Refresh()
}

// ---------------------------------------------------------------------------
// The conversation.

// renderFeed draws what changed: a message keeps what is drawn for it
// until it changes.
func (mode *loopyMode) renderFeed(end bool) {
	end = end || mode.atEnd()
	messages := mode.view.Messages
	var objects []fyne.CanvasObject
	if mode.view.More {
		objects = append(objects, container.NewCenter(newRow("Earlier messages", nil, styleChip, mode.earlier)))
	}
	if len(messages) == 0 && mode.loaded {
		objects = append(objects, mode.welcome()...)
	}
	var day time.Time
	seen := map[string]bool{}
	for _, message := range messages {
		seen[message.ID] = true
		local := message.Time.Local()
		newDay := day.IsZero() || local.YearDay() != day.YearDay() || local.Year() != day.Year()
		day = local
		row := mode.rows[message.ID]
		task := mode.taskKey(message)
		switch {
		case row == nil:
			row = &loopyRow{}
			mode.rows[message.ID] = row
			mode.draw(row, message)
		case row.bubble != nil && message.Version != row.version && !message.Pending && row.bubble.mine == (message.From == "me") && row.bubble.plain(message):
			row.bubble.setText(message.Text) // only the bubble being written changes
			row.version = message.Version
		case row.version != message.Version || row.task != task:
			mode.draw(row, message)
		}
		row.task = task
		if newDay {
			if row.day == nil {
				row.day = loopyDay(local)
			}
			objects = append(objects, row.day)
		}
		objects = append(objects, row.object)
	}
	for id := range mode.rows {
		if !seen[id] {
			delete(mode.rows, id)
			delete(mode.drafts, id)
		}
	}
	mode.feed.Objects = objects
	mode.feed.Refresh()
	if end {
		mode.toEnd()
	}
}

// taskKey says what a card shows besides its message.
func (mode *loopyMode) taskKey(message loopy.Message) string {
	if message.Card != nil && message.Card.Kind == "needs_you" {
		return fmt.Sprint(mode.view.Browser, mode.view.Taken)
	}
	if message.Card == nil || message.Card.Task == "" || message.Card.Kind != "delegate" {
		return ""
	}
	if task, ok := mode.task(message.Card.Task); ok {
		return fmt.Sprint(task.Status, len(task.Steps), task.PRs)
	}
	return ""
}

func (mode *loopyMode) task(id string) (loopy.Task, bool) {
	for _, task := range mode.view.Tasks {
		if task.ID == id {
			return task, true
		}
	}
	return loopy.Task{}, false
}

// welcome is the conversation before its first message.
func (mode *loopyMode) welcome() []fyne.CanvasObject {
	mode.welcomeBubbles = nil
	var out []fyne.CanvasObject
	for _, text := range []string{"Hi, I'm Loopy. I take care of the everyday things: mail, errands, reminders, and the coding tasks I can hand to an agent in your projects. I always ask before anything that matters.",
		"Tell me what you need, and how you like things: I learn your ways as we talk."} {
		bubble := newLoopyBubble(mode.ui, text, false, "")
		mode.welcomeBubbles = append(mode.welcomeBubbles, bubble)
		out = append(out, padded(3, 3, 0, 0, bubble.row))
	}
	return out
}

// earlier reads the messages before the first one.
func (mode *loopyMode) earlier() {
	if len(mode.view.Messages) == 0 {
		return
	}
	first := mode.view.Messages[0].ID
	var older []loopy.Message
	var more bool
	mode.do(func(ctx context.Context, client loopy.Client) (err error) {
		older, more, err = client.Before(ctx, first)
		return err
	}, func(err error) {
		if err == nil && len(mode.view.Messages) > 0 && mode.view.Messages[0].ID == first {
			mode.view.Messages, mode.view.More = append(older, mode.view.Messages...), more
			mode.renderFeed(false)
		}
	})
}

// atEnd says whether the latest message is on screen.
func (mode *loopyMode) atEnd() bool {
	return mode.scroll.Content == nil || mode.scroll.Content.Size().Height-mode.scroll.Size().Height-mode.scroll.Offset.Y < 60
}

// toEnd scrolls to the latest message once it is laid out.
func (mode *loopyMode) toEnd() {
	fyne.Do(func() {
		mode.scroll.Refresh()
		mode.scroll.ScrollToBottom()
	})
}

// loopyDay is the line between two days: "Tuesday · 12 November".
func loopyDay(day time.Time) fyne.CanvasObject {
	text := day.Format("Monday · 2 January")
	now := time.Now()
	if day.YearDay() == now.YearDay() && day.Year() == now.Year() {
		text = "Today"
	} else if y := now.AddDate(0, 0, -1); day.YearDay() == y.YearDay() && day.Year() == y.Year() {
		text = "Yesterday"
	}
	label := textLine(strings.ToUpper(text), 11, colMuted)
	label.TextStyle = fyne.TextStyle{Monospace: true}
	left, right := canvas.NewRectangle(colBorderSoft), canvas.NewRectangle(colBorderSoft)
	left.SetMinSize(fyne.NewSize(0, 1))
	right.SetMinSize(fyne.NewSize(0, 1))
	return padded(14, 8, 0, 0, container.New(&dayRuleLayout{}, left, label, right))
}

// dayRuleLayout centres a label between two rules.
type dayRuleLayout struct{}

func (dayRuleLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(objects[1].MinSize().Width+40, objects[1].MinSize().Height)
}

func (dayRuleLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	label := objects[1].MinSize()
	x := (size.Width - label.Width) / 2
	objects[1].Resize(label)
	objects[1].Move(fyne.NewPos(x, (size.Height-label.Height)/2))
	for i, from := range []float32{0, x + label.Width + 12} {
		width := x - 12
		objects[i*2].Resize(fyne.NewSize(width, 1))
		objects[i*2].Move(fyne.NewPos(from, size.Height/2))
	}
}

// draw makes what a message is drawn with: a bubble, a note or a card.
func (mode *loopyMode) draw(row *loopyRow, message loopy.Message) {
	row.version, row.bubble, row.glass = message.Version, nil, nil
	switch {
	case message.Card != nil:
		row.object = padded(4, 4, 34, 0, mode.cardView(message))
	case message.Memory != "":
		row.object = mode.memoryNote(message)
	case message.Note != "":
		row.object = padded(2, 6, 34, 0, plainFlow(message.Note, 12, colMuted))
	case message.From == "me":
		text := message.Text
		var pictures []string
		for _, name := range message.Files {
			if isPicture(name) {
				pictures = append(pictures, name)
				continue
			}
			text = strings.TrimSpace(text + "\n📎 " + path.Base(name))
		}
		if text == "" && len(pictures) > 0 {
			text = "📷 " + path.Base(pictures[0])
		}
		row.bubble = newLoopyBubble(mode.ui, text, true, message.Reaction)
		if message.Pending {
			row.bubble.dim()
		}
		row.object = padded(3, 3, 0, 0, row.bubble.row)
		if len(pictures) > 0 { // what was sent shows, not only its name
			row.object = container.NewVBox(mode.sentPictures(pictures), row.object)
		}
	case loopyMarkup(message.Text):
		fill := canvas.NewRectangle(colSurface)
		fill.CornerRadius = rounded(16)
		fill.StrokeColor = colBorderSoft
		fill.StrokeWidth = 1
		row.glass = newLoopyResponseGlass(fill)
		view := newMarkdownView(message.Text)
		view.layer = newSelectLayer(mode.ui, view.box) // selected as an answer is
		row.object = padded(3, 3, 34, 0, container.NewStack(row.glass.object(), padded(10, 10, 14, 14, container.NewStack(view.box, view.layer))))
	default:
		row.bubble = newLoopyBubble(mode.ui, message.Text, false, message.Reaction)
		row.bubble.onMenu = func() { mode.reactMenu(message, row.bubble) }
		row.object = padded(3, 3, 0, 0, row.bubble.row)
	}
}

// loopyMarkup says whether a text needs more than a bubble.
func loopyMarkup(text string) bool {
	return strings.Contains(text, "```") || strings.Contains(text, "\n- ") || strings.HasPrefix(text, "- ") || strings.Contains(text, "\n|") || strings.Contains(text, "\n1. ") || strings.HasPrefix(text, "1. ") || strings.Contains(text, "**") || strings.Contains(text, "](http")
}

// memoryNote is "I'll remember: …" under Loopy's bubbles, with Forget.
func (mode *loopyMode) memoryNote(message loopy.Message) fyne.CanvasObject {
	pin := canvas.NewImageFromResource(tinted(iconPin, colAmber))
	pin.SetMinSize(fyne.NewSquareSize(14))
	var right fyne.CanvasObject
	if message.MemoryID != "" {
		right = container.NewCenter(newRow("Forget", nil, styleChip, func() {
			mode.action(loopy.Action{Do: "fact.forget", ID: message.MemoryID}, nil)
		}))
	}
	return padded(2, 6, 34, 0, container.New(&maxWidthLayout{width: 600}, container.NewBorder(nil, nil, container.NewCenter(pin), right, container.NewVBox(layout.NewSpacer(), plainFlow(message.Memory, 12.5, colMuted), layout.NewSpacer()))))
}

// reactMenu lets the user put a reaction on one of Loopy's messages.
func (mode *loopyMode) reactMenu(message loopy.Message, bubble *loopyBubble) {
	var actions []menuAction
	for _, reaction := range loopy.Reactions {
		actions = append(actions, menuAction{label: reaction.Emoji + "  " + strings.ReplaceAll(reaction.Name, "_", " "), checked: message.Reaction == reaction.Name, run: func() {
			mode.do(func(ctx context.Context, client loopy.Client) error {
				return client.React(ctx, message.ID, reaction.Name)
			}, nil)
		}})
	}
	actions = append(actions, menuAction{label: "Copy", icon: iconCopy, run: func() { fyne.CurrentApp().Clipboard().SetContent(message.Text) }})
	showMenu(mode.ui.window, bubble.box, actions)
}

// askClear starts a fresh conversation; what Loopy remembers stays.
func (mode *loopyMode) askClear() {
	mode.ui.confirm("Start fresh?", "Loopy forgets this conversation. What it remembers of you, its folder, its tasks and its routines stay.", "Start fresh", func() {
		mode.do(func(ctx context.Context, client loopy.Client) error { return client.Clear(ctx) }, func(error) { mode.reload() })
	})
}

// chooseModel picks Loopy's model among those of where it lives.
func (mode *loopyMode) chooseModel() {
	settings := mode.view.Settings
	set := func(connection, model string) {
		settings.Connection, settings.Model = connection, model
		if model == "" {
			settings.Effort = ""
		}
		mode.set(settings)
	}
	actions := []menuAction{{label: "As in 1loop", detail: "The model chosen for your projects", checked: settings.Model == "", run: func() { set("", "") }}}
	for _, model := range mode.view.Models {
		actions = append(actions, menuAction{label: model.Label, checked: model.ID == settings.Model && model.Connection == settings.Connection, run: func() { set(model.Connection, model.ID) }})
	}
	showMenu(mode.ui.window, mode.modelChip, actions)
}

// set changes Loopy's settings.
func (mode *loopyMode) set(settings loopy.Settings) {
	mode.view.Settings = settings
	mode.do(func(ctx context.Context, client loopy.Client) error { return client.Set(ctx, settings) }, func(error) { mode.reload() })
}

// ---------------------------------------------------------------------------
// The sidebar's lists.

// renderSide lists what waits for the user, the tasks and the routines.
func (mode *loopyMode) renderSide() {
	view := mode.view
	mode.waiting.Objects = nil
	for _, id := range view.Waiting {
		for _, message := range view.Messages {
			if message.ID == id && message.Card != nil {
				mode.waiting.Add(newRow(message.Card.Title, loopyCardIcon(message.Card.Kind), styleNav, func() { mode.scrollTo(id) }))
			}
		}
	}
	if len(mode.waiting.Objects) == 0 {
		mode.waiting.Add(padded(0, 6, 10, 0, textLine("Nothing right now", 12.5, colMuted)))
	}

	mode.tasks.Objects = nil
	for i, task := range view.Tasks {
		if i == 8 {
			break
		}
		row := newRow(task.Title, iconCode, styleNav, func() { mode.openTask(task) })
		row.trailing = map[string]string{"running": "working", "waiting": "needs you"}[task.Status]
		if row.trailing == "" {
			row.trailing = task.Status
		}
		mode.tasks.Add(row)
	}
	if len(mode.tasks.Objects) == 0 {
		mode.tasks.Add(padded(0, 6, 10, 0, textLine("None yet", 12.5, colMuted)))
	}

	mode.routines.Objects = nil
	for _, routine := range view.Routines {
		row := newRow(routine.Title, iconClock, styleNav, func() { mode.openRoutine(routine.ID) })
		row.trailing = "off"
		if routine.On {
			row.trailing = "on"
		}
		mode.routines.Add(row)
	}
	if len(mode.routines.Objects) == 0 {
		mode.routines.Add(padded(0, 6, 10, 0, textLine("Ask Loopy to set one up", 12.5, colMuted)))
	}
	if mode.loaded {
		mode.memoryRow.SetTrailing(fmt.Sprint(view.Facts))
	}
	name := loopyModelName(view)
	if name == "" {
		name = "Choose a model"
	}
	mode.modelChip.SetText(name)
	mode.sideList.Refresh()
	mode.syncBrowser()
}

// loopyModelName is the name of the model Loopy works with, "" for none.
func loopyModelName(view loopy.View) string {
	name := view.Model
	if view.Settings.Model != "" {
		for _, model := range view.Models {
			if model.ID == view.Settings.Model && model.Connection == view.Settings.Connection {
				name = model.Label
			}
		}
	}
	return name
}

// scrollTo brings a message on screen.
func (mode *loopyMode) scrollTo(id string) {
	mode.closePage()
	row := mode.rows[id]
	if row == nil {
		mode.toEnd()
		return
	}
	fyne.Do(func() {
		mode.scroll.ScrollToOffset(fyne.NewPos(0, max(0, row.object.Position().Y-60)))
	})
}

// openTask shows the task's chat in 1loop.
func (mode *loopyMode) openTask(task loopy.Task) {
	ui := mode.ui
	at := ui.loopyServer()
	if task.Chat != "" && at == "" {
		for _, chat := range ui.chats {
			if chat.ID == task.Chat {
				ui.showSpace(false)
				ui.openChat(chat)
				return
			}
		}
	}
	if task.Chat != "" && at != "" {
		for _, address := range loadServerAddresses() {
			if address.URL == at {
				ui.showSpace(false)
				ui.openServerChat(address, task.Chat)
			}
		}
		return
	}
	for _, message := range mode.view.Messages {
		if message.Card != nil && message.Card.Task == task.ID {
			mode.scrollTo(message.ID)
			return
		}
	}
}

// openPR shows a pull request in 1loop's panel.
func (mode *loopyMode) openPR(ref string) {
	repo, number, ok := strings.Cut(ref, "#")
	if !ok {
		return
	}
	if address, err := url.Parse("https://github.com/" + repo + "/pull/" + number); err == nil {
		fyne.CurrentApp().OpenURL(address)
	}
}

// floatFooterLayout lays the composer over the conversation's bottom: the
// conversation takes the whole height and scrolls under the composer, with
// no band of its own behind it; the rooms at the end of the feed and of a
// page are the composer's height, so the end comes up above it.
type floatFooterLayout struct {
	mode *loopyMode
	room float32
}

func (layoutSpec *floatFooterLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	body, footer := objects[0].MinSize(), objects[1].MinSize()
	return fyne.NewSize(fyne.Max(body.Width, footer.Width), footer.Height+60)
}

func (layoutSpec *floatFooterLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	footer := objects[1].MinSize().Height
	objects[0].Move(fyne.Position{})
	objects[0].Resize(size)
	objects[1].Move(fyne.NewPos(0, size.Height-footer))
	objects[1].Resize(fyne.NewSize(size.Width, footer))
	if room := footer + 8; room != layoutSpec.room {
		layoutSpec.room = room
		mode := layoutSpec.mode
		end := mode.atEnd()
		for _, spacer := range []*canvas.Rectangle{mode.feedRoom, mode.pageRoom} {
			spacer.SetMinSize(fyne.NewSize(1, room))
		}
		fyne.Do(func() { // after this layout: the scrolls take their new height
			mode.scroll.Refresh()
			if len(mode.body.Objects) == 2 {
				mode.body.Objects[1].Refresh()
			}
			if end {
				mode.scroll.ScrollToBottom() // a taller composer keeps the last message in view
			}
		})
	}
}

// closePage takes a page off the conversation.
func (mode *loopyMode) closePage() {
	if mode.page == nil {
		return
	}
	mode.page = nil
	mode.scroll.Show()
	mode.body.Objects = []fyne.CanvasObject{mode.scroll}
	mode.body.Refresh()
}

// openPage puts a page over the conversation; draw is called again when
// what it shows changes.
func (mode *loopyMode) openPage(draw func()) {
	mode.page = draw
	draw()
}

// putPage shows a page's content.
func (mode *loopyMode) putPage(content fyne.CanvasObject) {
	offset := fyne.NewPos(0, 0)
	if len(mode.body.Objects) == 2 {
		if old, ok := mode.body.Objects[1].(*kineticScroll); ok {
			offset = old.Offset
		}
	}
	scroll := newKineticVScroll(container.New(columnLayout{width: 720, inset: 24}, padded(18, 0, 0, 0, container.NewVBox(content, mode.pageRoom))))
	mode.scroll.Hide()
	mode.body.Objects = []fyne.CanvasObject{mode.scroll, scroll}
	mode.body.Refresh()
	if offset.Y > 0 {
		scroll.ScrollToOffset(offset)
	}
}

// syncBrowser shows Loopy's browser beside the conversation, live: the view
// a project chat's side panel has, which the user takes over there.
func (mode *loopyMode) syncBrowser() {
	if mode.ui.loopyServer() != "" {
		mode.syncRemoteBrowser()
		return
	}
	var view fyne.CanvasObject
	var page *browser.Page
	if chat := mode.ui.loopyHome.chat; chat != nil && mode.ui.panel != nil {
		state := mode.ui.panel.stateOf(chat)
		for i := len(state.tabs) - 1; i >= 0; i-- {
			tab := state.tabs[i]
			if tab.browser != nil && tab.content != nil {
				view, page = tab.content, tab.browser
				if i == state.active {
					break
				}
			}
		}
		// Chromium sends frames only for a page shown, as the side panel does
		// for a project chat's tab (syncBrowsers).
		for _, tab := range state.tabs {
			if tab.browser != nil {
				tab.browser.SetVisible(tab.browser == page && mode.browserOn && mode.ui.inLoopy)
			}
		}
	}
	mode.showBrowser(view)
}

// showBrowser puts a browser's view in the pane, nil for none.
func (mode *loopyMode) showBrowser(view fyne.CanvasObject) {
	if view == nil {
		mode.browserBtn.Hide()
		mode.browserPane.Hide()
		mode.browserTab = nil
		mode.browserOn = false // the next session starts hidden too
		return
	}
	// A page does not open the pane: the user rarely needs to watch Loopy
	// browse, and the button beside the model shows it.
	mode.browserBtn.Show()
	mode.browserBtn.SetSelected(mode.browserOn)
	if view != mode.browserTab {
		mode.browserTab = view
		if mode.browserBg == nil {
			mode.browserBg = blurBehind("panel", canvas.NewRectangle(colSurface), &colSurface)
		}
		mode.browserBar = container.NewStack()
		mode.browserPane.Objects = []fyne.CanvasObject{mode.browserBg, padded(0, 12, 0, 12, container.NewBorder(mode.browserBar, nil, nil, nil, view))}
	}
	mode.browserBar.Objects = []fyne.CanvasObject{mode.browserHands()}
	mode.browserBar.Refresh()
	if mode.browserOn {
		mode.browserPane.Show()
	} else {
		mode.browserPane.Hide()
	}
	mode.browserPane.Refresh()
	mode.main.Refresh()
}

// browserHands says who has Loopy's browser, and gives it to the other.
func (mode *loopyMode) browserHands() fyne.CanvasObject {
	text, label, do, style := "Loopy's browser", "Take over", "browser.take", styleChip
	if mode.view.Taken {
		text, label, do, style = "You have the browser. Loopy waits.", "I'm done", "browser.give", stylePrimary
	}
	button := newRow(label, nil, style, func() { mode.action(loopy.Action{Do: do}, nil) })
	return padded(8, 8, 12, 0, container.NewBorder(nil, nil, container.NewCenter(textLine(text, 12.5, colMuted)), container.NewCenter(button)))
}

// takeBrowser opens Loopy's browser for the user to act in.
func (mode *loopyMode) takeBrowser() {
	mode.browserOn = true
	mode.syncBrowser()
	mode.action(loopy.Action{Do: "browser.take"}, nil)
}

// syncRemoteBrowser is the same for a Loopy on a server: its page is a tab
// of the server's hidden "loopy" chat.
func (mode *loopyMode) syncRemoteBrowser() {
	if !mode.view.Browser {
		if mode.closeRemote != nil {
			mode.closeRemote()
			mode.closeRemote, mode.remoteTab, mode.remoteShow = nil, "", nil
		}
		mode.showBrowser(nil)
		return
	}
	at := mode.ui.loopyServer()
	go func() {
		client, err := mode.ui.loopyRemote(at)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(mode.ui.ctx, 15*time.Second)
		defer cancel()
		var panel struct{ Tabs []remoteapi.Tab }
		if client.json(ctx, "GET", "/api/chats/"+loopyChatID+"/panel", nil, &panel) != nil {
			return
		}
		fyne.Do(func() {
			for _, tab := range slices.Backward(panel.Tabs) {
				if tab.Kind != "browser" {
					continue
				}
				if tab.Key != mode.remoteTab {
					if mode.closeRemote != nil {
						mode.closeRemote()
					}
					status := widget.NewLabel("")
					remote := &remoteDesktop{parent: mode.ui, client: client, ctx: mode.ui.ctx, window: mode.ui.window, current: loopyChatID, status: status}
					content, closeTab, active := remote.panelContent(tab)
					active(mode.browserOn)
					mode.remoteTab, mode.closeRemote, mode.remoteShow = tab.Key, closeTab, active
					mode.showBrowser(content)
				} else {
					if mode.remoteShow != nil {
						mode.remoteShow(mode.browserOn)
					}
					mode.showBrowser(mode.browserTab)
				}
				return
			}
			mode.showBrowser(nil)
		})
	}()
}

// loopySplit puts the browser pane on the right, about half the width, when
// it shows.
type loopySplit struct{ pane *fyne.Container }

func (s *loopySplit) MinSize(objects []fyne.CanvasObject) fyne.Size { return objects[0].MinSize() }

func (s *loopySplit) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	width := size.Width
	if s.pane.Visible() {
		pane := fyne.Max(380, size.Width*.48)
		width = size.Width - pane
		objects[1].Resize(fyne.NewSize(pane, size.Height))
		objects[1].Move(fyne.NewPos(width, 0))
	}
	objects[0].Resize(fyne.NewSize(width, size.Height))
	objects[0].Move(fyne.NewPos(0, 0))
}

// isPicture says whether a file of Loopy's folder is an image, by its name.
func isPicture(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// sentPictures are the pictures of a message the user sent, as small
// thumbnails on the right, read from Loopy's folder; a click opens one.
func (mode *loopyMode) sentPictures(names []string) fyne.CanvasObject {
	row := container.NewHBox(layout.NewSpacer())
	for _, name := range names {
		thumb := canvas.NewImageFromImage(nil)
		thumb.FillMode = canvas.ImageFillContain
		thumb.ScaleMode = canvas.ImageScaleSmooth
		thumb.CornerRadius = rounded(10)
		thumb.SetMinSize(fyne.NewSize(132, 96))
		var data []byte
		mode.do(func(ctx context.Context, client loopy.Client) (err error) {
			data, err = client.Read(ctx, name)
			return err
		}, func(err error) {
			if err != nil {
				return
			}
			if img, _, err := image.Decode(bytes.NewReader(data)); err == nil {
				thumb.Image = thumbnail(img, 264) // twice the thumbnail's size: not a photo's thousands of pixels kept for each redraw
				thumb.Refresh()
			}
		})
		open := newTapArea(func() {
			if len(data) > 0 {
				mode.ui.openPicture(path.Base(name), core.ImagePart{Mime: http.DetectContentType(data), Data: base64.StdEncoding.EncodeToString(data)})
			}
		})
		row.Add(container.NewStack(thumb, open))
	}
	return padded(3, 0, 0, 0, row)
}
