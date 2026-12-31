// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"1loop/assets"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	fynedriver "fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/widget"
	"github.com/fyne-io/oksvg"
	"github.com/srwiley/rasterx"
	xdraw "golang.org/x/image/draw"
)

// PNG artwork is rasterized from the original DA files; the intro sheet preserves its geometry.
// The work ring is drawn from the DA geometry itself (see workFrame).
//

func brandResource(name string) fyne.Resource {
	data, _ := assets.Artwork.ReadFile("" + name)
	return fyne.NewStaticResource(name, data)
}

func brandImage(name string, width, height float32) *canvas.Image {
	image := canvas.NewImageFromResource(brandResource(name))
	image.FillMode = canvas.ImageFillContain
	image.SetMinSize(fyne.NewSize(width, height))
	return image
}

// brandHex is the brand's amber. Outside the app (window and tray icons,
// the Discord status) the artwork keeps it; inside, it takes the accent.
const brandHex = "#FFB000"

// accentHex is the accent colour as the SVG markup writes it.
func accentHex() string {
	return fmt.Sprintf("#%02X%02X%02X", colAmber.R, colAmber.G, colAmber.B)
}

// inkedArtwork redraws the artwork's white (the wordmark's letters) in the
// theme's text colour: dark letters on the light theme. Its amber takes the
// accent colour.
func inkedArtwork(art image.Image) *image.NRGBA { return currentArtInk().draw(art) }

// accentedArtwork copies the artwork with its amber in the accent colour.
// An amber pixel keeps its brightness against the brand's amber, so the
// antialiased edges, dark or blended, stay smooth.
func accentedArtwork(art image.Image) *image.NRGBA {
	ink := currentArtInk()
	ink.dark = true // the white stays white
	return ink.draw(art)
}

// artInk is what inkedArtwork paints with, read on the UI thread so the
// painting itself can run on another goroutine.
type artInk struct {
	accent  color.NRGBA
	branded bool // the accent is the brand's amber: nothing to change
	dark    bool // the white stays white
	text    color.NRGBA
}

func currentArtInk() artInk {
	return artInk{accent: colAmber, branded: accentHex() == brandHex, dark: themeTokens.Dark, text: colText}
}

func (ink artInk) key() string {
	return fmt.Sprintf("%v%v%v%v", ink.accent, ink.branded, ink.dark, ink.text)
}

func (ink artInk) draw(art image.Image) *image.NRGBA {
	b := art.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.Draw(out, out.Rect, art, b.Min, xdraw.Src)
	if !ink.branded {
		accent := ink.accent
		for i := 0; i < len(out.Pix); i += 4 {
			r, g, bl := int(out.Pix[i]), int(out.Pix[i+1]), int(out.Pix[i+2])
			// Amber: red highest, blue well below green (white and grey are not).
			if r == 0 || r < g || r-bl < 0x40 || g < bl {
				continue
			}
			level := float64(r) / 0xFF
			out.Pix[i] = uint8(float64(accent.R)*level + 0.5)
			out.Pix[i+1] = uint8(float64(accent.G)*level + 0.5)
			out.Pix[i+2] = uint8(float64(accent.B)*level + 0.5)
		}
	}
	if ink.dark {
		return out
	}
	for i := 0; i < len(out.Pix); i += 4 {
		r, g, bl := out.Pix[i], out.Pix[i+1], out.Pix[i+2]
		if min(r, g, bl) > 0xc0 && max(r, g, bl)-min(r, g, bl) < 0x20 { // white, or its antialiased edge
			out.Pix[i], out.Pix[i+1], out.Pix[i+2] = ink.text.R, ink.text.G, ink.text.B
		}
	}
	return out
}

// brandLogo is the logo with its letters in the theme's text colour, drawn
// again when the theme changes.
func brandLogo(width, height float32) *canvas.Image {
	return inkedBrand("1loop-logo.png", width, height)
}

// inkedBrand is a logo's artwork with its letters in the theme's text
// colour, drawn again when the theme changes.
func inkedBrand(name string, width, height float32) *canvas.Image {
	return inkedBrandPart(name, width, height, logoPart{})
}

// logoPart is a band of a logo's columns, in its artwork's pixels: kept
// (only it shows) or cut (all but it shows). Zero: the whole logo.
type logoPart struct {
	from, to int
	keep     bool
}

func (part logoPart) key() string {
	if part.to == 0 {
		return ""
	}
	return fmt.Sprintf("/%d-%d-%v", part.from, part.to, part.keep)
}

// apply clears the columns the part leaves out of a logo drawn from an
// artwork artWidth wide.
func (part logoPart) apply(img image.Image, artWidth int) image.Image {
	if part.to == 0 || img == nil {
		return img
	}
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.Draw(out, out.Rect, img, b.Min, xdraw.Src)
	scale := float64(b.Dx()) / float64(artWidth)
	from, to := int(float64(part.from)*scale+0.5), int(float64(part.to)*scale+0.5)
	for y := 0; y < b.Dy(); y++ {
		row := out.Pix[y*out.Stride:]
		for x := 0; x < b.Dx(); x++ {
			if inside := x >= from && x < to; inside != part.keep {
				row[4*x+3] = 0
				row[4*x], row[4*x+1], row[4*x+2] = 0, 0, 0
			}
		}
	}
	return out
}

// inkedBrandPart is inkedBrand showing only part of the logo.
func inkedBrandPart(name string, width, height float32, part logoPart) *canvas.Image {
	logo := canvas.NewImageFromImage(nil)
	logo.FillMode = canvas.ImageFillContain
	logo.SetMinSize(fyne.NewSize(width, height))
	// Decoding, inking and resampling a 1483 px logo takes tens of ms:
	// done once per ink, off the UI thread, and shared by the windows
	// (#475). The logo shows as soon as it is ready.
	show := func() {
		ink := currentArtInk()
		key := fmt.Sprintf("%s/%s/%.0fx%.0f%s", name, ink.key(), width, height, part.key())
		if inked := logosInked[key]; inked != nil {
			if logo.Image != inked { // the same ink: nothing to draw
				logo.Image = inked
				logo.Refresh()
			}
			return
		}
		brandRingWait.Add(1)
		go func() {
			defer brandRingWait.Done()
			inked := inkedLogo(name, ink, width, height)
			if art := logoArt(name); art != nil && inked != nil {
				inked = part.apply(inked, art.Bounds().Dx())
			}
			fyne.Do(func() {
				if inked == nil { // never with the embedded artwork
					logo.Resource = brandResource(name)
					logo.Refresh()
					return
				}
				if len(logosInked) > 16 {
					clear(logosInked)
				}
				logosInked[key] = inked
				if currentArtInk().key() == ink.key() {
					logo.Image = inked
					logo.Refresh()
				}
			})
		}()
	}
	show()
	onRepaint = append(onRepaint, show)
	return logo
}

var (
	logoArts sync.Map // the logos' artwork, decoded once, by name
	// logosInked are the logos by name, ink and size, shared by the
	// windows. UI thread only.
	logosInked = map[string]image.Image{}
)

func logoArt(name string) image.Image {
	decode, _ := logoArts.LoadOrStore(name, sync.OnceValue(func() image.Image {
		art, _ := png.Decode(bytes.NewReader(brandResource(name).Content()))
		return art
	}))
	return decode.(func() image.Image)()
}

// inkedLogo is a logo in an ink, resampled to three times its size:
// sharp up to a scale of 3, and small enough that the painter's own
// resampling for the screen costs nothing. Any goroutine.
func inkedLogo(name string, ink artInk, width, height float32) image.Image {
	art := logoArt(name)
	if art == nil {
		return nil
	}
	return scaleTo(ink.draw(art), int(3*width+0.5), int(3*height+0.5))
}

// The intro sheet is an 8×8 grid of 144 px cells. It is decoded only when it
// is first shown, and the full-size sheet is dropped again once every frame
// has been resampled for the screen (see loopMark.frame), so the large pixel
// buffer does not stay in memory for the whole session.
var introSheet []image.Image

const introFrames = 64

func introFrame(index int) image.Image {
	if introSheet == nil {
		data, _ := assets.Artwork.ReadFile("work-intro.png")
		sheet, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			panic(err)
		}
		source := sheet.(interface {
			SubImage(image.Rectangle) image.Image
		})
		sheet = inkedArtwork(sheet) // its white "1" in the text colour on a light theme
		source = sheet.(interface {
			SubImage(image.Rectangle) image.Image
		})
		introSheet = make([]image.Image, introFrames)
		for i := range introSheet {
			x, y := (i%8)*144, (i/8)*144
			introSheet[i] = source.SubImage(image.Rect(x, y, x+144, y+144))
		}
	}
	return introSheet[index]
}

// introDrawn are the intro's frames resampled for one ink and size, shared
// by the marks and kept from one intro to the next (each new chat plays
// it): the sheet is decoded and inked once per ink, not at every intro
// (#475). UI thread only.
var introDrawn struct {
	key    string
	frames []image.Image
}

// introFrameAt is an intro frame in the theme's ink, px pixels square.
func introFrameAt(index, px int) image.Image {
	key := fmt.Sprintf("%s/%d", currentArtInk().key(), px)
	if introDrawn.key != key {
		if introDrawn.key != "" {
			introSheet = nil // inked for another accent or theme
		}
		introDrawn.key, introDrawn.frames = key, make([]image.Image, introFrames)
	}
	if introDrawn.frames[index] == nil {
		introDrawn.frames[index] = scaleTo(introFrame(index), px, px)
	}
	return introDrawn.frames[index]
}

var (
	brandRingOnce  sync.Once
	brandRingImage image.Image
	// brandRings are the ring drawn for loopMark.showBrand, by ink and size
	// in pixels, shared by every mark; brandRingJobs the ones being drawn,
	// with the marks waiting for them. UI thread only.
	brandRings    = map[string]image.Image{}
	brandRingJobs = map[string][]*loopMark{}
	brandRingWait sync.WaitGroup // the rings being drawn, for tests
)

func brandRingArt() image.Image {
	brandRingOnce.Do(func() {
		data, _ := assets.Artwork.ReadFile("1loop-ring.png")
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			panic(err)
		}
		brandRingImage = img
	})
	return brandRingImage
}

// brandRing is the ring in the accent and the theme's ink, full size.
func brandRing() image.Image { return currentArtInk().draw(brandRingArt()) }

// scaleTo resamples once with a high quality filter; Fyne then uploads the
// pixels as they are instead of resampling the full-size art every frame.
func scaleTo(src image.Image, w, h int) image.Image {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

// devicePixels converts a length in Fyne units to physical pixels for c.
func devicePixels(canvas fyne.Canvas, length float32) int {
	if canvas == nil {
		return 0
	}
	x0, _ := canvas.PixelCoordinateForPosition(fyne.Position{})
	x1, _ := canvas.PixelCoordinateForPosition(fyne.NewPos(length, 0))
	return x1 - x0
}

// loopMark is the 1loop ring. On the welcome screen it plays the intro sheet
// and rests on the brand artwork; under a working chat it is the work ring
// of the design draft, with the same layers and transitions.
type loopMark struct {
	image *canvas.Image
	size  float32
	state string // "brand", "intro" or a work state
	anim  *fyne.Animation
	px    int
	brand image.Image

	work workRing
}

func newLoopMark(size float32) *loopMark {
	mark := &loopMark{image: brandImage("1loop-ring.png", size, size), state: "brand", size: size}
	// The raw artwork is in the brand's amber: drawn now in the accent,
	// which a saved one has already set by the time the window is built.
	mark.showBrand()
	onRepaint = append(onRepaint, mark.recolour)
	return mark
}

// recolour draws the mark again in a new accent colour.
func (mark *loopMark) recolour() {
	mark.brand = nil
	switch mark.state {
	case "brand":
		mark.showBrand()
	case "intro":
		if mark.anim == nil { // stopped before its end: it would keep the old accent
			mark.state = "brand"
			mark.showBrand()
		}
	default:
		mark.work.lastStep = -1
		mark.tick()
	}
}

// pixels is the mark's size on screen; before it is attached to a window,
// twice its size, which is right on a HiDPI screen.
func (mark *loopMark) pixels() int {
	px := devicePixels(fyne.CurrentApp().Driver().CanvasForObject(mark.image), mark.size)
	if px <= 0 {
		px = int(2 * mark.size)
	}
	if px != mark.px || mark.work.art == nil || !mark.work.art.current() {
		if px != mark.px {
			mark.brand = nil
		}
		mark.px = px
		mark.work.art = ringArtFor(px)
		mark.work.lastStep, mark.work.synced = -1, false
	}
	return px
}

// resize changes the mark's size on screen; its art is drawn again for it.
func (mark *loopMark) resize(size float32) {
	mark.size = size
	mark.image.SetMinSize(fyne.NewSquareSize(size))
	mark.pixels()
	switch mark.state {
	case "brand":
		mark.showBrand()
	case "intro":
	default:
		mark.work.lastStep = -1 // draw now, even if the ring is still
		mark.tick()
	}
}

func (mark *loopMark) show(img image.Image) {
	mark.image.Resource = nil
	mark.image.Image = img
	mark.image.Refresh()
}

func (mark *loopMark) stop() {
	if mark.anim != nil {
		mark.anim.Stop()
		mark.anim = nil
	}
}

func (mark *loopMark) showBrand() {
	px := mark.pixels()
	if mark.brand != nil {
		mark.show(mark.brand)
		return
	}
	// Decoding, inking and resampling the 512 px ring takes tens of ms:
	// done once per ink and size, off the UI thread, and shared by the
	// marks (#475). The mark shows it as soon as it is ready.
	ink := currentArtInk()
	key := fmt.Sprintf("%s/%d", ink.key(), px)
	if ring := brandRings[key]; ring != nil {
		mark.brand = ring
		mark.show(ring)
		return
	}
	waiting, busy := brandRingJobs[key]
	brandRingJobs[key] = append(waiting, mark)
	if busy {
		return
	}
	brandRingWait.Add(1)
	go func() {
		defer brandRingWait.Done()
		ring := scaleTo(ink.draw(brandRingArt()), px, px)
		fyne.Do(func() {
			if len(brandRings) > 16 {
				clear(brandRings)
			}
			brandRings[key] = ring
			for _, waiter := range brandRingJobs[key] {
				if waiter.state == "brand" && waiter.px == px && waiter.brand == nil {
					waiter.brand = ring
					waiter.show(ring)
				}
			}
			delete(brandRingJobs, key)
		})
	}()
}

// intro draws the ring, the "1" and the dot once (DA intro, 1.24 s), then
// settles on the original artwork at full resolution.
func (mark *loopMark) intro() {
	mark.stop()
	mark.state = "intro"
	mark.anim = motion(1240*time.Millisecond, fyne.AnimationLinear, func(progress float32) {
		if mark.state != "intro" {
			return
		}
		if progress >= 1 {
			mark.state = "brand"
			introSheet = nil // the frames drawn stay (introDrawn); the next intro draws those it skipped
			mark.showBrand()
			return
		}
		mark.show(introFrameAt(int(progress*float32(introFrames-1)), mark.pixels()))
	})
}

// setState moves the ring to a work state ("brand" puts the artwork back).
// Like the web page, the ring keeps turning across states: only the centre
// icon changes, and done and stopped close the ring.
func (mark *loopMark) setState(state string) {
	if state == mark.state {
		return
	}
	if state == "brand" {
		mark.stop()
		mark.state = "brand"
		mark.work = workRing{art: mark.work.art}
		mark.showBrand()
		return
	}
	if !workGlyphs[state] {
		state = "think"
	}
	mark.pixels()
	previous := mark.state
	mark.work.change(state, previous == "brand" || previous == "intro", time.Now())
	mark.state = state
	if mark.anim == nil || previous == "intro" { // the intro's own animation must end
		mark.stop()
		mark.anim = fyne.NewAnimation(time.Second, func(float32) { mark.tick() })
		mark.anim.RepeatCount = fyne.AnimationRepeatForever
		mark.anim.Start()
	}
	mark.tick()
}

func (mark *loopMark) tick() {
	now := time.Now()
	img, still := mark.work.frame(now)
	if img != nil {
		mark.show(img)
	}
	if still { // closed and settled: nothing moves until the next state
		mark.stop()
	}
}

// ---------------------------------------------------------------------------
// Work ring. Every layer of the web page is drawn once at the exact screen
// size (strokes included), then the frame is composed with each layer's
// opacity: about 0.1 ms a frame instead of several for a full drawing.

// workGlyphs are the states with a centre icon, drawn from the page's paths.
var workGlyphs = map[string]bool{
	"think": true, "write": true, "wait": true, "call": true, "read": true, "list": true,
	"edit": true, "bash": true, "approval": true, "compact": true, "phone": true, "done": true, "stopped": true,
}

const glyphStyle = `stroke="#F4F4F4" stroke-linecap="round" stroke-linejoin="round" fill="none"`

// glyphMarkup is each icon of the work ring design, path for path.
func glyphMarkup(state string) string {
	switch state {
	case "think": // drawn dot by dot, see thinkDot
		return ""
	case "write":
		return `<path stroke-width="8" d="M49 40 C55.5 40 60 42.5 60 48 C60 42.5 64.5 40 71 40 M60 48 V72 M49 80 C55.5 80 60 77.5 60 72 C60 77.5 64.5 80 71 80"/>`
	case "wait":
		return `<path stroke-width="8.5" d="M60 60 V33 M60 60 L77 71"/><circle cx="60" cy="60" r="6" fill="#F4F4F4" stroke="none"/>`
	case "call":
		return `<path stroke-width="7" d="M52 41 C46 41 47 49 47 53 C47 57 45 60 42 60 C45 60 47 63 47 67 C47 71 46 79 52 79 M68 41 C74 41 73 49 73 53 C73 57 75 60 78 60 C75 60 73 63 73 67 C73 71 74 79 68 79"/>`
	case "read":
		return `<path stroke-width="8" d="M44 49 H76 M44 60 H76 M44 71 H64"/>`
	case "list":
		return `<path stroke-width="8" d="M40.4 50.2 C40.4 47.82 42.22 46 44.6 46 H52.3 L57.2 50.9 H75.4 C77.78 50.9 79.6 52.72 79.6 55.1 V71.2 C79.6 73.58 77.78 75.4 75.4 75.4 H44.6 C42.22 75.4 40.4 73.58 40.4 71.2 Z"/>`
	case "edit":
		return `<path stroke-width="7" d="M46 75 L48.5 64.5 L67 46 L75 54 L56.5 72.5 Z M63 50 L71 58"/>`
	case "bash":
		return `<path stroke-width="8" d="M44 48 L55 59 L44 70 M60 72 H76"/>`
	case "approval":
		return `<path stroke-width="8" d="M60 39.7 L75.95 46.23 V58.55 C75.95 68.41 69.57 75.37 60 79.58 C50.43 75.37 44.05 68.41 44.05 58.55 V46.23 Z"/>`
	case "compact":
		return `<path stroke-width="8" d="M60 37 V52 M52.5 45 L60 52 L67.5 45 M60 83 V68 M52.5 75 L60 68 L67.5 75 M42 60 H78"/>`
	case "phone":
		return `<path stroke-width="7" d="M54 38 H66 C69.31 38 72 40.69 72 44 V76 C72 79.31 69.31 82 66 82 H54 C50.69 82 48 79.31 48 76 V44 C48 40.69 50.69 38 54 38 Z M56.5 72 H63.5"/>`
	case "done":
		return `<path stroke="#FFB000" stroke-width="9" d="M45 61 L55 71 L76 50"/>`
	case "stopped":
		return `<path stroke-width="9" d="M47 47 L73 73 M73 47 L47 73"/>`
	}
	return ""
}

var strokeWidth = regexp.MustCompile(`stroke-width="([0-9.]+)"`)

// drawLayer rasterises markup from the 120 unit grid at px pixels, scaled by
// scale around the centre like the page's CSS transform. oksvg does not
// scale stroke widths with the target or with transforms, so they are
// scaled here.
func drawLayer(markup string, px int, scale float64) image.Image {
	k := float64(px) / 120 * scale
	markup = strokeWidth.ReplaceAllStringFunc(markup, func(attr string) string {
		width, _ := strconv.ParseFloat(strokeWidth.FindStringSubmatch(attr)[1], 64)
		return fmt.Sprintf(`stroke-width="%.3f"`, width*k)
	})
	offset := float64(px)/2 - 60*k
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" fill="none"><g transform="matrix(%.5f 0 0 %.5f %.3f %.3f)">%s</g></svg>`,
		px, px, k, k, offset, offset, markup)
	icon, err := oksvg.ReadIconStream(strings.NewReader(svg))
	if err != nil {
		panic(err) // the markup is fixed: a failure is a programming error
	}
	img := image.NewNRGBA(image.Rect(0, 0, px, px))
	icon.SetTarget(0, 0, float64(px), float64(px))
	icon.Draw(rasterx.NewDasher(px, px, rasterx.NewScannerGV(px, px, img, img.Bounds())), 1)
	return img
}

// ringArt caches the layers drawn for one screen size.
type ringArt struct {
	mu     sync.Mutex // the layers are drawn ahead off the UI thread (prewarm)
	px     int
	steps  int           // positions of the turning ring in a turn (ringSteps)
	turn   time.Duration // how long it takes to turn once: a step per frame of the screen
	warm   bool          // its turning layers are drawn ahead, again after an accent change
	brand  bool          // keeps the brand's amber (the Discord status)
	ink    string        // the amber the layers below were drawn in
	spin   []image.Image // the open ring, at each of its steps
	dots   []image.Image // its dot, which the page shows and hides without a fade
	closed map[string]image.Image
	icons  map[string]image.Image // by state and scale
	steady map[string][]*image.RGBA
}

// ringTurn is how long the open ring takes to turn once.
const ringTurn = 1100 * time.Millisecond

// ringSteps is how many positions the turning ring has: one for each frame
// the screen shows in a turn (66 at 60 Hz, 158 at 144 Hz), and the turn
// that makes exactly one step a frame (1.097 s at 144 Hz). The ring moves
// by one at every frame, always the same angle (workRing.advance); with a
// fixed 72 or 180 steps, a frame moved one step and the next two or three:
// the ring jerked.
func ringSteps() (steps int, turn time.Duration) {
	rate := min(max(int(fynedriver.ScreenRate.Load()), 60), 360)
	steps = int(math.Round(ringTurn.Seconds() * float64(rate)))
	return steps, time.Duration(steps) * time.Second / time.Duration(rate)
}

// ringArts are the marks' layers by size in pixels, shared by every mark of
// that size: the welcome screen's, each pane's work ring, the loading
// screen's. UI thread only.
var ringArts = map[int]*ringArt{}

func ringArtFor(px int) *ringArt {
	if art := ringArts[px]; art == nil || !art.current() { // or the screens changed
		if len(ringArts) > 8 {
			clear(ringArts)
		}
		art = newRingArt(px)
		art.warm = true
		art.prewarm()
		ringArts[px] = art
	}
	return ringArts[px]
}

func newRingArt(px int) *ringArt {
	steps, turn := ringSteps()
	return &ringArt{
		px:     px,
		steps:  steps,
		turn:   turn,
		ink:    accentHex(),
		spin:   make([]image.Image, steps),
		dots:   make([]image.Image, steps),
		closed: map[string]image.Image{},
		icons:  map[string]image.Image{},
		steady: map[string][]*image.RGBA{},
	}
}

// current says whether the art still has a step for each frame of the screens.
func (art *ringArt) current() bool {
	steps, _ := ringSteps()
	return art.steps == steps
}

// ringMarkup and dotMarkup are the page's .spin group.
const (
	ringMarkup = `<path d="M95.24 30.43 A46 46 0 1 1 67.99 14.70" stroke="#FFB000" stroke-width="12" stroke-linecap="round"/>`
	dotMarkup  = `<circle cx="83" cy="20.2" r="6" fill="#F4F4F4"/>`
)

// turnedLayer draws markup at a step of the turn.
func (art *ringArt) turnedLayer(markup string, step int) image.Image {
	return drawLayer(fmt.Sprintf(`<g transform="rotate(%.4f 60 60)">%s</g>`, float64(step)*360/float64(art.steps), markup), art.px, 1)
}

// prewarm draws the turning layers off the UI thread: drawn as the ring
// first turned, they made its first turn stutter.
func (art *ringArt) prewarm() {
	art.mu.Lock()
	ink, spin, dots := art.ink, art.spin, art.dots
	art.mu.Unlock()
	ring := strings.ReplaceAll(ringMarkup, brandHex, ink)
	go func() {
		for step := 0; step < art.steps; step++ {
			ringLayer, dotLayer := art.turnedLayer(ring, step), art.turnedLayer(dotMarkup, step)
			art.mu.Lock()
			if art.ink != ink { // the accent changed meanwhile: drawn again for it
				art.mu.Unlock()
				return
			}
			if spin[step] == nil {
				spin[step] = ringLayer
			}
			if dots[step] == nil {
				dots[step] = dotLayer
			}
			art.mu.Unlock()
		}
	}()
}

// inkedLocked drops the layers when the accent changed, and returns
// markup's amber in the accent (or the brand's, for a brand ring).
func (art *ringArt) inkedLocked(markup string) string {
	ink := brandHex
	if !art.brand {
		ink = accentHex()
	}
	if ink != art.ink {
		art.spin = make([]image.Image, art.steps)
		art.dots = make([]image.Image, art.steps)
		art.closed = map[string]image.Image{}
		art.icons = map[string]image.Image{}
		art.steady = map[string][]*image.RGBA{}
		art.ink = ink
		if art.warm {
			go art.prewarm() // it takes the lock held here
		}
	}
	return strings.ReplaceAll(markup, brandHex, ink)
}

func (art *ringArt) inked(markup string) string {
	art.mu.Lock()
	defer art.mu.Unlock()
	return art.inkedLocked(markup)
}

// step is the position of the turning ring nearest to angle.
func (art *ringArt) step(angle float64) int {
	return int(math.Round(angle/360*float64(art.steps))) % art.steps
}

// angleOf is the rotation of a step.
func (art *ringArt) angleOf(step int) float64 { return float64(step) * 360 / float64(art.steps) }

// open and dot draw the page's .spin group at a rotation.
func (art *ringArt) open(angle float64) image.Image { return art.turned(&art.spin, angle, ringMarkup) }
func (art *ringArt) dot(angle float64) image.Image  { return art.turned(&art.dots, angle, dotMarkup) }

func (art *ringArt) turned(cache *[]image.Image, angle float64, markup string) image.Image {
	art.mu.Lock()
	markup = art.inkedLocked(markup)
	step := art.step(angle)
	if img := (*cache)[step]; img != nil {
		art.mu.Unlock()
		return img
	}
	ink := art.ink
	art.mu.Unlock()
	img := art.turnedLayer(markup, step)
	art.mu.Lock()
	if art.ink == ink && (*cache)[step] == nil {
		(*cache)[step] = img
	}
	art.mu.Unlock()
	return img
}

func (art *ringArt) full(color string) image.Image {
	color = art.inked(color)
	if art.closed[color] == nil {
		art.closed[color] = drawLayer(`<circle cx="60" cy="60" r="46" stroke="`+color+`" stroke-width="12"/>`, art.px, 1)
	}
	return art.closed[color]
}

// icon draws a centre icon at a scale rounded to a hundredth, the steps of
// the pop-in transition.
func (art *ringArt) icon(name string, scale float64) image.Image {
	scale = math.Round(scale*100) / 100
	key := fmt.Sprintf("%s@%.2f", name, scale)
	art.inked("")
	if art.icons[key] == nil {
		markup := glyphMarkup(name)
		if strings.HasPrefix(name, "dot") { // one of the three thinking dots
			markup = fmt.Sprintf(`<circle cx="%s" cy="60" r="5" fill="#F4F4F4"/>`, strings.TrimPrefix(name, "dot"))
		}
		art.icons[key] = drawLayer(art.inked(`<g `+glyphStyle+`>`+markup+`</g>`), art.px, scale)
	}
	return art.icons[key]
}

// Timing functions of the page's CSS.
var (
	cssEase      = cubicBezier(0.25, 0.1, 0.25, 1)
	cssEaseInOut = cubicBezier(0.42, 0, 0.58, 1)
	cssPop       = cubicBezier(0.34, 1.56, 0.64, 1)
)

// cubicBezier returns a CSS cubic-bezier() timing function.
func cubicBezier(x1, y1, x2, y2 float64) func(float64) float64 {
	curve := func(a, b, t float64) float64 { return 3*a*(1-t)*(1-t)*t + 3*b*(1-t)*t*t + t*t*t }
	return func(x float64) float64 {
		if x <= 0 {
			return 0
		}
		if x >= 1 {
			return 1
		}
		t := x
		for i := 0; i < 8; i++ { // Newton steps on x(t) = x
			slope := 3*x1*(1-t)*(1-t) + 6*(x2-x1)*(1-t)*t + 3*(1-x2)*t*t
			if math.Abs(slope) < 1e-6 {
				break
			}
			t -= (curve(x1, x2, t) - x) / slope
			t = math.Max(0, math.Min(1, t))
		}
		return curve(y1, y2, t)
	}
}

// fade is one CSS opacity transition.
type fade struct {
	from, to float64
	at       time.Time
	length   time.Duration
}

func (transition fade) value(now time.Time) float64 {
	p := float64(now.Sub(transition.at)) / float64(transition.length)
	return transition.from + (transition.to-transition.from)*cssEase(p)
}

func (transition fade) settled(now time.Time) bool {
	return now.Sub(transition.at) >= transition.length
}

// glyphLayer is a centre icon fading in or out.
type glyphLayer struct {
	state   string
	at      time.Time
	leaving bool
}

type workRing struct {
	art         *ringArt
	state       string
	angle       float64 // the open ring's rotation, kept across states
	last        time.Time
	shown       int  // the step shown: one more at each frame (advance)
	synced      bool // shown follows angle
	lastStep    int  // the step of the last steady frame; -1 draws the next one
	open, full  fade
	fullColor   string
	glyphs      []glyphLayer
	thinkOrigin time.Time
	scratch     [2]*image.RGBA // reused for transitions and "think"
	buf         int
}

// nextBuffer returns a cleared RGBA buffer of px×px, alternating between two
// so the image handed to canvas.Image is not overwritten before upload.
func (ring *workRing) nextBuffer(px int) *image.RGBA {
	ring.buf ^= 1
	img := ring.scratch[ring.buf]
	if img == nil || img.Bounds().Dx() != px || img.Bounds().Dy() != px {
		img = image.NewRGBA(image.Rect(0, 0, px, px))
		ring.scratch[ring.buf] = img
	} else {
		clear(img.Pix)
	}
	return img
}

// change starts the page's transitions towards a new state.
func (ring *workRing) change(state string, fresh bool, now time.Time) {
	closed := state == "done" || state == "stopped"
	target := func(on bool) float64 {
		if on {
			return 1
		}
		return 0
	}
	if fresh { // first state after the brand artwork: no fade from nothing
		ring.open = fade{from: target(!closed), to: target(!closed), at: now, length: 250 * time.Millisecond}
		ring.full = fade{from: target(closed), to: target(closed), at: now, length: 250 * time.Millisecond}
		ring.glyphs, ring.last, ring.lastStep, ring.synced = nil, now, -1, false
	} else {
		ring.open = fade{from: ring.open.value(now), to: target(!closed), at: now, length: 250 * time.Millisecond}
		ring.full = fade{from: ring.full.value(now), to: target(closed), at: now, length: 250 * time.Millisecond}
		ring.lastStep = -1
	}
	ring.fullColor = brandHex // drawn in the accent
	if state == "stopped" {
		ring.fullColor = "#5C5C5C"
	}
	for i := range ring.glyphs {
		if !ring.glyphs[i].leaving {
			ring.glyphs[i].leaving, ring.glyphs[i].at = true, now
		}
	}
	ring.glyphs = append(ring.glyphs, glyphLayer{state: state, at: now})
	if state == "think" && ring.thinkOrigin.IsZero() {
		ring.thinkOrigin = now
	}
	ring.state = state
}

// advance moves the ring shown by one step a frame. A step is a frame of
// the screen (ringSteps), but the loop's ticks are not exact: rounding the
// angle at each tick moved the ring by none, one or two steps in turn near
// a half step. One step at each tick keeps every frame the same angle on;
// the ring follows the clock again only when it fell a frame behind or more
// (a busy loop) or ran ahead.
func (ring *workRing) advance() {
	steps := float64(ring.art.steps)
	ideal := ring.angle / 360 * steps
	behind := math.Mod(ideal-float64(ring.shown)+1.5*steps, steps) - 0.5*steps
	switch {
	case !ring.synced || behind < -1 || behind >= 1.7:
		ring.shown, ring.synced = ring.art.step(ring.angle), true
	case behind >= 0.3:
		ring.shown = (ring.shown + 1) % ring.art.steps
	}
}

// frame composes the ring at now. It returns nil when nothing visible
// changed since the last frame, and still once a closed ring has settled.
func (ring *workRing) frame(now time.Time) (img image.Image, still bool) {
	closed := ring.state == "done" || ring.state == "stopped"
	if !closed {
		ring.angle = math.Mod(ring.angle+float64(now.Sub(ring.last))/float64(ring.art.turn)*360, 360)
	}
	ring.last = now
	if !closed || !ring.synced {
		ring.advance()
	}
	turned := ring.art.angleOf(ring.shown)
	px := ring.art.px
	settled := ring.open.settled(now) && ring.full.settled(now)
	kept := ring.glyphs[:0]
	for _, glyphLayer := range ring.glyphs {
		elapsed := float64(now.Sub(glyphLayer.at))
		if glyphLayer.leaving && elapsed >= float64(320*time.Millisecond) {
			continue // gone
		}
		if elapsed < float64(320*time.Millisecond) {
			settled = false
		}
		kept = append(kept, glyphLayer)
	}
	ring.glyphs = kept
	// Steady spinning state (e.g. "write", "bash", "read"): follow the screen's
	// native VSync refresh rate (60/120/144/240 Hz) and only emit a new frame
	// when the rotation step advances, with zero allocations per tick.
	if !closed && settled && len(kept) == 1 && !kept[0].leaving && kept[0].state != "think" {
		ring.art.inked("")
		step := ring.shown
		if step == ring.lastStep {
			return nil, false
		}
		ring.lastStep = step
		frames := ring.art.steady[kept[0].state]
		if frames == nil {
			frames = make([]*image.RGBA, ring.art.steps)
			ring.art.steady[kept[0].state] = frames
		}
		if frames[step] == nil {
			out := image.NewRGBA(image.Rect(0, 0, px, px))
			draw.Draw(out, out.Bounds(), ring.art.open(turned), image.Point{}, draw.Over)
			draw.Draw(out, out.Bounds(), ring.art.dot(turned), image.Point{}, draw.Over)
			draw.Draw(out, out.Bounds(), ring.art.icon(kept[0].state, 1), image.Point{}, draw.Over)
			frames[step] = out
		}
		return frames[step], false
	}
	out := ring.nextBuffer(px)
	layer := func(src image.Image, opacity float64) {
		if opacity <= 0.004 {
			return
		}
		if opacity >= 0.996 {
			draw.Draw(out, out.Bounds(), src, image.Point{}, draw.Over)
			return
		}
		mask := image.NewUniform(color.Alpha{A: uint8(math.Min(1, opacity)*255 + 0.5)})
		draw.DrawMask(out, out.Bounds(), src, image.Point{}, mask, image.Point{}, draw.Over)
	}
	layer(ring.art.open(turned), ring.open.value(now))
	if !closed { // .dot has no transition on the page: it goes at once
		layer(ring.art.dot(turned), 1)
	}
	layer(ring.art.full(ring.fullColor), ring.full.value(now))
	for _, glyphLayer := range ring.glyphs {
		elapsed := float64(now.Sub(glyphLayer.at))
		opacity := cssEase(elapsed / float64(220*time.Millisecond))
		scale := 0.7 + 0.3*cssPop(elapsed/float64(320*time.Millisecond))
		if glyphLayer.leaving {
			opacity, scale = 1-opacity, 1.7-scale
		}
		if glyphLayer.state == "think" {
			// The page's think keyframes: each dot breathes over 1.2 s,
			// the next ones 0.15 s and 0.3 s later.
			for i, cx := range []string{"46", "60", "74"} {
				t := float64(now.Sub(ring.thinkOrigin))/float64(1200*time.Millisecond) - 0.125*float64(i)
				layer(ring.art.icon("dot"+cx, scale), opacity*thinkOpacity(t))
			}
			continue
		}
		layer(ring.art.icon(glyphLayer.state, scale), opacity)
	}
	return out, closed && settled
}

// thinkOpacity follows @keyframes think: .25 at 0 %, 1 at 40 %, .25 at
// 100 %, eased in and out between keyframes.
func thinkOpacity(t float64) float64 {
	t -= math.Floor(t)
	if t < 0.4 {
		return 0.25 + 0.75*cssEaseInOut(t/0.4)
	}
	return 1 - 0.75*cssEaseInOut((t-0.4)/0.6)
}

// Keep chat and composer comfortably narrow while letting the window resize.
type columnLayout struct {
	width    float32
	inset    float32
	endInset func() float32 // optional extra right clearance (e.g. folded panel toggle)
	fits     bool           // never wider than its view, whatever its widest row asks for
}

func (layoutSpec columnLayout) rightInset() float32 {
	right := layoutSpec.inset
	if layoutSpec.endInset != nil {
		right = fyne.Max(right, layoutSpec.endInset())
	}
	return right
}

func (layoutSpec columnLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(objects) == 0 {
		return fyne.Size{}
	}
	size := objects[0].MinSize()
	if layoutSpec.fits {
		size.Width = 0
	}
	size.Width = fyne.Min(size.Width, layoutSpec.width) + layoutSpec.inset + layoutSpec.rightInset()
	size.Height += 2 * layoutSpec.inset
	return size
}

func (layoutSpec columnLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	left := layoutSpec.inset
	right := layoutSpec.rightInset()
	width := fyne.Min(layoutSpec.width, fyne.Max(0, size.Width-left-right))
	x := (size.Width - width) / 2
	if x+width > size.Width-right {
		x = size.Width - right - width
	}
	if x < left {
		x = left
	}
	for _, object := range objects {
		object.Move(fyne.NewPos(x, layoutSpec.inset))
		object.Resize(fyne.NewSize(width, fyne.Max(0, size.Height-2*layoutSpec.inset)))
	}
}

// launchScreen plays the launch animation with the original wordmark PNG.
// The PNG is only cut into its four separate glyphs (viewBox columns), never
// redrawn: "1" drops in, "l" rises, the loop is revealed left to right as if
// drawn, "p" slides in; then the layer fades to the app. Click skips.
type launchScreen struct {
	widget.BaseWidget
	canvas fyne.Canvas
	bg     *canvas.Rectangle
	parts  [4]*canvas.Image
	cuts   [4]image.Image
	scaled [4]image.Image // cuts resampled to screen pixels
	px     int
	bounds [4][2]float32 // left edge and width of each glyph, in display units
	t      float32       // elapsed milliseconds
	anim   *fyne.Animation
	done   func()
}

const (
	launchLength = 2200 // the sequence's own timeline, in milliseconds, as the DA times it
	// launchPlay is how long it plays: about as long as 1loop takes to load,
	// not longer, so the intro never keeps the user waiting. The whole
	// timeline plays faster, in the same proportions.
	launchPlay   = 1300 * time.Millisecond
	launchHeight = 132 // display height of the wordmark
)

func newLaunchScreen(canvasValue fyne.Canvas, done func()) *launchScreen {
	screen := &launchScreen{canvas: canvasValue, done: done, bg: canvas.NewRectangle(colBackground)}
	data, _ := assets.Artwork.ReadFile("1loop-wordmark.png")
	sheet, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		panic(err)
	}
	sheet = inkedArtwork(sheet)
	src := sheet.(interface {
		SubImage(image.Rectangle) image.Image
	})
	// Column cuts between glyphs, from the SVG viewBox (-16..277.41 -> 1131 px).
	w, h := sheet.Bounds().Dx(), sheet.Bounds().Dy()
	edges := []int{0, 246, 334, 830, w}
	scale := float32(launchHeight) / float32(h)
	for i := range screen.parts {
		screen.cuts[i] = src.SubImage(image.Rect(edges[i], 0, edges[i+1], h))
		img := canvas.NewImageFromImage(screen.cuts[i])
		img.FillMode = canvas.ImageFillStretch
		img.ScaleMode = canvas.ImageScaleFastest // pre-resampled below; GPU does the 4 % settle
		img.Translucency = 1
		screen.parts[i] = img
		screen.bounds[i] = [2]float32{float32(edges[i]) * scale, float32(edges[i+1]-edges[i]) * scale}
	}
	screen.ExtendBaseWidget(screen)
	return screen
}

func (screen *launchScreen) show() {
	screen.Resize(screen.canvas.Size())
	screen.canvas.Overlays().Add(screen)
}

func (screen *launchScreen) play() {
	screen.anim = motion(launchPlay, fyne.AnimationLinear, func(p float32) {
		screen.t = p * launchLength
		screen.Refresh()
		if p >= 1 {
			screen.finish()
		}
	})
}

func (screen *launchScreen) Tapped(*fyne.PointEvent) { screen.finish() }

func (screen *launchScreen) finish() {
	if screen.done == nil {
		return
	}
	if screen.anim != nil {
		screen.anim.Stop()
	}
	screen.canvas.Overlays().Remove(screen)
	// The sequence never plays again: release its decoded artwork.
	for i := range screen.parts {
		screen.parts[i].Image = nil
		screen.cuts[i], screen.scaled[i] = nil, nil
	}
	done := screen.done
	screen.done = nil
	done()
}

func clamp01(x float32) float32 { return fyne.Min(1, fyne.Max(0, x)) }

// Curves from the DA CSS: cubic-bezier(.34,1.56,.64,1) overshoots like
// easeOutBack; (.65,0,.35,1) is a symmetric ease-in-out.
func easeBack(x float32) float32 {
	x = clamp01(x) - 1
	return 1 + 2.70158*x*x*x + 1.70158*x*x
}

func easeInOut(x float32) float32 {
	x = clamp01(x)
	if x < 0.5 {
		return 4 * x * x * x
	}
	x = -2*x + 2
	return 1 - x*x*x/2
}

func easeOut(x float32) float32 {
	x = 1 - clamp01(x)
	return 1 - x*x*x
}

func (screen *launchScreen) CreateRenderer() fyne.WidgetRenderer { return &launchRenderer{screen} }

type launchRenderer struct{ launchScreen *launchScreen }

func (renderer *launchRenderer) Layout(size fyne.Size) {
	screen := renderer.launchScreen
	t := screen.t
	screen.bg.Resize(size)
	unit := float32(launchHeight) / 132.8 // display px per viewBox unit
	settle := 0.96 + 0.04*easeOut(t/1500)
	total := screen.bounds[3][0] + screen.bounds[3][1]
	left := (size.Width - total*settle) / 2
	top := (size.Height-launchHeight*settle)/2 - 20
	offsets := [4]fyne.Position{
		fyne.NewPos(0, -40*unit*(1-easeBack(t/520))),
		fyne.NewPos(0, 28*unit*(1-easeBack((t-120)/460))),
		{},
		fyne.NewPos(28*unit*(1-easeBack((t-760)/480)), 0),
	}
	for i, part := range screen.parts {
		width := screen.bounds[i][1]
		if i == 2 {
			width *= easeInOut((t - 280) / 700) // loop drawn left to right
		}
		// A zero-sized image cannot be painted, so keep it hidden until it
		// has width; a transparent one is not drawn either (the first frame,
		// before the sequence plays: four textures of the full artwork).
		if width*settle < 1 || part.Translucency >= 1 {
			part.Hide()
			continue
		}
		part.Show()
		part.Move(fyne.NewPos(left+screen.bounds[i][0]*settle+offsets[i].X, top+offsets[i].Y))
		part.Resize(fyne.NewSize(width*settle, launchHeight*settle))
	}
}

func (renderer *launchRenderer) MinSize() fyne.Size { return fyne.Size{} }

// prepare resamples the glyphs once for the screen's pixel density.
func (screen *launchScreen) prepare() {
	px := devicePixels(screen.canvas, launchHeight)
	if px <= 0 || px == screen.px {
		return
	}
	screen.px = px
	for i, cut := range screen.cuts {
		b := cut.Bounds()
		w := int(float32(b.Dx())*float32(px)/float32(b.Dy()) + 0.5)
		screen.scaled[i] = scaleTo(cut, w, px)
		screen.parts[i].Image = screen.scaled[i]
		screen.parts[i].Refresh()
	}
}

func (renderer *launchRenderer) Refresh() {
	screen := renderer.launchScreen
	if screen.done == nil {
		return // finished: its artwork has been released
	}
	t := screen.t
	screen.prepare()
	out := easeOut((t - 1800) / 400)
	starts := [4][2]float32{{0, 520}, {120, 460}, {280, 120}, {760, 480}}
	for i, part := range screen.parts {
		in := clamp01((t - starts[i][0]) / starts[i][1])
		// Read at draw time: no texture rebuild for a fade.
		part.Translucency = float64(fyne.Max(1-in, out))
	}
	// Reveal the loop by cropping the original pixels, never by redrawing.
	loop := screen.scaled[2]
	if loop == nil {
		loop = screen.cuts[2]
	}
	b := loop.Bounds()
	reveal := easeInOut((t - 280) / 700)
	visible := b.Min.X + int(float32(b.Dx())*reveal+0.5)
	if visible <= b.Min.X {
		visible = b.Min.X + 1
	}
	if current := screen.parts[2].Image; current == nil || current.Bounds().Max.X != visible {
		screen.parts[2].Image = loop.(interface {
			SubImage(image.Rectangle) image.Image
		}).SubImage(image.Rect(b.Min.X, b.Min.Y, visible, b.Max.Y))
		screen.parts[2].Refresh()
	}
	screen.bg.FillColor = color.NRGBA{R: colBackground.R, G: colBackground.G, B: colBackground.B, A: uint8(255 * (1 - out))}
	renderer.Layout(screen.Size())
	screen.bg.Refresh() // marks the frame dirty; positions and fades are read at draw time
}

func (renderer *launchRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{
		renderer.launchScreen.bg,
		renderer.launchScreen.parts[0],
		renderer.launchScreen.parts[1],
		renderer.launchScreen.parts[2],
		renderer.launchScreen.parts[3],
	}
}

func (renderer *launchRenderer) Destroy() {}
