package driver

import (
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
)

// FrameTimes, when set, receives how long each part of a window's redraw
// took: checking minimum sizes, painting, and presenting the frame. It is
// called on the thread that draws. (1loop: for its benchmarks.)
var FrameTimes func(sizes, paint, present time.Duration)

// TurnHook, when set, is called at every turn of the driver's loop on the
// thread that draws, just before animations tick and windows may be drawn.
// (1loop: its frame hook, which was a never-ending animation that kept the
// animation runner busy.)
var TurnHook func()

// ScreenRate is the fastest refresh rate of the screens, in Hz, once the
// driver has asked them (0 before). (1loop: its work ring has one position
// per frame shown, so that it turns without jerks.)
var ScreenRate atomic.Int32

// Refreshes counts the refreshes asked of objects (canvas.Refresh, which
// widgets reach too), whether or not the object was found in a window.
// (1loop: a window nothing was refreshed in has nothing new to show.)
var Refreshes atomic.Uint64

// KeepFonts, while true, has a theme set again keep the fonts and the text
// already shaped: only colours changed. (1loop: a change of accent set the
// theme again, and every text of the window was shaped again.)
var KeepFonts bool

// PreloadFonts, when set (by the painter), reads the index of the system's
// fonts, which the first text measured otherwise waits for: tens to
// hundreds of milliseconds with many fonts installed. It can be called from
// any goroutine, once or more. (1loop: read beside the window's creation,
// not on the interface's thread before the first frame.)
var PreloadFonts func()

// TextMeasure is a text's rendered size and its baseline, as the driver's
// RenderedTextSize gives them. ok is false for a text it leaves to the
// driver: one the style's own font does not cover.
type TextMeasure func(text string, size float32, style fyne.TextStyle) (rendered fyne.Size, baseline float32, ok bool)

// TextMeasurer, when set (by the painter), makes a TextMeasure for one
// goroutine to use beside the interface's: a font's face keeps caches that
// two goroutines may not share, so each has its own. fonts are the styles'
// font files, read from the theme on the interface's goroutine. (1loop: a
// long chat's words are measured on the other cores while it opens.)
var TextMeasurer func(fonts map[fyne.TextStyle]fyne.Resource) TextMeasure
