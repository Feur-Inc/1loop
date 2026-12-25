// SPDX-License-Identifier: MPL-2.0
// 1loop addition (issue #474): frames that paint only what changed.

package glfw

import (
	"time"

	"fyne.io/fyne/v2"
)

// damageMargin is painted around what changed: antialiased edges and
// strokes reach a little past an object's bounds.
const damageMargin = 2

// retainGap is how far apart frames must come for the next one to be
// painted into the retained frame: copying it into the window costs a
// pass over the whole window (2 ms a frame on llvmpipe), which frames
// drawn back to back (a shader, a scroll, an animation) are painted
// whole without, straight into the window.
const retainGap = 50 * time.Millisecond

// wholeEvery is how long frames may be painted in part before one is painted
// whole: that one tells which text textures are no longer drawn
// (cache.ExpireStaleTextTexturesFor).
const wholeEvery = 30 * time.Second

// retention is what a window remembers of its last frame, to choose how
// the next one is painted.
type retention struct {
	last    time.Time // when it was painted
	whole   time.Time // when one was last painted whole
	partial bool      // it was painted in part
	held    bool      // the retained framebuffer holds the last frame
	off     bool      // this GL cannot retain frames
}

// retains says whether the frame painted at now goes into the retained
// frame: when frames come far apart (an idle window, a caret's blink,
// typing, streaming), or when this one changes so little that it could be
// painted in part. When the last frame was not held, this one is
// painted whole, but held: the next ones are then painted in part. Without
// that, one whole frame while the work ring turned (a new line of an answer)
// left every later one painted whole for as long as it turned.
func (r *retention) retains(now time.Time, small bool) bool {
	return !r.off && (small || now.Sub(r.last) >= retainGap)
}

// damageArea is the part of a window a frame paints, in canvas units.
type damageArea struct {
	pos  fyne.Position
	size fyne.Size
}

func (a *damageArea) overlaps(pos fyne.Position, size fyne.Size) bool {
	return pos.X < a.pos.X+a.size.Width && pos.X+size.Width > a.pos.X &&
		pos.Y < a.pos.Y+a.size.Height && pos.Y+size.Height > a.pos.Y
}
