// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/scrollbar"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/palette"
	"slices"
)

// One neutral palette shared by every surface, popup and dialog: the dark
// theme's until the saved theme is applied (theming.go sets them all).
var (
	colBackground  = palette.Dark.Background
	colSidebar     = palette.Dark.Sidebar
	colSurface     = palette.Dark.Surface
	colPopover     = palette.Dark.Popover
	colRaised      = palette.Dark.Raised
	colField       = palette.Dark.Field
	colCode        = palette.Dark.Code
	colBorder      = palette.Dark.Border
	colBorderSoft  = palette.Dark.BorderSoft
	colBorderHot   = palette.Dark.BorderHot
	colBorderHover = palette.Dark.BorderHover
	colPopBorder   = palette.Dark.PopBorder
	colText        = palette.Dark.Text
	colTextSoft    = palette.Dark.TextSoft
	colMuted       = palette.Dark.Muted
	colPlaceholder = palette.Dark.Placeholder
	colFaint       = palette.Dark.Faint
	colTrack       = palette.Dark.Track
	colKnobOff     = palette.Dark.KnobOff
	colHover       = palette.Dark.Hover
	colSelected    = palette.Dark.Selected
	colMenuHover   = palette.Dark.MenuHover
	colPressed     = palette.Dark.Pressed
	colScrollBar   = palette.Dark.ScrollBar
	colOverlay     = palette.Dark.Overlay
	colDanger      = palette.Dark.Danger
	colClose       = palette.Dark.Close
	colCloseHot    = palette.Dark.CloseHot
	colAdded       = palette.Dark.Added
	colDiffAdded   = palette.Dark.DiffAdded
	colDiffRemoved = palette.Dark.DiffRemoved

	// The accent and what is made from it (palette.Derive).
	colAmber     = darkAccent.Accent
	colAmberHot  = darkAccent.AccentHot
	colInk       = darkAccent.OnAccent // text and icons on the accent
	colFocus     = darkAccent.Focus
	colSelection = darkAccent.Selection
	colRing      = darkAccent.Ring
)

var darkAccent = palette.Derive(palette.Dark, palette.AccentColor(palette.DefaultAccent))

// Sizes are CSS-like pixels: the window scale follows the desktop (Xft.dpi),
// so 13 here renders like 13px text in a browser on the same screen.
type loopTheme struct{ fyne.Theme }

func (themeSpec loopTheme) Color(name fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	// The variant is the system's: the theme setting chose the colours
	// already (theming.go).
	if c, ok := tintColors[name]; ok {
		return c
	}
	switch name {
	case theme.ColorNameBackground:
		return colBackground
	case theme.ColorNameForeground:
		return colText
	case theme.ColorNameButton:
		return colRaised
	case theme.ColorNameDisabledButton:
		return colSurface
	case theme.ColorNameDisabled:
		return colFaint
	case theme.ColorNamePlaceHolder:
		return colPlaceholder
	case theme.ColorNameInputBackground:
		return colField
	case theme.ColorNameInputBorder:
		return colBorder
	case theme.ColorNameMenuBackground:
		return colPopover
	case theme.ColorNameOverlayBackground:
		return colSurface
	case theme.ColorNameHeaderBackground:
		return colSidebar
	case theme.ColorNamePrimary, theme.ColorNameHyperlink, theme.ColorNameWarning:
		return colAmber
	case theme.ColorNameForegroundOnPrimary, theme.ColorNameForegroundOnWarning,
		theme.ColorNameForegroundOnError, theme.ColorNameForegroundOnSuccess:
		return colInk
	case theme.ColorNameError:
		return colDanger
	case theme.ColorNameSuccess:
		return colAdded
	case theme.ColorNameHover:
		return colHover
	case theme.ColorNamePressed:
		return colPressed
	case theme.ColorNameFocus:
		return colFocus
	case theme.ColorNameSelection:
		return colSelection
	case theme.ColorNameSeparator:
		return colBorderSoft
	case theme.ColorNameScrollBar:
		return colScrollBar
	case theme.ColorNameScrollBarBackground: // the track, under the pointer
		return overlay(0x0c)
	case scrollbar.ColorNameHover:
		return withAlpha(colMuted, 0.85)
	case theme.ColorNameShadow:
		return color.NRGBA{A: 0x30} // scroll edge fades; dialog dims are drawn by our sheets
	}
	variant := theme.VariantDark
	if !themeTokens.Dark {
		variant = theme.VariantLight
	}
	return themeSpec.Theme.Color(name, variant)
}

// Inter is the face Codex and GNOME use; it is read from the system when
// installed (Debian: fonts-inter) and Fyne's bundled font is kept otherwise.
var interFaces = func() map[string]fyne.Resource {
	faces := map[string]fyne.Resource{}
	for key, file := range map[string]string{"regular": "Inter-Regular.otf", "bold": "Inter-SemiBold.otf",
		"italic": "Inter-Italic.otf", "boldItalic": "Inter-SemiBoldItalic.otf"} {
		for _, dir := range []string{"/usr/share/fonts/opentype/inter/", "/usr/share/fonts/inter/", "/usr/local/share/fonts/"} {
			if data, err := os.ReadFile(dir + file); err == nil {
				faces[key] = fyne.NewStaticResource(file, data)
				break
			}
		}
	}
	return faces
}()

func (themeSpec loopTheme) Font(style fyne.TextStyle) fyne.Resource {
	key := "regular"
	switch {
	case style.Monospace:
		if face, ok := themeFonts["mono"]; ok {
			return face
		}
		return themeSpec.Theme.Font(style)
	case style.Symbol:
		return themeSpec.Theme.Font(style)
	case style.Bold && style.Italic:
		key = "boldItalic"
	case style.Bold:
		key = "bold"
	case style.Italic:
		key = "italic"
	}
	if face, ok := themeFonts[key]; ok {
		return face
	}
	if face, ok := themeFonts["regular"]; ok && key == "boldItalic" { // a theme's font, never Inter's
		return face
	}
	if face, ok := interFaces[key]; ok {
		return face
	}
	return themeSpec.Theme.Font(style)
}

func (themeSpec loopTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameText:
		return 14
	case theme.SizeNameCaptionText:
		return 12
	case theme.SizeNameHeadingText:
		return 18
	case theme.SizeNameSubHeadingText:
		return 15
	case theme.SizeNamePadding:
		return 4
	case theme.SizeNameInnerPadding:
		return 8
	case theme.SizeNameLineSpacing:
		return 4
	case theme.SizeNameInlineIcon:
		return 18
	case theme.SizeNameInputBorder:
		return 1
	case theme.SizeNameInputRadius:
		return rounded(8)
	case theme.SizeNameSelectionRadius:
		return rounded(3)
	case theme.SizeNameScrollBar:
		return scrollbar.Wide
	case theme.SizeNameScrollBarSmall:
		return scrollbar.Thin
	case theme.SizeNameSeparatorThickness:
		return 1
	}
	return themeSpec.Theme.Size(name)
}

// The composer edits text directly on its surface, without a nested field box.
type bareInputTheme struct{ fyne.Theme }

func (themeSpec bareInputTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	// No shadow either where a long prompt scrolls: it darkened the card's
	// top and bottom in bands.
	if name == theme.ColorNameInputBackground || name == theme.ColorNameInputBorder || name == theme.ColorNameShadow {
		return color.Transparent
	}
	return themeSpec.Theme.Color(name, v)
}

func mix(a, b color.NRGBA, f float32) color.NRGBA {
	l := func(x, y uint8) uint8 { return uint8(float32(x) + (float32(y)-float32(x))*f + 0.5) }
	return color.NRGBA{R: l(a.R, b.R), G: l(a.G, b.G), B: l(a.B, b.B), A: l(a.A, b.A)}
}

func textLine(text string, size float32, c color.Color) *canvas.Text {
	t := canvas.NewText(text, c)
	t.TextSize = size
	return t
}

func spacer(width, height float32) *canvas.Rectangle {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(width, height))
	return r
}

func padded(top, bottom, left, right float32, object fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedLayout(top, bottom, left, right), object)
}

// relayout places a container's objects again without redrawing them.
// Container.Refresh refreshes every descendant, which on the conversation
// means parsing and measuring all its text: far too slow for an animation.
func relayout(c *fyne.Container) {
	c.Layout.Layout(c.Objects, c.Size())
}

// surface draws a rounded, finely bordered card behind content.
func surface(content fyne.CanvasObject, fill, stroke color.Color, radius, pad float32) *fyne.Container {
	background := canvas.NewRectangle(fill)
	background.CornerRadius = rounded(radius)
	if stroke != nil {
		background.StrokeColor = stroke
		background.StrokeWidth = 1
	}
	return container.NewStack(background, padded(pad, pad, pad, pad, content))
}

func fitText(text string, size float32, style fyne.TextStyle, width float32) string {
	if width <= 0 || (len(text) <= 600 && textSize(text, size, style).Width <= width) {
		return text
	}
	runes := []rune(text)
	if len(runes) > 600 { // no row is that wide: never measure a whole one-line script
		runes = runes[:600]
	}
	low, high := 0, len(runes)
	for low < high {
		mid := (low + high + 1) / 2
		if textSize(string(runes[:mid])+"…", size, style).Width <= width {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return string(runes[:low]) + "…"
}

// ---------------------------------------------------------------------------
// Thin line icons (UI glyphs, not brand artwork). currentColor is replaced by
// the exact ink of the row that shows them.

func lineIcon(name, body string) fyne.Resource {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`
	return fyne.NewStaticResource("1loop-"+name+".svg", []byte(heavierStrokes(svg)))
}

// iconStrokeWeight thickens every stroke of the interface's icons (line and
// file type icons) by 10 %. Drawn sharp at a fractional scale (125 %), the
// 1.5 strokes read thinner than they did through the compositor's blur.
const iconStrokeWeight = 1.1

var strokeWidthAttr = regexp.MustCompile(`stroke-width="([0-9.]+)"`)

// heavierStrokes multiplies each stroke-width of an icon's SVG by
// iconStrokeWeight.
func heavierStrokes(svg string) string {
	return strokeWidthAttr.ReplaceAllStringFunc(svg, func(attr string) string {
		width, err := strconv.ParseFloat(strokeWidthAttr.FindStringSubmatch(attr)[1], 64)
		if err != nil {
			return attr
		}
		return `stroke-width="` + strconv.FormatFloat(math.Round(width*iconStrokeWeight*1000)/1000, 'f', -1, 64) + `"`
	})
}

var (
	iconChevron      = lineIcon("chevron", `<path d="M4.5 6.5 8 10l3.5-3.5"/>`)
	iconChevronLeft  = lineIcon("chevron-left", `<path d="M9.5 4.5 6 8l3.5 3.5"/>`)
	iconSliders      = lineIcon("sliders", `<path d="M2.5 5h6M11.5 5h2M2.5 11h2M7.5 11h6"/><circle cx="10" cy="5" r="1.5"/><circle cx="6" cy="11" r="1.5"/>`)
	iconPlug         = lineIcon("plug", `<path d="M6 2.5v3M10 2.5v3M4.5 5.5h7v2.2a3.5 3.5 0 0 1-7 0zM8 11.2v2.3"/>`)
	iconPhone        = lineIcon("phone", `<rect x="4.5" y="2" width="7" height="12" rx="1.6"/><path d="M7.2 11.8h1.6"/>`)
	iconChevronRight = lineIcon("chevron-right", `<path d="M6.5 4.5 10 8l-3.5 3.5"/>`)
	iconChevronUp    = lineIcon("chevron-up", `<path d="M4.5 9.5 8 6l3.5 3.5"/>`)
	iconCheck        = lineIcon("check", `<path d="M3.5 8.4 6.6 11.4 12.5 4.8"/>`)
	iconMinimize     = lineIcon("minimize", `<path d="M4 8h8"/>`)
	iconMaximize     = lineIcon("maximize", `<rect x="4" y="4" width="8" height="8" rx="1.2"/>`)
	iconClose        = lineIcon("close", `<path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/>`)
	iconZoomIn       = lineIcon("zoom-in", `<circle cx="7" cy="7" r="4.5"/><path d="M10.3 10.3 13.5 13.5M5 7h4M7 5v4"/>`)
	iconZoomOut      = lineIcon("zoom-out", `<circle cx="7" cy="7" r="4.5"/><path d="M10.3 10.3 13.5 13.5M5 7h4"/>`)
	iconFit          = lineIcon("fit", `<path d="M2.5 6V3.5a1 1 0 0 1 1-1H6M10 2.5h2.5a1 1 0 0 1 1 1V6M13.5 10v2.5a1 1 0 0 1-1 1H10M6 13.5H3.5a1 1 0 0 1-1-1V10"/>`)
	iconDownload     = lineIcon("download", `<path d="M8 2.5v8M4.8 7.5 8 10.7l3.2-3.2M3 13.5h10"/>`)
	iconSidebar      = lineIcon("sidebar", `<rect x="2.5" y="3" width="11" height="10" rx="2"/><path d="M6.5 3v10"/>`)
	iconMore         = lineIcon("more", `<path d="M3.2 8h.01M8 8h.01M12.8 8h.01" stroke-width="3.1"/>`)
	iconPlus         = lineIcon("plus", `<path d="M8 3v10M3 8h10" stroke-width="1.8"/>`)
	iconCopy         = lineIcon("copy", `<rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.6"/><path d="M10.5 5.5V4.2c0-.7-.5-1.2-1.2-1.2H4.2C3.5 3 3 3.5 3 4.2v5.1c0 .7.5 1.2 1.2 1.2h1.3"/>`)
	iconTrash        = lineIcon("trash", `<path d="M3 4.5h10M6.5 4.5V3.2h3v1.3M4.5 4.5l.6 8.3h5.8l.6-8.3M7 7v3.6M9 7v3.6"/>`)
	iconRename       = lineIcon("rename", `<path d="M9.8 3.4l2.8 2.8-6.8 6.8H3v-2.8z"/>`)
	iconFolder       = lineIcon("folder", `<path d="M2.5 5c0-.8.6-1.5 1.4-1.5h2.7l1.3 1.4h4.2c.8 0 1.4.6 1.4 1.4v4.9c0 .8-.6 1.3-1.4 1.3H3.9c-.8 0-1.4-.5-1.4-1.3z"/>`)
	iconSend         = lineIcon("send", `<path d="M8 13.2V2.9M3.5 7.4 8 2.9l4.5 4.5" stroke-width="2"/>`)
	iconStop         = fyne.NewStaticResource("1loop-stop.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="4.5" y="4.5" width="7" height="7" rx="1.4" fill="currentColor"/></svg>`))
	iconShield       = lineIcon("shield", `<path d="M8 2.2l4.6 1.8v3.5c0 3-2 5.1-4.6 6.3-2.6-1.2-4.6-3.3-4.6-6.3V4z"/>`)
	iconBolt         = lineIcon("bolt", `<path d="M8.9 1.8 3.7 9h4.1l-.7 5.2L12.3 7H8.2z"/>`)
	iconShieldCheck  = lineIcon("shield-check", `<path d="M8 2.2l4.6 1.8v3.5c0 3-2 5.1-4.6 6.3-2.6-1.2-4.6-3.3-4.6-6.3V4z"/><path d="M5.9 7.8 7.4 9.3l2.8-3"/>`)
	iconWindow       = lineIcon("window", `<rect x="4.5" y="2.5" width="9" height="8" rx="1.5"/><path d="M4.5 5h9M2.5 6v6a1.5 1.5 0 0 0 1.5 1.5h6"/>`)
	iconPanel        = lineIcon("panel", `<rect x="2.5" y="3" width="11" height="10" rx="2"/><path d="M9.5 3v10"/>`)
	iconTerminal     = lineIcon("terminal", `<path d="M3.5 4.5 6.5 7.5 3.5 10.5M8 11.5h4.5"/>`)
	iconPicture      = lineIcon("picture", `<rect x="2.5" y="3" width="11" height="10" rx="1.6"/><circle cx="6" cy="6.4" r="1.1"/><path d="m2.8 11.6 3.4-3.3 2.4 2.3 1.8-1.7 2.8 2.7"/>`)
	iconDocument     = lineIcon("document", `<path d="M4 2.8h5l3 3v7.4H4z"/><path d="M9 2.8v3h3M6 8.6h4M6 10.9h4"/>`)
	iconPencil       = lineIcon("pencil", `<path d="M3.2 12.8l.7-3 6.6-6.6 2.3 2.3-6.6 6.6zM9.2 4.5l2.3 2.3"/>`)
	iconArrowTurn    = lineIcon("arrow-turn", `<path d="M4 3.5v3.7c0 1.1.9 2 2 2h6M9.6 6.8 12 9.2l-2.4 2.4"/>`)
	iconDot          = lineIcon("dot", `<circle cx="8" cy="8" r="3.2" fill="currentColor" stroke="none"/>`)
	iconBookmark     = lineIcon("bookmark", `<path d="M4.5 2.5h7v11L8 10.8l-3.5 2.7z"/>`)
	iconCompact      = lineIcon("compact", `<path d="M8 2.5v4M5.8 4.6 8 6.6l2.2-2M8 13.5v-4M5.8 11.4 8 9.4l2.2 2M3 8h10"/>`)
	iconWarning      = lineIcon("warning", `<path d="M8 2.6 14 13H2z"/><path d="M8 6.6v3M8 11.3h.01" stroke-width="1.6"/>`)
	iconTaskEnded    = lineIcon("task-ended", `<rect x="2.5" y="3" width="11" height="10" rx="2"/><path d="M5 6.3 6.8 8 5 9.7M8.4 10h2.6"/>`)
)

// tinted recolours an icon to an exact colour: line icons by substitution,
// theme icons through a private theme colour name.
var (
	tintCache  = map[color.NRGBA]fyne.ThemeColorName{}
	tintColors = map[fyne.ThemeColorName]color.NRGBA{}
	lineCache  = map[string]fyne.Resource{}
)

func tinted(icon fyne.Resource, c color.NRGBA) fyne.Resource {
	if strings.HasPrefix(icon.Name(), "space-") && strings.HasSuffix(icon.Name(), ".png") { // the space menu's logos (spaceIcon), in their own colours: as they are
		return icon
	}
	if strings.HasPrefix(icon.Name(), "1loop-") {
		hex := fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
		key := icon.Name() + hex
		if res, ok := lineCache[key]; ok {
			return res
		}
		body := strings.ReplaceAll(string(icon.Content()), "currentColor", hex)
		res := fyne.NewStaticResource(key+".svg", []byte(body))
		lineCache[key] = res
		tintedFrom[res] = struct {
			icon fyne.Resource
			ink  color.NRGBA
		}{icon, c}
		return res
	}
	name, ok := tintCache[c]
	if !ok {
		name = fyne.ThemeColorName(fmt.Sprintf("1loop-tint-%d", len(tintCache)))
		tintCache[c] = name
		tintColors[name] = c
	}
	return theme.NewColoredResource(icon, name)
}

// ---------------------------------------------------------------------------
// tapRow: the one interactive element used for navigation, chips and buttons.

type rowStyle int

const (
	styleNav     rowStyle = iota // sidebar entry, flat until hovered
	styleChip                    // muted inline control, brightens on hover
	styleOutline                 // pill outlined like the DA demo buttons
	stylePrimary                 // amber call to action
	styleIcon                    // round icon-only control
	styleMenu                    // item inside a dropdown menu
	styleField                   // select box shaped like an input
	styleWindow                  // title bar window control
	styleModel                   // rows in the three-column model selector
)

type tapRow struct {
	widget.BaseWidget
	text      string
	detail    string  // optional second line (menu items)
	endInset  float32 // space reserved for an overlaid row action
	trailing  string
	icon      fyne.Resource
	style     rowStyle
	onTap     func()
	onDrag    func(*fyne.DragEvent) // a sidebar row dragged among its siblings, or to the panes (sidebar_drag.go)
	onDrop    func()
	selected  bool
	disabled  bool
	accent    bool
	center    bool
	iconAfter bool
	size      float32
	fill      color.NRGBA
	ink       color.NRGBA
	hoverFill color.NRGBA
	danger    bool          // destructive action: red ink or red fill
	surface   bool          // opaque themed surface when floating (styleWindow)
	onHover   func(bool)    // optional: reports pointer enter and leave
	onMenu    func()        // optional: right click opens a context menu
	onMiddle  func()        // optional: a middle click (a chat: in a new window)
	iconPx    float32       // optional icon size (styleIcon), 0 = style default
	padPx     float32       // optional padding around the icon (styleIcon, styleWindow), 0 = style default
	badge     fyne.Resource // optional mark on the far edge (styleMenu: the active choice)
	onBadge   func()        // optional: a click on the badge does this instead
	mark      fyne.Resource // optional small icon right after the text (a project's target, #359)
	markText  string        // optional short muted text after the mark (a chat's count of subchats, #426)
	truncate  bool          // fills its column: truncates instead of forcing it wider
	tips      *tipLayer     // optional: shows the whole text while hovered, when it is cut short
	clipped   bool          // the text was cut short at the last layout
	covered   bool          // its ⋯ is shown over the trailing text (withMore)
	hover     float32
	alpha     float32 // whole-row opacity, used by menu fades
	pill      bool    // selected, with the fill drawn by its list (glideLayout), which slides it from row to row
	anim      *fyne.Animation
	press     float32         // a click's flash of light, fading from 1
	pressAnim *fyne.Animation // its fade
	sink      float32         // how far the row is pressed in, while the button is down
	sinkAnim  *fyne.Animation
	pop       float32 // how much bigger a springing icon is drawn (iconSprings)
	popAnim   *fyne.Animation
}

func newRow(text string, icon fyne.Resource, style rowStyle, onTap func()) *tapRow {
	row := &tapRow{text: text, icon: icon, style: style, onTap: onTap, size: 14, alpha: 1}
	switch style {
	case styleOutline, stylePrimary:
		row.center = true
	case styleChip:
		row.size = 13
	case styleField, styleMenu:
		row.iconAfter = true
	}
	row.ExtendBaseWidget(row)
	return row
}

func newIconButton(icon fyne.Resource, fill, ink color.NRGBA, onTap func()) *tapRow {
	row := newRow("", icon, styleIcon, onTap)
	row.fill, row.ink = fill, ink
	return row
}

func (row *tapRow) SetText(text string)       { row.text = text; row.Refresh() }
func (row *tapRow) SetTrailing(text string)   { row.trailing = text; row.Refresh() }
func (row *tapRow) SetSelected(selected bool) { row.selected = selected; row.Refresh() }
func (row *tapRow) Disable()                  { row.disabled = true; row.setHover(0, false); row.Refresh() }
func (row *tapRow) Enable()                   { row.disabled = false; row.Refresh() }

func (row *tapRow) Tapped(e *fyne.PointEvent) {
	if row.onBadge != nil && e != nil && e.Position.X >= row.Size().Width-38 { // the badge and the room around it
		row.onBadge()
		return
	}
	if row.tips != nil {
		row.tips.hide() // the sidebar is drawn again: the row may be gone before the pointer leaves it
	}
	if !row.disabled && row.onTap != nil {
		row.flash()
		row.onTap()
	}
}

// flash lights the row up as it is clicked and lets the light fade: the
// click is seen even when what it opens takes a moment.
func (row *tapRow) flash() {
	if row.pressAnim != nil {
		row.pressAnim.Stop()
	}
	row.pressAnim = motion(200*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		row.press = 1 - p
		row.Refresh()
	})
}

// Rows are mouse targets of their own, so a title bar behind them never
// mistakes a click on a control for the start of a window move. While the
// button is down the row sinks a little; the click itself acts on release,
// as before, so nothing waits for the motion.
func (row *tapRow) MouseDown(e *desktop.MouseEvent) {
	if e.Button == desktop.MouseButtonTertiary && !row.disabled && row.onMiddle != nil {
		row.onMiddle()
		return
	}
	if e.Button == desktop.MouseButtonPrimary && !row.disabled && row.onTap != nil {
		row.setSink(1)
	}
}
func (row *tapRow) MouseUp(*desktop.MouseEvent) { row.setSink(0) }

// Dragged and DragEnd pass a drag on to onDrag and onDrop, when a row has them.
func (row *tapRow) Dragged(e *fyne.DragEvent) {
	if row.onDrag != nil {
		row.onDrag(e)
	}
}

func (row *tapRow) DragEnd() {
	if row.onDrop != nil {
		row.onDrop()
	}
}

// setSink presses the row in (1) or lets it back out (0): in quickly, out
// a little slower, like a key.
func (row *tapRow) setSink(to float32) {
	if row.sink == to {
		return
	}
	stopMotion(&row.sinkAnim)
	from, length := row.sink, 160*time.Millisecond
	if to > from {
		length = 90 * time.Millisecond
	}
	row.sinkAnim = motion(length, fyne.AnimationEaseOut, func(p float32) {
		row.sink = from + (to-from)*p
		row.Refresh()
	})
}

func (row *tapRow) Cursor() desktop.Cursor {
	if row.disabled || row.onTap == nil {
		return desktop.DefaultCursor
	}
	return desktop.PointerCursor
}

func (row *tapRow) MouseIn(*desktop.MouseEvent) {
	if !row.disabled && row.onTap != nil {
		row.setHover(1, true)
		row.spring(true)
	}
	if row.onHover != nil {
		row.onHover(true)
	}
	if row.tips != nil && row.clipped {
		row.tips.show(row, row.text)
	}
}

func (row *tapRow) MouseMoved(*desktop.MouseEvent) {}
func (row *tapRow) MouseOut() {
	row.setHover(0, true)
	row.setSink(0)
	row.spring(false)
	if row.onHover != nil {
		row.onHover(false)
	}
	if row.tips != nil {
		row.tips.hide()
	}
}

func (row *tapRow) TappedSecondary(*fyne.PointEvent) {
	if !row.disabled && row.onMenu != nil {
		row.onMenu()
	}
}

// setHover eases the hover factor so colours fade like CSS transitions.
func (row *tapRow) setHover(target float32, animate bool) {
	if row.anim != nil {
		row.anim.Stop()
		row.anim = nil
	}
	if !animate {
		row.hover = target
		return
	}
	from := row.hover
	row.anim = motion(130*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		row.hover = from + (target-from)*p
		row.Refresh()
	})
}

func (row *tapRow) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(color.Transparent)
	label := canvas.NewText(row.text, colText)
	label.TextSize = row.size
	trailing := canvas.NewText("", colFaint)
	trailing.TextSize = row.size - 1
	icon := canvas.NewImageFromResource(nil)
	icon.FillMode = canvas.ImageFillContain
	detail := canvas.NewText("", colMuted)
	detail.TextSize = 12
	badge := canvas.NewImageFromResource(nil)
	badge.FillMode = canvas.ImageFillContain
	mark := canvas.NewImageFromResource(nil)
	mark.FillMode = canvas.ImageFillContain
	markText := canvas.NewText("", colMuted)
	markText.TextSize = 12
	renderer := &tapRowRenderer{row: row, bg: bg, label: label, trailing: trailing, icon: icon, detail: detail, badge: badge, mark: mark, markText: markText}
	renderer.Refresh()
	return renderer
}

type tapRowRenderer struct {
	row      *tapRow
	bg       *canvas.Rectangle
	label    *canvas.Text
	trailing *canvas.Text
	detail   *canvas.Text
	icon     *canvas.Image
	badge    *canvas.Image
	mark     *canvas.Image
	tint     color.NRGBA
	source   fyne.Resource
	marked   fyne.Resource
	markedBy fyne.Resource // the mark's resource, as tinted
	markTint color.NRGBA
	markText *canvas.Text // row.markText

	objects []fyne.CanvasObject // Objects, kept while the row has the same parts
	parts   [3]bool             // icon, badge, mark: what objects was made with
}

// The mark after a row's text: its size, the gap before it, and the room
// it leaves the text at least; with less, it steps aside for the text.
const (
	rowMarkSize    = 13
	rowMarkGap     = 6
	rowMarkMinText = 32
	rowMarkTextGap = 3 // between the mark and its text
)

// markWidth is the room the mark and its text take after the row's text.
func (renderer *tapRowRenderer) markWidth() float32 {
	width := float32(rowMarkGap + rowMarkSize)
	if renderer.row.markText != "" {
		width += rowMarkTextGap + textSize(renderer.row.markText, 12, fyne.TextStyle{}).Width
	}
	return width
}

func (renderer *tapRowRenderer) metrics() (padX, padY, iconSize, gap float32) {
	switch renderer.row.style {
	case styleNav:
		return 10, 7, 18, 10
	case styleChip:
		return 7, 4, 16, 7
	case styleIcon:
		icon, pad := float32(18), float32(7)
		if renderer.row.iconPx > 0 {
			icon = renderer.row.iconPx
		}
		if renderer.row.padPx > 0 {
			pad = renderer.row.padPx
		}
		return pad, pad, icon, 0
	case styleMenu:
		return 10, 8, 18, 11
	case styleModel:
		return 9, 7, 26, 10
	case styleField:
		return 10, 7, 16, 8
	case styleWindow:
		if pad := renderer.row.padPx; pad > 0 {
			return pad, pad, 18, 0
		}
		return 8, 6, 18, 0
	}
	return 16, 7, 16, 8
}

func (renderer *tapRowRenderer) MinSize() fyne.Size {
	padX, padY, iconSize, gap := renderer.metrics()
	textHeight := textSize("Ag", renderer.row.size, fyne.TextStyle{}).Height
	if renderer.row.style == styleIcon || renderer.row.style == styleWindow {
		return fyne.NewSize(iconSize+2*padX, iconSize+2*padY)
	}
	height := fyne.Max(textHeight, iconSize) + 2*padY
	if renderer.row.detail != "" {
		height += textSize("Ag", 12, fyne.TextStyle{}).Height + 1
	}
	width := 2 * padX
	if renderer.row.icon != nil {
		width += iconSize
		if renderer.row.text != "" {
			width += gap
		}
	}
	if renderer.row.style == styleNav || renderer.row.style == styleField || renderer.row.truncate {
		// Rows that fill a column truncate instead of forcing it wider.
		return fyne.NewSize(width+40, height)
	}
	width += fyne.Max(textSize(renderer.row.text, renderer.row.size, fyne.TextStyle{}).Width,
		textSize(renderer.row.detail, 12, fyne.TextStyle{}).Width) + 2
	if renderer.row.mark != nil {
		width += renderer.markWidth()
	}
	if renderer.row.trailing != "" {
		width += gap + textSize(renderer.row.trailing, renderer.row.size-1, fyne.TextStyle{}).Width
	}
	if renderer.row.badge != nil {
		width += gap + iconSize
	}
	return fyne.NewSize(width, height)
}

func (renderer *tapRowRenderer) Layout(size fyne.Size) {
	padX, _, iconSize, gap := renderer.metrics()
	// Pressed, the shape shrinks into itself by up to 2 points a side; the
	// text and icon keep their place and their textures.
	inset := renderer.row.sink * fyne.Min(2, fyne.Min(size.Width, size.Height)*0.06)
	renderer.bg.Resize(size.SubtractWidthHeight(2*inset, 2*inset))
	renderer.bg.Move(fyne.NewPos(inset, inset))
	defer renderer.nudgeIcon()
	switch renderer.row.style {
	case styleOutline, styleIcon:
		renderer.bg.CornerRadius = rounded(size.Height/2 - inset)
	case styleWindow:
		renderer.bg.CornerRadius = rounded(6)
	case stylePrimary, styleField:
		renderer.bg.CornerRadius = rounded(8)
	case styleModel:
		renderer.bg.CornerRadius = rounded(9)
	default:
		renderer.bg.CornerRadius = rounded(6)
	}
	if renderer.row.style == styleIcon || renderer.row.style == styleWindow {
		renderer.icon.Resize(fyne.NewSquareSize(iconSize))
		renderer.icon.Move(fyne.NewPos((size.Width-iconSize)/2, (size.Height-iconSize)/2))
		return
	}
	trailingWidth := float32(0)
	if renderer.row.badge != nil {
		badgeSize := iconSize
		if renderer.row.onBadge != nil {
			badgeSize = 14
		}
		renderer.badge.Resize(fyne.NewSquareSize(badgeSize))
		renderer.badge.Move(fyne.NewPos(size.Width-padX-(iconSize+badgeSize)/2-renderer.row.endInset, (size.Height-badgeSize)/2))
		trailingWidth = iconSize + gap
	}
	iconRoom := float32(0)
	if renderer.row.icon != nil {
		iconRoom = iconSize
		if renderer.row.text != "" {
			iconRoom += gap
		}
	}
	renderer.trailing.Text = ""
	if renderer.row.trailing != "" {
		// The label comes first: the trailing text (a project's branch) gets
		// what the whole label leaves, cut short, and goes when too little is
		// left for a few letters of it. Never drawn over the label.
		trailingSize := renderer.row.size - 1
		left := size.Width - 2*padX - iconRoom - trailingWidth - renderer.row.endInset - gap -
			textSize(renderer.row.text, renderer.row.size, fyne.TextStyle{}).Width
		if renderer.row.mark != nil {
			left -= renderer.markWidth()
		}
		if left >= textSize("ab…", trailingSize, fyne.TextStyle{}).Width {
			renderer.trailing.Text = fitText(renderer.row.trailing, trailingSize, fyne.TextStyle{}, left)
			width := renderer.trailing.MinSize().Width
			renderer.trailing.Move(fyne.NewPos(size.Width-padX-trailingWidth-width, (size.Height-renderer.trailing.MinSize().Height)/2))
			trailingWidth += width + gap
		}
	}
	room := size.Width - 2*padX - iconRoom - trailingWidth - renderer.row.endInset
	marked := renderer.row.mark != nil && room >= renderer.markWidth()+rowMarkMinText
	if marked {
		room -= renderer.markWidth()
	}
	renderer.label.Text = fitText(renderer.row.text, renderer.row.size, fyne.TextStyle{}, max(room, 1))
	renderer.row.clipped = renderer.label.Text != renderer.row.text
	textWidth := renderer.label.MinSize().Width
	textY := (size.Height - renderer.label.MinSize().Height) / 2
	if renderer.row.detail != "" {
		detailHeight := renderer.detail.MinSize().Height + 1
		textY = (size.Height - renderer.label.MinSize().Height - detailHeight) / 2
		renderer.detail.Text = fitText(renderer.row.detail, 12, fyne.TextStyle{}, room)
	}
	iconY := (size.Height - iconSize) / 2
	x := padX
	if renderer.row.center {
		x = (size.Width - iconRoom - textWidth) / 2
	}
	if renderer.row.icon != nil {
		renderer.icon.Resize(fyne.NewSquareSize(iconSize))
		switch {
		case !renderer.row.iconAfter:
			renderer.icon.Move(fyne.NewPos(x, iconY))
			x += iconRoom
		case renderer.row.style == styleField || renderer.row.style == styleMenu:
			renderer.icon.Move(fyne.NewPos(size.Width-padX-iconSize, iconY)) // chevron and check sit on the far edge
		default:
			renderer.icon.Move(fyne.NewPos(x+textWidth+gap, iconY))
		}
	}
	renderer.label.Move(fyne.NewPos(x, textY))
	if marked {
		renderer.mark.Resize(fyne.NewSquareSize(rowMarkSize))
		renderer.mark.Move(fyne.NewPos(x+textWidth+rowMarkGap, textY+(renderer.label.MinSize().Height-rowMarkSize)/2))
		renderer.mark.Show()
		renderer.markText.Text = renderer.row.markText
		renderer.markText.Move(fyne.NewPos(x+textWidth+rowMarkGap+rowMarkSize+rowMarkTextGap, textY+(renderer.label.MinSize().Height-renderer.markText.MinSize().Height)/2))
		renderer.markText.Hidden = renderer.row.markText == ""
	} else {
		renderer.mark.Hide()
		renderer.markText.Hide()
	}
	// The second line starts under the label, past any leading icon.
	renderer.detail.Move(fyne.NewPos(x, textY+renderer.label.MinSize().Height+1))
}

// iconNudges are the icons that lean the way they point while hovered.
var iconNudges = map[fyne.Resource]fyne.Position{
	iconChevron:      {X: 0, Y: 1.5},
	iconChevronUp:    {X: 0, Y: -1.5},
	iconChevronLeft:  {X: -1.5, Y: 0},
	iconChevronRight: {X: 1.5, Y: 0},
	iconArrowTurn:    {X: 1.5, Y: 0},
}

// nudgeIcon moves a pointing icon a little its way as the row is hovered,
// and grows a springing one about its centre.
func (renderer *tapRowRenderer) nudgeIcon() {
	row := renderer.row
	if nudge, ok := iconNudges[row.icon]; ok && row.hover > 0 && !row.disabled {
		renderer.icon.Move(renderer.icon.Position().AddXY(nudge.X*row.hover, nudge.Y*row.hover))
	}
	if row.pop != 0 {
		size := renderer.icon.Size()
		grow := size.Width * row.pop
		renderer.icon.Resize(size.AddWidthHeight(grow, grow))
		renderer.icon.Move(renderer.icon.Position().SubtractXY(grow/2, grow/2))
	}
}

// iconSprings are the icons that spring on hover, by how much bigger they
// settle.
var iconSprings = map[fyne.Resource]float32{iconPlus: 0.14}

// springCurve rises past 1, dips just under it and settles on it at the
// end: a damped spring (e^-5t, two and a half half-waves, so exactly 1 at t=1).
func springCurve(t float32) float32 {
	return 1 - float32(math.Exp(float64(-5*t))*math.Cos(float64(2.5*math.Pi*t)))
}

// spring pops a springing icon as the pointer comes in and lets it back
// down as the pointer goes.
func (row *tapRow) spring(in bool) {
	amount, ok := iconSprings[row.icon]
	if !ok {
		return
	}
	stopMotion(&row.popAnim)
	if in && !row.disabled {
		row.popAnim = motion(200*time.Millisecond, fyne.AnimationLinear, func(p float32) {
			row.pop = amount * springCurve(p)
			row.Refresh()
		})
		return
	}
	if row.pop == 0 {
		return
	}
	from := row.pop
	row.popAnim = motion(130*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		row.pop = from * (1 - p)
		row.Refresh()
	})
}

func (renderer *tapRowRenderer) colorsAt(h float32) (fill, stroke, ink color.NRGBA) {
	row := renderer.row
	clear := color.NRGBA{}
	switch row.style {
	case styleNav:
		fill = mix(clear, colHover, h)
		if row.selected {
			fill = mix(colSelected, overlay(0x18), h)
			if row.pill { // over the list's own fill: only the hover's light
				fill = mix(clear, overlay(0x0c), h)
			}
		}
		ink = colText
		switch {
		case row.selected:
		case row.ink != (color.NRGBA{}): // an ink of its own, muted or faint: brightens on hover
			ink = mix(row.ink, colText, h)
		case row.accent:
			ink = mix(colTextSoft, colText, h)
		}
	case styleChip:
		fill = mix(clear, colHover, h)
		ink = mix(colMuted, colText, h)
		if row.selected {
			ink = colText
		}
		if row.accent {
			ink = colAmber
		}
		if row.danger {
			ink = colDanger
		}
	case styleOutline:
		stroke = mix(colBorder, colBorderHot, h)
		ink = mix(colMuted, colText, h)
	case stylePrimary:
		fill = mix(colAmber, colAmberHot, h)
		ink = colInk
		if row.danger {
			fill = mix(colClose, colCloseHot, h)
			ink = palette.Dark.Text // light on red in either theme
		}
	case styleIcon:
		hot := mix(row.fill, colText, 0.22)
		if row.fill.A < 0xff { // a translucent wash only deepens
			hot = row.fill
			hot.A = uint8(fyne.Min(255, float32(row.fill.A)*2+10))
		}
		fill = mix(row.fill, hot, h)
		if row.fill.A == 0 {
			fill = mix(clear, colHover, h)
		}
		// Controls without an ink of their own brighten on hover like the
		// chips beside them; the others keep their fixed ink.
		ink = row.ink
		if row.ink == (color.NRGBA{}) {
			ink = mix(colMuted, colText, h)
		}
	case styleMenu:
		base := clear
		if row.selected {
			base = overlay(0x09)
		}
		fill = mix(base, colMenuHover, h)
		ink = colText
		if row.danger {
			ink = colDanger
		}
	case styleModel:
		fill = mix(clear, colRaised, h)
		ink = mix(colMuted, colText, h)
		if row.selected {
			ink = colText
		}
	case styleField:
		fill = colField
		stroke = mix(colBorder, colBorderHover, h)
		if row.selected { // open: focus ring like a web select
			stroke = colRing
		}
		ink = colText
	case styleWindow:
		target := colHover
		if row.hoverFill.A != 0 {
			target = row.hoverFill
		}
		if row.surface && !row.selected {
			fill = mix(colSurface, target, h)
			stroke = mix(colBorderSoft, colBorder, h)
		} else {
			fill = mix(clear, target, h)
		}
		ink = mix(colMuted, colText, h)
	}
	if row.disabled {
		ink = colFaint
		if row.style == styleModel {
			fill = clear
		}
		if row.style == stylePrimary || row.style == styleIcon && row.fill.A != 0 {
			fill = colRaised
		}
	}
	return
}

func quantize(v, steps float32) float32 { return float32(int(v*steps+0.5)) / steps }

// Refresh animates shapes continuously but moves text and icon colours in a
// few steps: Fyne caches one text texture per colour, so a smooth colour
// tween would rasterise new glyph textures on every frame.
func (renderer *tapRowRenderer) Refresh() {
	row := renderer.row
	fill, stroke, _ := renderer.colorsAt(row.hover)
	_, _, ink := renderer.colorsAt(quantize(row.hover, 4))
	shape := func(c color.NRGBA) color.NRGBA { c.A = uint8(float32(c.A) * row.alpha); return c }
	textAlpha := quantize(row.alpha, 5)
	text := func(c color.NRGBA) color.NRGBA { c.A = uint8(float32(c.A) * textAlpha); return c }
	if row.press > 0 { // a click's light over the fill: shapes only, the text keeps its texture
		light := overlay(0x1c)
		if fill.A > 0x80 {
			light = mix(fill, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: fill.A}, 0.18)
		}
		fill = mix(fill, light, row.press)
	}
	renderer.bg.FillColor = shape(fill)
	renderer.bg.StrokeColor = shape(stroke)
	renderer.bg.StrokeWidth = 0
	if stroke.A != 0 {
		renderer.bg.StrokeWidth = 1
	}
	renderer.label.TextSize = row.size
	renderer.trailing.TextSize = row.size - 1
	trailingInk := text(colFaint)
	if row.endInset > 0 { // the row's ⋯ takes its place while hovered
		trailingInk.A = uint8(float32(trailingInk.A) * (1 - row.hover))
		if row.covered { // the pointer is on the ⋯ itself, so off the row
			trailingInk.A = 0
		}
	}
	renderer.trailing.Color = trailingInk
	renderer.detail.Text = row.detail
	renderer.detail.Color = text(colMuted)
	if row.style == styleModel {
		renderer.detail.Color = text(colFaint)
	}
	renderer.label.Color = text(ink)
	iconInk := ink
	if row.style == styleField || row.style == styleChip && !row.accent && row.iconAfter {
		iconInk = colMuted
	}
	if row.icon != nil && (renderer.source != row.icon || renderer.tint != iconInk) {
		renderer.source, renderer.tint = row.icon, iconInk
		renderer.icon.Resource = tinted(row.icon, iconInk)
		renderer.icon.Refresh()
	}
	if row.badge != nil && renderer.marked != row.badge {
		renderer.marked = row.badge
		mark := colAmber
		if row.onBadge != nil { // a button rather than a mark
			mark = colMuted
		}
		renderer.badge.Resource = tinted(row.badge, mark)
		renderer.badge.Refresh()
	}
	if row.mark != nil && (renderer.markedBy != row.mark || renderer.markTint != colMuted) {
		renderer.markedBy, renderer.markTint = row.mark, colMuted
		renderer.mark.Resource = tinted(row.mark, colMuted)
		renderer.mark.Refresh()
	}
	// Translucency is read at draw time; refreshing the image would only
	// throw its texture away.
	iconAlpha := row.alpha
	if row.disabled && row.style == styleModel {
		iconAlpha *= 0.4
	}
	renderer.icon.Translucency = float64(1 - iconAlpha)
	renderer.badge.Translucency = renderer.icon.Translucency
	renderer.mark.Translucency = renderer.icon.Translucency
	renderer.markText.Color = text(colMuted)
	renderer.Layout(row.Size())
	renderer.bg.Refresh()
	renderer.label.Refresh()
	renderer.trailing.Refresh()
	renderer.detail.Refresh()
	renderer.markText.Refresh()
}

// Objects are made again only when the row gains or loses a part: Fyne
// asks for them at every walk of the window, several times a frame (#474).
func (renderer *tapRowRenderer) Objects() []fyne.CanvasObject {
	parts := [3]bool{renderer.row.icon != nil, renderer.row.badge != nil, renderer.row.mark != nil}
	if renderer.objects != nil && parts == renderer.parts {
		return renderer.objects
	}
	objects := []fyne.CanvasObject{renderer.bg, renderer.label, renderer.trailing, renderer.detail}
	if parts[0] {
		objects = append(objects, renderer.icon)
	}
	if parts[1] {
		objects = append(objects, renderer.badge)
	}
	if parts[2] {
		objects = append(objects, renderer.mark, renderer.markText)
	}
	renderer.objects, renderer.parts = objects, parts
	return objects
}

func (renderer *tapRowRenderer) Destroy() {}

// Soft drop shadows and glows: soft_shadow.go.

// ---------------------------------------------------------------------------
// sheet: native overlay used for dialogs and menus. Menus behave like a web
// popover: the whole surface fades and slides in, fades out on close, and
// can be driven from the keyboard.

type sheet struct {
	widget.BaseWidget
	content    fyne.CanvasObject
	width      float32
	anchor     fyne.CanvasObject
	anchorAt   fyne.Position // anchor geometry captured when the menu opens:
	anchorSz   fyne.Size     // the trigger may move or hide while it is open
	openSize   fyne.Size     // the window's size the anchor and glass were taken at
	menu       bool
	alignLeft  bool
	columns    bool // the model selector uses the HTML demo's surface and radius
	onDismiss  func()
	onClosed   func()
	afterClose func()                    // runs once the sheet is gone (menu actions)
	onKey      func(*fyne.KeyEvent) bool // optional: content-specific keys, true when handled
	onRune     func(rune)                // optional: typed characters (the questions' number keys)
	canvas     fyne.Canvas
	progress   float32
	anim       *fyne.Animation
	dim        *canvas.Rectangle
	panel      *canvas.Rectangle
	shadow     *shadow
	glass      *image.NRGBA    // the window blurred as the sheet opened (glass.go), nil without
	backdrop   *canvas.Image   // a dialog's: the whole frosted window behind it
	frost      *canvas.Image   // a menu's: the frosted part of the window under its panel
	frostAt    rect            // the panel rectangle frost was cut for
	chrome     *fyne.Container // a dialog's: the window's buttons and a drag area, over the frosted title bar (titleChrome)
	chromeAt   rect            // where the title bar's buttons are
	chromeTop  float32         // the title bar's height
	live       *canvas.Blur    // a theme's blur instead ([blur] menus, dialogs: theme_blur.go)
	liveTint   color.NRGBA     // the panel's colour over it
	solid      bool            // an opaque panel, no glass: over busy text, the blur reads as a smudge
	open       bool
	closing    bool
	items      []*tapRow
	active     int
}

func newSheet(canvas fyne.Canvas, content fyne.CanvasObject, width float32) *sheet {
	dialog := &sheet{canvas: canvas, content: content, width: width, active: -1, live: canvasBlur()}
	dialog.ExtendBaseWidget(dialog)
	return dialog
}

func (dialog *sheet) animate(from, to float32, duration time.Duration, curve fyne.AnimationCurve, done func()) {
	if dialog.anim != nil {
		dialog.anim.Stop()
	}
	dialog.anim = motion(duration, curve, func(p float32) {
		dialog.progress = from + (to-from)*p
		dialog.Refresh()
		if p >= 1 && done != nil {
			done()
		}
	})
}

func (dialog *sheet) Show() {
	if dialog.open {
		return
	}
	dialog.open, dialog.closing = true, false
	dialog.progress = 0
	if dialog.anchor != nil {
		dialog.anchorAt = fyne.CurrentApp().Driver().AbsolutePositionForObject(dialog.anchor)
		dialog.anchorSz = dialog.anchor.Size()
	}
	dialog.Resize(dialog.canvas.Size())
	dialog.openSize = dialog.canvas.Size()
	dialog.chrome = dialog.titleChrome()
	dialog.syncLive()
	if !dialog.live.Visible() && !dialog.solid {
		dialog.glass, _ = frostedBackdrop(dialog.canvas) // before the sheet is drawn: what it covers
	}
	dialog.frostAt = rect{}
	dialog.canvas.Overlays().Add(dialog)
	dialog.Refresh()
	duration := 180 * time.Millisecond
	if dialog.menu {
		duration = 200 * time.Millisecond // long enough for the rows to cascade in
	}
	// Start on the next loop turn: the first frame of a new overlay builds its
	// textures, and timing that frame would swallow the start of the motion.
	go fyne.Do(func() {
		if dialog.open && !dialog.closing {
			dialog.animate(0, 1, duration, easeOutQuint, nil)
		}
	})
}

// easeOutQuint matches the snappy deceleration of web UI popovers.
func easeOutQuint(x float32) float32 {
	x = 1 - x
	return 1 - x*x*x*x*x
}

// Hide removes the sheet at once (dialogs whose content changes the view).
func (dialog *sheet) Hide() {
	if !dialog.open {
		return
	}
	dialog.open = false
	if dialog.anim != nil {
		dialog.anim.Stop()
	}
	// Fyne's OverlayStack.Remove also drops every overlay above the removed
	// one (a confirmation opened from a menu, say), so put those back.
	stack := dialog.canvas.Overlays()
	var above []fyne.CanvasObject
	found := false
	for _, object := range stack.List() {
		if found {
			above = append(above, object)
		}
		found = found || object == dialog
	}
	stack.Remove(dialog)
	dialog.glass = nil // the backdrop is only worth its memory while shown
	if dialog.backdrop != nil {
		dialog.backdrop.Image, dialog.frost.Image = nil, nil
	}
	for _, canvasObjectValue := range above {
		stack.Add(canvasObjectValue)
	}
	if dialog.onClosed != nil {
		dialog.onClosed()
	}
	if after := dialog.afterClose; after != nil {
		dialog.afterClose = nil
		after()
	}
}

// shown says the sheet is open and not on its way out.
func (dialog *sheet) shown() bool { return dialog.open && !dialog.closing }

// close fades the sheet out before removing it, like a web popover.
func (dialog *sheet) close() {
	if !dialog.open || dialog.closing {
		return
	}
	dialog.closing = true
	dialog.animate(dialog.progress, 0, 120*time.Millisecond, fyne.AnimationEaseIn, dialog.Hide)
}

// dismiss closes the sheet as a cancellation (outside tap, Escape or a
// dialog's ✕): it fades out, menu or dialog, since nothing waits on it.
func (dialog *sheet) dismiss() {
	dialog.close()
	if dialog.onDismiss != nil {
		dialog.onDismiss()
	}
}

// titleChrome is what a dialog keeps of the custom title bar, over the
// window it frosts whole: the window's own buttons, sharp in their place,
// and the bar's height to drag the window by. Nothing else of the bar
// answers (the logo's switch, the sidebar's button): the dialog is modal.
// A menu has none: a tap there dismisses it.
func (dialog *sheet) titleChrome() *fyne.Container {
	if dialog.menu {
		return nil
	}
	bar := titleBarOf(dialog.canvas)
	if bar == nil {
		return nil
	}
	at := fyne.CurrentApp().Driver().AbsolutePositionForObject(bar.controls)
	size := bar.controls.Size()
	dialog.chromeAt = rect{at, fyne.NewPos(size.Width, size.Height)}
	dialog.chromeTop = at.Y + size.Height + at.Y/2
	return container.NewWithoutLayout(newDragArea(bar.window), windowButtons(bar.window, bar.quit))
}

func (dialog *sheet) Tapped(e *fyne.PointEvent) {
	if dialog.menu && !dialog.panelRect().contains(e.Position) {
		dialog.dismiss()
	}
}

func (dialog *sheet) TappedSecondary(*fyne.PointEvent) {}

func (dialog *sheet) TypedKey(e *fyne.KeyEvent) {
	if dialog.onKey != nil && dialog.onKey(e) {
		return
	}
	switch e.Name {
	case fyne.KeyEscape:
		dialog.dismiss()
	case fyne.KeyDown, fyne.KeyUp:
		if len(dialog.items) == 0 {
			return
		}
		step := 1
		if e.Name == fyne.KeyUp {
			step = -1
		}
		dialog.highlight((dialog.active + step + len(dialog.items)) % len(dialog.items))
	case fyne.KeyReturn, fyne.KeyEnter, fyne.KeySpace:
		if dialog.active >= 0 && dialog.active < len(dialog.items) {
			dialog.items[dialog.active].Tapped(nil)
		}
	}
}

func (dialog *sheet) highlight(index int) {
	for i, item := range dialog.items {
		if i == index {
			item.setHover(1, true)
		} else if item.hover > 0 {
			item.setHover(0, true)
		}
	}
	dialog.active = index
}

// Sheets take keyboard focus so Escape and arrows reach them.
func (dialog *sheet) FocusGained() {}
func (dialog *sheet) FocusLost()   {}
func (dialog *sheet) TypedRune(r rune) {
	if dialog.onRune != nil {
		dialog.onRune(r)
	}
}

type rect struct{ pos, size fyne.Position }

func (rectangle rect) contains(position fyne.Position) bool {
	return position.X >= rectangle.pos.X && position.Y >= rectangle.pos.Y && position.X <= rectangle.pos.X+rectangle.size.X && position.Y <= rectangle.pos.Y+rectangle.size.Y
}

func (dialog *sheet) pad() float32 {
	if dialog.menu {
		return 5
	}
	return 20
}

func (dialog *sheet) panelRect() rect {
	size := dialog.Size()
	pad := dialog.pad()
	min := dialog.content.MinSize()
	width := dialog.width
	if width <= 0 {
		width = min.Width + 2*pad
	}
	width = fyne.Min(fyne.Max(width, min.Width+2*pad), size.Width-32)
	height := fyne.Min(min.Height+2*pad, size.Height-48)
	if dialog.menu && dialog.anchor != nil {
		shift := (1 - dialog.progress) * 6
		at, anchor := dialog.anchorAt, dialog.anchorSz
		x := at.X + anchor.Width - width
		if dialog.alignLeft {
			x = at.X
		}
		x = fyne.Max(8, fyne.Min(x, size.Width-width-8))
		y := at.Y + anchor.Height + 6 - shift
		if y+height > size.Height-8 {
			y = at.Y - height - 6 + shift
		}
		// Neither below nor above fits: it stays inside the window.
		y = fyne.Max(8, fyne.Min(y, size.Height-height-8))
		return rect{fyne.NewPos(x, y), fyne.NewPos(width, height)}
	}
	shift := (1 - dialog.progress) * 12
	return rect{fyne.NewPos((size.Width-width)/2, (size.Height-height)*0.42+shift), fyne.NewPos(width, height)}
}

func (dialog *sheet) CreateRenderer() fyne.WidgetRenderer {
	dialog.dim = canvas.NewRectangle(color.Transparent)
	dialog.panel = canvas.NewRectangle(colSurface)
	dialog.panel.StrokeWidth = 1
	dialog.shadow = newShadow(2.4)
	dialog.backdrop, dialog.frost = canvas.NewImageFromImage(nil), canvas.NewImageFromImage(nil)
	for _, glass := range []*canvas.Image{dialog.backdrop, dialog.frost} {
		glass.FillMode, glass.ScaleMode = canvas.ImageFillStretch, canvas.ImageScaleSmooth
		glass.Hide()
	}
	return &sheetRenderer{dialog}
}

// syncLive turns the theme's blur on or off as the sheet opens.
func (dialog *sheet) syncLive() {
	element, base, opacity := "dialogs", colSurface, float32(0xe0)/0xff
	if dialog.menu {
		element, base, opacity = "menus", colPopover, 0.5
		if dialog.columns {
			base = colSurface
		}
	}
	dialog.live.Radius = blurRadius(element)
	dialog.liveTint = blurTint(element, base, opacity)
	if dialog.live.Radius > 0 && !dialog.solid {
		dialog.live.Show()
	} else {
		dialog.live.Hide()
	}
}

type sheetRenderer struct{ dialog *sheet }

func (renderer *sheetRenderer) Layout(size fyne.Size) {
	sheet := renderer.dialog
	if sheet.open && size != sheet.openSize && size.Width > 0 {
		renderer.windowResized(size)
	}
	sheet.dim.Resize(size)
	if sheet.chrome != nil {
		drag, buttons := sheet.chrome.Objects[0], sheet.chrome.Objects[1]
		sheet.chrome.Resize(size)
		drag.Resize(fyne.NewSize(size.Width, sheet.chromeTop))
		buttons.Move(sheet.chromeAt.pos)
		buttons.Resize(fyne.NewSize(sheet.chromeAt.size.X, sheet.chromeAt.size.Y))
	}
	box := sheet.panelRect()
	var panelPos fyne.Position
	panelSize := fyne.NewSize(box.size.X, box.size.Y)
	if sheet.menu {
		// zoom-in-95 from the side facing the trigger, like web popovers
		k := 0.95 + 0.05*sheet.progress
		w, h := panelSize.Width*k, panelSize.Height*k
		originY := box.pos.Y
		if sheet.anchor != nil && box.pos.Y < sheet.anchorAt.Y {
			originY = box.pos.Y + panelSize.Height // menu above its trigger grows upward
		}
		panelPos = fyne.NewPos(box.pos.X+(panelSize.Width-w)/2, originY+(box.pos.Y-originY)*k)
		panelSize = fyne.NewSize(w, h)
	} else {
		// A dialog settles from slightly smaller, centred, as it rises.
		k := 0.965 + 0.035*sheet.progress
		w, h := panelSize.Width*k, panelSize.Height*k
		panelPos = fyne.NewPos(box.pos.X+(panelSize.Width-w)/2, box.pos.Y+(panelSize.Height-h)/2)
		panelSize = fyne.NewSize(w, h)
	}
	renderer.layoutGlass(size, box, panelPos, panelSize)
	if sheet.menu { // under the panel; behind a dialog, the whole window
		sheet.live.Move(panelPos)
		sheet.live.Resize(panelSize)
		sheet.live.CornerRadius = sheet.panel.CornerRadius
	} else {
		sheet.live.Move(fyne.Position{})
		sheet.live.Resize(size)
	}
	sheet.panel.Move(panelPos)
	sheet.panel.Resize(panelSize)
	sheet.shadow.layout(panelPos.AddXY(0, 2), panelSize, sheet.panel.CornerRadius)
	pad := sheet.pad()
	sheet.content.Move(box.pos.AddXY(pad, pad))
	sheet.content.Resize(fyne.NewSize(box.size.X-2*pad, box.size.Y-2*pad))
}

// windowResized follows the window's new size while the sheet is open: a
// menu goes back beside its trigger, wherever the new layout put it (one
// that is hidden meanwhile keeps the place it had), and the frosted copy of
// the window is taken again, since the old one no longer matches it.
func (renderer *sheetRenderer) windowResized(size fyne.Size) {
	sheet := renderer.dialog
	sheet.openSize = size
	// Fyne resizes the overlays before the window's content: the trigger
	// and what the glass shows have their new place on the next turn.
	go fyne.Do(func() {
		if !sheet.open || sheet.openSize != size {
			return
		}
		if sheet.anchor != nil && sheet.anchor.Visible() && sheet.anchor.Size().Width > 0 {
			sheet.anchorAt = fyne.CurrentApp().Driver().AbsolutePositionForObject(sheet.anchor)
			sheet.anchorSz = sheet.anchor.Size()
		}
		if sheet.chrome != nil { // the buttons follow the window's new width
			sheet.chrome = sheet.titleChrome()
		}
		if sheet.glass != nil && !sheet.live.Visible() {
			// The capture draws the whole window: the sheet steps out of it.
			sheet.BaseWidget.Hide()
			glass, _ := frostedBackdrop(sheet.canvas)
			sheet.BaseWidget.Show()
			sheet.glass, sheet.frostAt = glass, rect{}
		}
		renderer.Refresh()
	})
}

// layoutGlass places the frosted window: all of it behind a dialog, the
// part under the panel behind a menu (cut once for the panel's final place;
// while it zooms in, the cut is only stretched).
func (renderer *sheetRenderer) layoutGlass(size fyne.Size, box rect, panelPos fyne.Position, panelSize fyne.Size) {
	sheet := renderer.dialog
	if sheet.glass == nil || size.Width <= 0 {
		sheet.backdrop.Hide()
		sheet.frost.Hide()
		return
	}
	if !sheet.menu {
		if sheet.backdrop.Image != sheet.glass {
			sheet.backdrop.Image = sheet.glass
			sheet.backdrop.Refresh()
		}
		sheet.backdrop.Move(fyne.Position{})
		sheet.backdrop.Resize(size)
		sheet.backdrop.Show()
		return
	}
	if sheet.frostAt != box {
		sheet.frostAt = box
		scale := float32(sheet.glass.Rect.Dx()) / size.Width
		cut := image.Rect(int(box.pos.X*scale), int(box.pos.Y*scale), int((box.pos.X+box.size.X)*scale)+1, int((box.pos.Y+box.size.Y)*scale)+1)
		// A copy at the origin: Fyne draws a sub-image (its bounds elsewhere) as nothing.
		cut = cut.Intersect(sheet.glass.Rect)
		piece := image.NewNRGBA(image.Rect(0, 0, cut.Dx(), cut.Dy()))
		draw.Draw(piece, piece.Rect, sheet.glass, cut.Min, draw.Src)
		// Brighter than behind a dialog: what the menu covers shows through it.
		vibrancy(piece, 1.15, glassBrightness(1.45))
		sheet.frost.Image = piece
		sheet.frost.Refresh()
	}
	sheet.frost.Move(panelPos)
	sheet.frost.Resize(panelSize)
	sheet.frost.Show()
}

func (renderer *sheetRenderer) MinSize() fyne.Size { return fyne.NewSize(0, 0) }

func withAlpha(c color.NRGBA, o float32) color.NRGBA {
	c.A = uint8(float32(c.A) * o)
	return c
}

func (renderer *sheetRenderer) Refresh() {
	sheet := renderer.dialog
	o := sheet.progress
	if sheet.menu {
		// Menus fade as one surface: panel, shadow and every item.
		sheet.dim.FillColor = color.Transparent
		sheet.panel.FillColor = withAlpha(colPopover, o)
		sheet.panel.StrokeColor = withAlpha(colPopBorder, o)
		sheet.panel.CornerRadius = rounded(10)
		if sheet.columns {
			sheet.panel.FillColor = withAlpha(colSurface, o)
			sheet.panel.StrokeColor = withAlpha(colBorder, o)
			sheet.panel.CornerRadius = rounded(14)
		}
		if sheet.live.Visible() { // the theme's blur: its tint, fading in
			sheet.panel.FillColor = withAlpha(sheet.liveTint, o)
			sheet.panel.StrokeColor = withAlpha(glassEdge, o)
			sheet.panel.CornerRadius += 2
		} else if sheet.glass != nil { // frosted glass: the tint lets the blurred window through
			base := colPopover
			if sheet.columns {
				base = colSurface
			}
			sheet.panel.FillColor = glassTint(base, o)
			sheet.panel.StrokeColor = withAlpha(glassEdge, o) // glass catching the light
			sheet.panel.CornerRadius += 2
			sheet.frost.Translucency = float64(1 - o)
			sheet.frost.CornerRadius = sheet.panel.CornerRadius
		}
		sheet.shadow.setOpacity(o)
		// Items follow the surface, one after the other, so the panel leads
		// and the rows cascade in after it.
		for i, item := range sheet.items {
			itemAlpha := fyne.Min(1, fyne.Max(0, (o-0.2-0.07*float32(min(i, 6)))/0.5))
			if sheet.closing {
				itemAlpha = o // closing: everything fades together
			}
			if item.alpha != itemAlpha {
				item.alpha = itemAlpha
				item.Refresh()
			}
		}
	} else {
		sheet.dim.FillColor = color.NRGBA{A: uint8(dimAlpha(150) * o)}
		sheet.panel.FillColor = colSurface
		if sheet.glass != nil { // the frosted window, already darkened, fades in under a lighter dim
			sheet.dim.FillColor = color.NRGBA{A: uint8(dimAlpha(55) * o)}
			sheet.backdrop.Translucency = float64(1 - o)
			sheet.panel.FillColor = color.NRGBA{R: colSurface.R, G: colSurface.G, B: colSurface.B, A: 0xe0} // a pane of glass too
		}
		if sheet.live.Visible() {
			sheet.dim.FillColor = color.NRGBA{A: uint8(dimAlpha(55) * o)}
			sheet.panel.FillColor = sheet.liveTint
		}
		sheet.panel.StrokeColor = colBorder
		if sheet.glass != nil || sheet.live.Visible() {
			sheet.panel.StrokeColor = glassEdge
		}
		sheet.panel.CornerRadius = rounded(14)
		sheet.shadow.setOpacity(1)
	}
	// Moving the content is enough to repaint it: refreshing the whole dialog
	// tree on every animation frame is what made it heavy.
	renderer.Layout(sheet.Size())
	sheet.dim.Refresh()
	sheet.shadow.refresh()
	sheet.panel.Refresh()
	if sheet.glass != nil {
		canvas.Refresh(sheet.backdrop)
		canvas.Refresh(sheet.frost)
	}
}

func (renderer *sheetRenderer) Objects() []fyne.CanvasObject {
	objects := []fyne.CanvasObject{renderer.dialog.backdrop}
	if !renderer.dialog.menu {
		objects = append(objects, renderer.dialog.live) // the window blurred, then dimmed
	}
	objects = append(objects, renderer.dialog.dim)
	if renderer.dialog.chrome != nil {
		objects = append(objects, renderer.dialog.chrome)
	}
	objects = append(objects, renderer.dialog.shadow.objects()...)
	if renderer.dialog.menu {
		objects = append(objects, renderer.dialog.live)
	}
	objects = append(objects, renderer.dialog.frost, renderer.dialog.panel, renderer.dialog.content)
	return objects
}

func (renderer *sheetRenderer) Destroy() {}

// ---------------------------------------------------------------------------
// picker: compact replacement for widget.Select with a web-style popover.

type picker struct {
	row         *tapRow
	Options     []string
	Selected    string
	Details     map[string]string // optional description under each option
	placeholder string
	onChanged   func(string)
	window      fyne.Window
	open        *sheet
	relayout    func()
}

func newPicker(window fyne.Window, placeholder string, style rowStyle, onChanged func(string)) *picker {
	pickerControl := &picker{placeholder: placeholder, onChanged: onChanged, window: window}
	pickerControl.row = newRow(placeholder, iconChevron, style, pickerControl.toggle)
	pickerControl.row.iconAfter = true
	return pickerControl
}

func (pickerControl *picker) toggle() {
	if pickerControl.open != nil {
		pickerControl.open.dismiss()
		return
	}
	pickerControl.show()
}

func (pickerControl *picker) setOpen(open bool) {
	pickerControl.row.selected = open
	pickerControl.row.icon = iconChevron
	if open {
		pickerControl.row.icon = iconChevronUp
	}
	pickerControl.row.Refresh()
}

func (pickerControl *picker) show() {
	if len(pickerControl.Options) == 0 {
		return
	}
	list := container.New(layout.NewCustomPaddedVBoxLayout(2))
	var menu *sheet
	var items []*tapRow
	for _, option := range pickerControl.Options {
		option := option
		var icon fyne.Resource = blankIcon
		if option == pickerControl.Selected {
			icon = iconCheck
		}
		item := newRow(option, icon, styleMenu, func() {
			if menu.closing {
				return
			}
			menu.close()
			pickerControl.SetSelected(option)
		})
		item.selected = option == pickerControl.Selected
		item.detail = pickerControl.Details[option]
		item.alpha = 0
		items = append(items, item)
		list.Add(item)
	}
	var content fyne.CanvasObject = list
	if len(pickerControl.Options) > 9 {
		scroll := newKineticVScroll(clearOfBar(list))
		scroll.SetMinSize(fyne.NewSize(list.MinSize().Width+barRoom, 9*list.Objects[0].MinSize().Height))
		content = scroll
	}
	width := fyne.Max(content.MinSize().Width+10, 200)
	menu = newSheet(pickerControl.window.Canvas(), content, width)
	menu.menu = true
	menu.anchor = pickerControl.row
	menu.items = items
	if pickerControl.row.style == styleField {
		// A field opens a list as wide as itself, like a web <select>.
		menu.width = fyne.Max(pickerControl.row.Size().Width, width)
		menu.alignLeft = true
	}
	for i, option := range pickerControl.Options {
		if option == pickerControl.Selected {
			menu.active = i
		}
	}
	menu.onClosed = func() {
		if pickerControl.open == menu {
			pickerControl.open = nil
			pickerControl.setOpen(false)
		}
	}
	pickerControl.open = menu
	pickerControl.setOpen(true)
	menu.Show()
	pickerControl.window.Canvas().Focus(menu)
}

func (pickerControl *picker) refresh() {
	text := pickerControl.Selected
	if text == "" {
		text = pickerControl.placeholder
	}
	pickerControl.row.SetText(text)
	if pickerControl.relayout != nil {
		pickerControl.relayout() // the label width changed, so the parent row must re-measure
	}
}

func (pickerControl *picker) SetSelected(option string) {
	pickerControl.Selected = option
	pickerControl.refresh()
	if pickerControl.onChanged != nil {
		pickerControl.onChanged(option)
	}
}

func (pickerControl *picker) ClearSelected() { pickerControl.Selected = ""; pickerControl.refresh() }
func (pickerControl *picker) Disable()       { pickerControl.row.Disable() }
func (pickerControl *picker) Enable()        { pickerControl.row.Enable() }

// fadeRow animates a row's opacity (hover-revealed actions).
func fadeRow(row *tapRow, to float32, anim **fyne.Animation) {
	if *anim != nil {
		(*anim).Stop()
	}
	from := row.alpha
	*anim = motion(140*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		row.alpha = from + (to-from)*p
		row.Refresh()
	})
}

// menuAction is one entry of a context menu.
type menuAction struct {
	label   string
	detail  string // optional second line
	icon    fyne.Resource
	checked bool // marks the active choice of a mode menu
	danger  bool
	group   string // actions sharing one form a group: the filter keeps the first with any of them
	run     func()
	// Optional: short muted text on the right, and what a ✕ there does,
	// which takes the entry out and leaves the menu open.
	trailing string
	remove   func()
}

// A menu longer than this gets a filter field, and scrolls past menuRows.
const (
	menuFilterAt = 12
	menuRows     = 12
)

// showMenu opens a web-style popover menu of actions next to anchor.
func showMenu(window fyne.Window, anchor fyne.CanvasObject, actions []menuAction) *sheet {
	return showMenuOf(window, anchor, actions, false)
}

// showMenuOf is showMenu, its panel opaque when solid.
func showMenuOf(window fyne.Window, anchor fyne.CanvasObject, actions []menuAction, solid bool) *sheet {
	list := container.New(layout.NewCustomPaddedVBoxLayout(2))
	var menu *sheet
	var items []*tapRow
	for _, action := range actions {
		action := action
		icon := action.icon
		if icon == nil {
			icon = blankIcon
		}
		item := newRow(action.label, icon, styleMenu, func() {
			if menu.closing {
				return
			}
			// Act once the menu has faded out and left the overlay stack.
			menu.afterClose = action.run
			menu.close()
		})
		item.iconAfter = false
		item.danger = action.danger
		item.detail = action.detail
		item.selected = action.checked
		if action.checked {
			item.badge = iconCheck
		}
		item.trailing = action.trailing
		if action.remove != nil {
			remove := func() {
				if menu.closing {
					return
				}
				action.remove()
				item.Hide()
				if at := slices.Index(items, item); at >= 0 { // the filter must not bring it back
					items, actions = slices.Delete(slices.Clone(items), at, at+1), slices.Delete(slices.Clone(actions), at, at+1)
				}
				menu.items = slices.DeleteFunc(slices.Clone(menu.items), func(row *tapRow) bool { return row == item })
				menu.highlight(-1)
				if len(menu.items) == 0 {
					menu.close()
					return
				}
				list.Refresh()
				menu.Refresh()
			}
			item.badge, item.onBadge, item.onMiddle = iconClose, remove, remove
		}
		item.alpha = 0
		items = append(items, item)
		list.Add(item)
	}
	var content fyne.CanvasObject = list
	var field *keyEntry
	if len(items) > menuFilterAt {
		scroll := newKineticVScroll(clearOfBar(list))
		scroll.SetMinSize(fyne.NewSize(0, menuRows*(items[0].MinSize().Height+2)))
		field = newKeyEntry()
		field.SetPlaceHolder("Filter")
		field.OnChanged = func(text string) {
			menu.items = filterMenu(actions, items, text)
			list.Refresh()
			scroll.ScrollToTop()
			menu.highlight(0)
		}
		// The arrows, Enter and Escape still drive the menu while typing.
		field.onKey = func(key *fyne.KeyEvent) bool {
			switch key.Name {
			case fyne.KeyUp, fyne.KeyDown, fyne.KeyReturn, fyne.KeyEnter, fyne.KeyEscape:
				menu.TypedKey(key)
				return true
			}
			return false
		}
		content = container.NewBorder(padded(2, 6, 2, 2, field), nil, nil, nil, scroll)
	}
	menu = newSheet(window.Canvas(), content, fyne.Max(list.MinSize().Width+10, 240))
	menu.menu, menu.solid = true, solid
	menu.anchor = anchor
	menu.items = items
	menu.Show()
	if field != nil {
		window.Canvas().Focus(field)
	} else {
		window.Canvas().Focus(menu)
	}
	return menu
}

// filterMenu shows the actions holding every word of text, with the first
// action of their group, and returns the rows left.
func filterMenu(actions []menuAction, items []*tapRow, text string) []*tapRow {
	var shown []*tapRow
	for i, keep := range menuMatches(actions, text) {
		if keep {
			items[i].alpha = 1 // hidden while the menu faded in, it missed the fade
			items[i].Show()
			shown = append(shown, items[i])
		} else {
			items[i].Hide()
		}
	}
	return shown
}

// menuMatches says which actions a filter keeps: those whose label, detail
// or group's first label hold every word, and the first of a group that
// keeps any.
func menuMatches(actions []menuAction, text string) []bool {
	words := strings.Fields(strings.ToLower(text))
	head := map[string]int{}
	keep := make([]bool, len(actions))
	for i, action := range actions {
		match := strings.ToLower(action.label + " " + action.detail)
		if action.group != "" {
			first, seen := head[action.group]
			if !seen {
				head[action.group], first = i, i
			}
			match += " " + strings.ToLower(actions[first].label)
		}
		keep[i] = containsAll(match, words)
		if keep[i] && action.group != "" {
			keep[head[action.group]] = true
		}
	}
	return keep
}

var blankIcon = fyne.NewStaticResource("1loop-blank.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"></svg>`))

// ---------------------------------------------------------------------------
// tipLayer floats short hover hints over the window. It holds only canvas
// primitives, never widgets, so the pointer keeps reaching the controls
// beneath it (an overlay would capture every event).

type tipLayer struct {
	layer  *fyne.Container
	bg     *canvas.Rectangle
	lines  []*canvas.Text
	inks   []color.NRGBA // each text's colour at full opacity
	anchor fyne.CanvasObject
	alpha  float32
	anim   *fyne.Animation
	delay  *time.Timer
}

func newTipLayer() *tipLayer {
	tooltip := &tipLayer{bg: canvas.NewRectangle(colRaised)}
	tooltip.bg.CornerRadius = rounded(8)
	tooltip.bg.StrokeColor = colPopBorder
	tooltip.bg.StrokeWidth = 1
	tooltip.layer = container.New(tipLayout{}, tooltip.bg)
	tooltip.layer.Hide()
	return tooltip
}

// tipLayout leaves the hint where placeAt puts it and asks for no room: a
// container without a layout is as big as its widest child, and a long
// hint made the whole window that wide.
type tipLayout struct{}

func (tipLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(0, 0) }
func (tipLayout) Layout([]fyne.CanvasObject, fyne.Size) {}

// tipWidth is the widest a hint's line gets before it wraps.
const tipWidth = 360

// wrapTip breaks the plain lines wider than tipWidth at spaces; a line of
// several colours stays as it is.
func wrapTip(lines [][]tipRun) [][]tipRun {
	var wrapped [][]tipRun
	for _, line := range lines {
		if len(line) != 1 || fyne.MeasureText(line[0].text, 12.5, fyne.TextStyle{}).Width <= tipWidth {
			wrapped = append(wrapped, line)
			continue
		}
		current := ""
		for _, word := range strings.Fields(line[0].text) {
			if next := strings.TrimSpace(current + " " + word); current == "" || fyne.MeasureText(next, 12.5, fyne.TextStyle{}).Width <= tipWidth {
				current = next
				continue
			}
			wrapped = append(wrapped, []tipRun{{current, line[0].ink}})
			current = word
		}
		wrapped = append(wrapped, []tipRun{{current, line[0].ink}})
	}
	return wrapped
}

// show displays text (one hint per line) above anchor after a short delay,
// like a web tooltip.
func (tooltip *tipLayer) show(anchor fyne.CanvasObject, text string) {
	if tooltip.delay != nil {
		tooltip.delay.Stop()
	}
	tooltip.delay = time.AfterFunc(220*time.Millisecond, func() {
		fyne.Do(func() { tooltip.place(anchor, text) })
	})
}

// tipRun is a piece of a hint's line in its own colour.
type tipRun struct {
	text string
	ink  color.NRGBA
}

// tipLines is a plain hint: its first line bright, the others muted.
func tipLines(text string) [][]tipRun {
	var lines [][]tipRun
	for i, line := range strings.Split(text, "\n") {
		ink := colText
		if i > 0 {
			ink = colMuted
		}
		lines = append(lines, []tipRun{{line, ink}})
	}
	return lines
}

// showAt is show for a point of the window rather than a control, with
// coloured lines: the hint sits above it.
func (tooltip *tipLayer) showAt(at fyne.Position, lines [][]tipRun) {
	if tooltip.layer.Visible() && tooltip.anchor == nil { // already up: change its text at once
		tooltip.placeAt(at, fyne.NewSize(1, 14), lines)
		return
	}
	if tooltip.delay != nil {
		tooltip.delay.Stop()
	}
	tooltip.delay = time.AfterFunc(220*time.Millisecond, func() {
		fyne.Do(func() { tooltip.placeAt(at, fyne.NewSize(1, 14), lines) })
	})
}

func (tooltip *tipLayer) place(anchor fyne.CanvasObject, text string) {
	tooltip.placeAt(fyne.CurrentApp().Driver().AbsolutePositionForObject(anchor), anchor.Size(), tipLines(text))
	tooltip.anchor = anchor
}

// placeAt puts the hint over the area at (absolute) of the given size.
func (tooltip *tipLayer) placeAt(at fyne.Position, area fyne.Size, lines [][]tipRun) {
	tooltip.bg.Move(fyne.NewPos(0, 0))
	tooltip.anchor = nil
	tooltip.layer.Objects = []fyne.CanvasObject{tooltip.bg}
	tooltip.lines, tooltip.inks = nil, nil
	width, height := float32(0), float32(0)
	for _, line := range wrapTip(lines) {
		x, tall := float32(0), float32(0)
		for _, run := range line {
			label := textLine(run.text, 12.5, withAlpha(run.ink, quantize(tooltip.alpha, 4))) // the fade brings it up
			size := label.MinSize()
			label.Move(fyne.NewPos(10+x, 6+height))
			x += size.Width
			tall = fyne.Max(tall, size.Height)
			tooltip.lines = append(tooltip.lines, label)
			tooltip.inks = append(tooltip.inks, run.ink)
			tooltip.layer.Objects = append(tooltip.layer.Objects, label)
		}
		width = fyne.Max(width, x)
		height += tall
	}
	box := fyne.NewSize(width+20, height+12)
	origin := fyne.CurrentApp().Driver().AbsolutePositionForObject(tooltip.layer)
	limit := tooltip.layer.Size()
	x := at.X - origin.X + (area.Width-box.Width)/2
	x = fyne.Max(8, fyne.Min(x, limit.Width-box.Width-8))
	y := at.Y - origin.Y - box.Height - 8
	if y < 8 {
		y = at.Y - origin.Y + area.Height + 8
	}
	tooltip.bg.Resize(box)
	for _, object := range tooltip.layer.Objects {
		object.Move(object.Position().AddXY(x, y))
	}
	tooltip.layer.Show()
	tooltip.fade(1)
}

func (tooltip *tipLayer) hide() {
	if tooltip.delay != nil {
		tooltip.delay.Stop()
		tooltip.delay = nil
	}
	tooltip.anchor = nil
	if tooltip.layer.Visible() {
		tooltip.fade(0)
	}
}

// fade eases the hint in or out; text alpha moves in a few steps because
// Fyne rasterises one glyph texture per colour.
func (tooltip *tipLayer) fade(to float32) {
	if tooltip.anim != nil {
		tooltip.anim.Stop()
	}
	from := tooltip.alpha
	tooltip.anim = motion(120*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
		tooltip.alpha = from + (to-from)*p
		tooltip.bg.FillColor = withAlpha(colRaised, tooltip.alpha)
		tooltip.bg.StrokeColor = withAlpha(colPopBorder, tooltip.alpha)
		tooltip.bg.Refresh()
		step := quantize(tooltip.alpha, 4)
		for i, line := range tooltip.lines {
			if c := withAlpha(tooltip.inks[i], step); line.Color != c {
				line.Color = c
				line.Refresh()
			}
		}
		if p >= 1 && to == 0 {
			tooltip.layer.Hide()
		}
	})
}

// ---------------------------------------------------------------------------
// Window chrome: drag region and resize edges for the undecorated window.

type dragArea struct {
	widget.BaseWidget
	window fyne.Window
	last   time.Time
	at     fyne.Position
}

func newDragArea(window fyne.Window) *dragArea {
	area := &dragArea{window: window}
	area.ExtendBaseWidget(area)
	return area
}

func (area *dragArea) MouseDown(e *desktop.MouseEvent) {
	if e.Button != desktop.MouseButtonPrimary {
		return
	}
	near := e.AbsolutePosition.Subtract(area.at)
	if time.Since(area.last) < 400*time.Millisecond && near.X*near.X+near.Y*near.Y < 36 {
		area.last = time.Time{}
		windowToggleMaximize(area.window)
		return
	}
	area.last, area.at = time.Now(), e.AbsolutePosition
	windowMoveResize(area.window, edgeMove)
}

func (area *dragArea) MouseUp(*desktop.MouseEvent) {}

func (area *dragArea) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}

type resizeEdge struct {
	widget.BaseWidget
	window    fyne.Window
	direction int
}

func (edge *resizeEdge) MouseDown(m *desktop.MouseEvent) {
	if m.Button == desktop.MouseButtonPrimary {
		windowMoveResize(edge.window, edge.direction)
	}
}

func (edge *resizeEdge) MouseUp(*desktop.MouseEvent) {}

func (edge *resizeEdge) Cursor() desktop.Cursor {
	switch edge.direction {
	case edgeLeft, edgeRight:
		return desktop.HResizeCursor
	}
	return desktop.VResizeCursor
}

func (edge *resizeEdge) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}

type edgesLayout struct{ thickness float32 }

func (layoutSpec edgesLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.Size{} }

func (layoutSpec edgesLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	t, c := layoutSpec.thickness, layoutSpec.thickness*2
	frames := map[int][2]fyne.Position{
		edgeTop:         {fyne.NewPos(c, 0), fyne.NewPos(size.Width-2*c, t)},
		edgeBottom:      {fyne.NewPos(c, size.Height-t), fyne.NewPos(size.Width-2*c, t)},
		edgeLeft:        {fyne.NewPos(0, c), fyne.NewPos(t, size.Height-2*c)},
		edgeRight:       {fyne.NewPos(size.Width-t, c), fyne.NewPos(t, size.Height-2*c)},
		edgeTopLeft:     {fyne.NewPos(0, 0), fyne.NewPos(c, c)},
		edgeTopRight:    {fyne.NewPos(size.Width-c, 0), fyne.NewPos(c, c)},
		edgeBottomLeft:  {fyne.NewPos(0, size.Height-c), fyne.NewPos(c, c)},
		edgeBottomRight: {fyne.NewPos(size.Width-c, size.Height-c), fyne.NewPos(c, c)},
	}
	for _, object := range objects {
		f := frames[object.(*resizeEdge).direction]
		object.Move(f[0])
		object.Resize(fyne.NewSize(f[1].X, f[1].Y))
	}
}

func resizeEdges(window fyne.Window) fyne.CanvasObject {
	edges := container.New(edgesLayout{thickness: 4})
	for _, direction := range []int{edgeTop, edgeBottom, edgeLeft, edgeRight, edgeTopLeft, edgeTopRight, edgeBottomLeft, edgeBottomRight} {
		edge := &resizeEdge{window: window, direction: direction}
		edge.ExtendBaseWidget(edge)
		edges.Add(edge)
	}
	return edges
}

// windowControls builds a custom title bar's buttons; shown says while its
// title bar is the one on screen (1loop's or Loopy's, in the same window).
func windowControls(window fyne.Window, quit func(), shown func() bool) fyne.CanvasObject {
	box := windowButtons(window, quit)
	titleBars = append(titleBars, &titleBar{window: window, controls: box, quit: quit, shown: shown})
	return box
}

// windowButtons are the minimize, maximize and close buttons.
func windowButtons(window fyne.Window, quit func()) *fyne.Container {
	minimize := newRow("", iconMinimize, styleWindow, func() { windowMinimize(window) })
	maximize := newRow("", iconMaximize, styleWindow, func() { windowToggleMaximize(window) })
	closeButton := newRow("", iconClose, styleWindow, quit)
	closeButton.hoverFill = colClose
	return container.New(layout.NewCustomPaddedHBoxLayout(2), minimize, maximize, closeButton)
}

// titleBar is a custom title bar's buttons: a dialog draws its own over
// them (sheet.titleChrome), so 1loop can always be moved and closed.
type titleBar struct {
	window   fyne.Window
	controls *fyne.Container
	quit     func()
	shown    func() bool
}

var titleBars []*titleBar

// titleBarOf is the title bar on screen in a window, nil without a custom
// one: 1loop's or Loopy's, whichever space is shown.
func titleBarOf(c fyne.Canvas) *titleBar {
	for _, bar := range slices.Backward(titleBars) {
		if bar.window.Canvas() == c && bar.controls.Visible() && (bar.shown == nil || bar.shown()) {
			return bar
		}
	}
	return nil
}

// tapArea makes what is under it clickable, without drawing anything.
type tapArea struct {
	widget.BaseWidget
	onTap func()
}

func newTapArea(onTap func()) *tapArea {
	area := &tapArea{onTap: onTap}
	area.ExtendBaseWidget(area)
	return area
}

func (area *tapArea) Tapped(*fyne.PointEvent) { area.onTap() }

func (area *tapArea) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}
