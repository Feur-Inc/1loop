package painter

import (
	"bytes"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"sync"

	"github.com/go-text/render"
	"github.com/go-text/typesetting/di"
	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype/tables"
	"github.com/go-text/typesetting/fontscan"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/internal/async"
	"fyne.io/fyne/v2/internal/cache"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
)

const (
	// DefaultTabWidth is the default width in spaces
	DefaultTabWidth = 4

	fontTabSpaceSize = 10
)

var (
	fm           *fontscan.FontMap
	fontScanLock sync.Mutex
	loaded       bool
)

func loadMap() {
	loaded = true

	fm = fontscan.NewFontMap(noopLogger{})
	err := loadSystemFonts(fm)
	if err != nil {
		fm = nil // just don't fallback
	}
}

// 1loop: the system's fonts can be indexed ahead of the first text.
func init() {
	driver.PreloadFonts = func() {
		fontScanLock.Lock()
		defer fontScanLock.Unlock()
		if !loaded {
			loadMap()
		}
	}
	driver.TextMeasurer = textMeasurer
}

// ownFace is a Fontmap of one face: the one a dynamicFontMap answers with
// for every rune its first font has.
type ownFace struct{ face *font.Face }

func (own ownFace) ResolveFace(rune) *font.Face { return own.face }

// covers says whether the text is drawn with this face alone. Which font
// draws another rune depends on the runes met before (dynamicFontMap): only
// the interface's goroutine can tell.
func (own ownFace) covers(text string) bool {
	if _, ok := own.face.NominalGlyph(' '); !ok {
		return false
	}
	for _, r := range text {
		if _, ok := own.face.NominalGlyph(r); !ok || picture(r) {
			return false
		}
	}
	return true
}

// textMeasurer is driver.TextMeasurer (1loop).
func textMeasurer(fonts map[fyne.TextStyle]fyne.Resource) driver.TextMeasure {
	faces := make(map[fyne.TextStyle]ownFace, len(fonts))
	for style, source := range fonts {
		if source == nil { // a theme without that one
			continue
		}
		if face := loadMeasureFont(source); face != nil {
			faces[style] = ownFace{face}
		}
	}
	shaper, width := &shaping.HarfbuzzShaper{}, float32(0)
	return func(text string, size float32, style fyne.TextStyle) (fyne.Size, float32, bool) {
		own, ok := faces[style]
		if !ok || !own.covers(text) {
			return fyne.Size{}, 0, false
		}
		// Its own shaper: one keeps the faces it met, which are not shared.
		rendered, baseline := walkString(shaper, own, text, float32ToFixed266(size), style, &width, 1, func(shaping.Output, float32) {})
		return rendered, baseline, true
	}
}

func lookupLangFont(family string, aspect font.Aspect) *font.Face {
	fontScanLock.Lock()
	defer fontScanLock.Unlock()

	if !loaded {
		loadMap()
	}
	if fm == nil {
		return nil
	}

	fm.SetQuery(fontscan.Query{Families: []string{family}, Aspect: aspect})
	l, _ := language.NewLangID(language.Language(lang.SystemLocale().LanguageString()))
	return fm.ResolveFaceForLang(l)
}

func lookupRuneFont(r rune, family string, aspect font.Aspect) *font.Face {
	fontScanLock.Lock()
	defer fontScanLock.Unlock()

	if !loaded {
		loadMap()
	}
	if fm == nil {
		return nil
	}

	fm.SetQuery(fontscan.Query{Families: []string{family}, Aspect: aspect})
	fm.SetScript(language.LookupScript(r))
	return fm.ResolveFace(r)
}

func lookupFaces(theme, fallback, emoji fyne.Resource, family string, style fyne.TextStyle) (faces *dynamicFontMap) {
	f1 := loadMeasureFont(theme)
	if theme == fallback {
		faces = &dynamicFontMap{family: family, faces: []*font.Face{f1}}
	} else {
		f2 := loadMeasureFont(fallback)
		faces = &dynamicFontMap{family: family, faces: []*font.Face{f1, f2}}
	}

	aspect := font.Aspect{Style: font.StyleNormal}
	if style.Italic {
		aspect.Style = font.StyleItalic
	}
	if style.Bold {
		aspect.Weight = font.WeightBold
	}

	if emoji != nil {
		faces.addFace(loadMeasureFont(emoji))
	}

	local := lookupLangFont(family, aspect)
	if local != nil {
		faces.addFace(local)
	}

	return faces
}

// CachedFontFace returns a Font face held in memory. These are loaded from the current theme.
func CachedFontFace(style fyne.TextStyle, source fyne.Resource, o fyne.CanvasObject) *FontCacheItem {
	// 1loop: an overridden theme with the app's own font shares it, whatever
	// kind of resource that is: the built-in fonts are not static ones.
	if o != nil && source == nil {
		if app := fyne.CurrentApp(); app != nil && app.Settings().Theme() != nil && theme.CurrentForWidget(o).Font(style) == app.Settings().Theme().Font(style) {
			o = nil
		}
	}
	if source != nil {
		val, ok := fontCustomCache.Load(source)
		if !ok {
			face := loadMeasureFont(source)
			if face == nil {
				face = loadMeasureFont(theme.TextFont())
			}
			faces := &dynamicFontMap{family: source.Name(), faces: []*font.Face{face}}

			val = &FontCacheItem{Fonts: faces}
			fontCustomCache.Store(source, val)
		}
		return val
	}

	// 1loop: by the theme's font, not by the ThemeOverride the object is
	// under: each refresh of one is another scope, which parsed the same
	// fonts again and kept them.
	font1 := theme.CurrentForWidget(o).Font(style)
	id := cacheID{style: style}
	if static, ok := font1.(*fyne.StaticResource); ok {
		id.font = static
	} else if o != nil { // for overridden themes get the cache key right
		id.scope = cache.WidgetScopeID(o)
	}

	val, ok := fontCache.Load(id)
	if !ok {
		var faces *dynamicFontMap

		emoji := theme.DefaultEmojiFont() // TODO only one emoji - maybe others too
		switch {
		case style.Monospace:
			faces = lookupFaces(font1, theme.DefaultTextMonospaceFont(), emoji, fontscan.Monospace, style)
		case style.Bold:
			if style.Italic {
				faces = lookupFaces(font1, theme.DefaultTextBoldItalicFont(), emoji, fontscan.SansSerif, style)
			} else {
				faces = lookupFaces(font1, theme.DefaultTextBoldFont(), emoji, fontscan.SansSerif, style)
			}
		case style.Italic:
			faces = lookupFaces(font1, theme.DefaultTextItalicFont(), emoji, fontscan.SansSerif, style)
		case style.Symbol:
			th := theme.SymbolFont()
			fallback := theme.DefaultSymbolFont()
			f1 := loadMeasureFont(th)

			if th == fallback {
				faces = &dynamicFontMap{family: fontscan.SansSerif, faces: []*font.Face{f1}}
			} else {
				f2 := loadMeasureFont(fallback)
				faces = &dynamicFontMap{family: fontscan.SansSerif, faces: []*font.Face{f1, f2}}
			}
		default:
			faces = lookupFaces(font1, theme.DefaultTextFont(), emoji, fontscan.SansSerif, style)
		}

		val = &FontCacheItem{Fonts: faces}
		fontCache.Store(id, val)
	}

	return val
}

// ClearFontCache is used to remove cached fonts in the case that we wish to re-load Font faces
func ClearFontCache() {
	fontCache.Clear()
	fontCustomCache.Clear()
}

// DrawString draws a string into an image.
func DrawString(dst draw.Image, s string, color color.Color, f shaping.Fontmap, fontSize, scale float32, style fyne.TextStyle) {
	r := render.Renderer{
		FontSize: fontSize,
		PixScale: scale,
		Color:    color,
	}

	advance := float32(0)
	y := math.MinInt
	shaper := shapers.Get().(*shaping.HarfbuzzShaper)
	defer shapers.Put(shaper)
	walkString(shaper, f, s, float32ToFixed266(fontSize), style, &advance, scale, func(run shaping.Output, x float32) {
		if y == math.MinInt {
			y = int(math.Ceil(float64(fixed266ToFloat32(run.LineBounds.Ascent) * r.PixScale)))
		}
		if len(run.Glyphs) == 1 {
			if run.Glyphs[0].GlyphID == 0 {
				r.DrawStringAt(string([]rune{0xfffd}), dst, int(x), y, f.ResolveFace(0xfffd))
				return
			}
		}

		if !drawCOLRRun(&r, run, dst, int(x), y, color) {
			r.DrawShapedRunAt(run, dst, int(x), y)
		}
	})
}

// drawCOLRRun renders a shaped run from a COLR/CPAL v0 colour font (such as
// the bundled Twemoji.Mozilla.ttf, 1loop #751) by drawing each colour layer
// with its CPAL palette colour. Returns false when the run has no COLR v0
// glyphs so the caller falls back to go-text/render.
func drawCOLRRun(r *render.Renderer, run shaping.Output, dst draw.Image, x, y int, fg color.Color) bool {
	if run.Face == nil || run.Face.Font == nil || run.Face.Font.COLR == nil || len(run.Face.Font.CPAL) == 0 {
		return false
	}
	palette := run.Face.Font.CPAL[0]
	hasColor := false
	for _, g := range run.Glyphs {
		if paint, ok := run.Face.Font.COLR.Search(tables.GlyphID(g.GlyphID)); ok {
			if _, ok := paint.(tables.PaintColrLayersResolved); ok {
				hasColor = true
				break
			}
		}
	}
	if !hasColor {
		return false
	}
	origColor := r.Color
	defer func() { r.Color = origColor }()
	gx := float32(x)
	single := run
	for _, g := range run.Glyphs {
		if paint, ok := run.Face.Font.COLR.Search(tables.GlyphID(g.GlyphID)); ok {
			if layers, ok := paint.(tables.PaintColrLayersResolved); ok {
				for _, layer := range layers {
					c := fg
					if int(layer.PaletteIndex) < len(palette) {
						cr := palette[layer.PaletteIndex]
						c = color.NRGBA{R: cr.Red, G: cr.Green, B: cr.Blue, A: cr.Alpha}
					}
					lg := g
					lg.GlyphID = font.GID(layer.GlyphID)
					single.Glyphs = []shaping.Glyph{lg}
					r.Color = c
					r.DrawShapedRunAt(single, dst, int(gx), y)
				}
				gx += fixed266ToFloat32(g.XAdvance) * r.PixScale
				continue
			}
		}
		single.Glyphs = []shaping.Glyph{g}
		r.Color = fg
		r.DrawShapedRunAt(single, dst, int(gx), y)
		gx += fixed266ToFloat32(g.XAdvance) * r.PixScale
	}
	return true
}

// parsedFonts holds each font file's parsed tables once (1loop, issue #476):
// every style, scope and theme reset used to parse the same file again
// (the emoji font alone four times). A Face is cheap and keeps its own
// caches, so each user gets a new one over the shared Font.
var parsedFonts sync.Map // fontKey -> *font.Font

type fontKey struct {
	data *byte
	size int
}

func loadMeasureFont(data fyne.Resource) *font.Face {
	content := data.Content()
	if len(content) == 0 {
		return nil
	}
	key := fontKey{data: &content[0], size: len(content)}
	if ft, ok := parsedFonts.Load(key); ok {
		return font.NewFace(ft.(*font.Font))
	}
	loaded, err := font.ParseTTF(bytes.NewReader(content))
	if err != nil {
		fyne.LogError("font load error", err)
		return nil
	}
	parsedFonts.Store(key, loaded.Font)
	return loaded
}

// systemEmoji is the system's colour emoji font (Noto Color Emoji and the
// like), looked up the first time an emoji is drawn when the build leaves
// out Fyne's bundled one (tag no_emoji, 1loop's default).
var (
	systemEmojiOnce sync.Once
	systemEmojiFont *font.Font
)

func systemEmoji() *font.Face {
	systemEmojiOnce.Do(func() {
		if face := lookupLangFont(fontscan.Emoji, font.Aspect{Style: font.StyleNormal}); face != nil {
			if _, ok := face.NominalGlyph(0x1F600); ok {
				systemEmojiFont = face.Font
				return
			}
		}
		// Asked for a language's font, some systems answer with a text one:
		// the families by their names then.
		for _, family := range []string{"Noto Color Emoji", "Twemoji", "Twitter Color Emoji", "JoyPixels", "OpenMoji Color", fontscan.Emoji} {
			if face := lookupRuneFont(0x1F600, family, font.Aspect{}); face != nil && strings.Contains(strings.ToLower(face.Describe().Family), "moji") || face != nil && strings.EqualFold(face.Describe().Family, family) {
				systemEmojiFont = face.Font
				return
			}
		}
	})
	if systemEmojiFont == nil {
		return nil
	}
	return font.NewFace(systemEmojiFont)
}

// isEmoji says whether r is in a block colour emoji fonts cover.
func isEmoji(r rune) bool {
	return r >= 0x1F000 && r <= 0x1FAFF || r >= 0x2600 && r <= 0x27BF || r >= 0x2B00 && r <= 0x2BFF
}

// MeasureString returns how far dot would advance by drawing s with f.
// Tabs are translated into a dot location change.
func MeasureString(f shaping.Fontmap, s string, textSize float32, style fyne.TextStyle) (size fyne.Size, advance float32) {
	shaper := shapers.Get().(*shaping.HarfbuzzShaper)
	defer shapers.Put(shaper)
	return walkString(shaper, f, s, float32ToFixed266(textSize), style, &advance, 1, func(shaping.Output, float32) {})
}

// shapers are kept from one text to the next (1loop): a new one reads the
// font's tables again, which took two thirds of the time to measure a word.
// Those at rest, with the fonts they hold, go with a garbage collection.
var shapers = sync.Pool{New: func() any { return &shaping.HarfbuzzShaper{} }}

// RenderedTextSize looks up how big a string would be if drawn on screen.
// It also returns the distance from top to the text baseline.
func RenderedTextSize(text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (size fyne.Size, baseline float32) {
	size, base := cache.GetFontMetrics(text, fontSize, style, source)
	if base != 0 {
		return size, base
	}

	size, base = measureText(text, fontSize, style, source)
	cache.SetFontMetrics(text, fontSize, style, source, size, base)
	return size, base
}

func fixed266ToFloat32(i fixed.Int26_6) float32 {
	return float32(float64(i) / (1 << 6))
}

func float32ToFixed266(f float32) fixed.Int26_6 {
	return fixed.Int26_6(float64(f) * (1 << 6))
}

func measureText(text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (fyne.Size, float32) {
	face := CachedFontFace(style, source, nil)
	return MeasureString(face.Fonts, text, fontSize, style)
}

func tabStop(spacew, x float32, tabWidth int) float32 {
	if tabWidth <= 0 {
		tabWidth = DefaultTabWidth
	}

	tabw := spacew * float32(tabWidth)
	tabs, _ := math.Modf(float64((x + tabw) / tabw))
	return tabw * float32(tabs)
}

func walkString(shaper *shaping.HarfbuzzShaper, faces shaping.Fontmap, s string, textSize fixed.Int26_6, style fyne.TextStyle, advance *float32, scale float32,
	cb func(run shaping.Output, x float32),
) (size fyne.Size, base float32) {
	s = strings.ReplaceAll(s, "\r", "")

	runes := []rune(s)
	in := shaping.Input{
		Text:      []rune{' '},
		RunStart:  0,
		RunEnd:    1,
		Direction: di.DirectionLTR,
		Face:      faces.ResolveFace(' '),
		Size:      textSize,
	}
	segmenter := &shaping.Segmenter{}
	out := shaper.Shape(in)

	in.Text = runes
	in.RunStart = 0
	in.RunEnd = len(runes)

	x := float32(0)
	spacew := scale * fontTabSpaceSize
	if style.Monospace {
		spacew = scale * fixed266ToFloat32(out.Advance)
	}
	ins := segmenter.Split(in, faces)
	spaceFace := faces.ResolveFace(' ')
	for _, in := range ins {
		inEnd := in.RunEnd
		_, hasSpace := in.Face.NominalGlyph(' ')

		pending := false
		// i is an index in the whole text: the segment (a run of one font,
		// an emoji between words for one) may not start at its beginning.
		start := in.RunStart
		for n, r := range in.Text[start:inEnd] {
			i := start + n
			if r == '\t' || (r == ' ' && !hasSpace) {
				if pending {
					in.RunEnd = i
					x = shapeCallback(shaper, in, x, scale, cb)
				}
				if r == '\t' {
					x = tabStop(spacew, x, style.TabWidth)
				} else {
					spaceIn := in
					spaceIn.Face = spaceFace
					spaceIn.RunStart = i
					spaceIn.RunEnd = i + 1
					x = shapeCallback(shaper, spaceIn, x, scale, cb)
				}

				in.RunStart = i + 1
				in.RunEnd = inEnd
				pending = false
			} else {
				pending = true
			}
		}

		if pending {
			x = shapeCallback(shaper, in, x, scale, cb)
		}
	}

	*advance = x
	return fyne.NewSize(*advance, fixed266ToFloat32(out.LineBounds.LineThickness())),
		fixed266ToFloat32(out.LineBounds.Ascent)
}

func shapeCallback(shaper shaping.Shaper, in shaping.Input, x, scale float32, cb func(shaping.Output, float32)) float32 {
	out := shaper.Shape(in)
	glyphs := out.Glyphs
	start := 0
	pending := false
	adv := fixed.I(0)
	for i, g := range out.Glyphs {
		if g.GlyphID == 0 {
			if pending {
				out.Glyphs = glyphs[start:i]
				cb(out, x)
				x += fixed266ToFloat32(adv) * scale
				adv = 0
			}

			out.Glyphs = glyphs[i : i+1]
			cb(out, x)
			x += fixed266ToFloat32(glyphs[i].Advance) * scale
			adv = 0

			start = i + 1
			pending = false
		} else {
			pending = true
		}
		adv += g.Advance
	}

	if pending {
		out.Glyphs = glyphs[start:]
		cb(out, x)
		x += fixed266ToFloat32(adv) * scale
		adv = 0
	}
	return x + fixed266ToFloat32(adv)*scale
}

type FontCacheItem struct {
	Fonts shaping.Fontmap
}

type cacheID struct {
	style fyne.TextStyle
	font  *fyne.StaticResource // 1loop: the font itself, when it can tell
	scope string
}

var (
	fontCache       async.Map[cacheID, *FontCacheItem]
	fontCustomCache async.Map[fyne.Resource, *FontCacheItem] // for custom resources
)

type noopLogger struct{}

func (n noopLogger) Printf(string, ...any) {}

type dynamicFontMap struct {
	faces      []*font.Face
	family     string
	emojiTried bool
}

// picture is an emoji drawn in colour even when the text font has a plain
// glyph for it, as Inter does for a few faces and hearts (1loop, #352).
func picture(r rune) bool { return r >= 0x1F300 && r <= 0x1FAFF || r == 0x2764 }

func (d *dynamicFontMap) ResolveFace(r rune) *font.Face {
	if picture(r) {
		if theme.DefaultEmojiFont() == nil && !d.emojiTried {
			d.emojiTried = true
			if f := systemEmoji(); f != nil {
				d.addFace(f)
			}
		}
		for _, f := range d.faces {
			if _, ok := f.NominalGlyph(0x1F600); !ok {
				continue
			}
			if _, ok := f.NominalGlyph(r); ok {
				return f // the emoji font
			}
		}
	}
	for _, f := range d.faces {
		if _, ok := f.NominalGlyph(r); ok {
			return f
		}
	}

	if isEmoji(r) && !d.emojiTried {
		f := systemEmoji()
		if f == nil {
			d.emojiTried = true // no emoji font installed
		} else if _, ok := f.NominalGlyph(r); ok {
			d.emojiTried = true // added once, the loop above finds it next time
			d.addFace(f)
			return f
		}
	}

	toAdd := lookupRuneFont(r, d.family, font.Aspect{})
	if toAdd != nil {
		d.addFace(toAdd)
		return toAdd
	}

	return d.faces[0]
}

func (d *dynamicFontMap) addFace(f *font.Face) {
	d.faces = append(d.faces, f)
}
