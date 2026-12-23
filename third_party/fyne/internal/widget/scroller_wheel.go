package widget

import (
	"math"
	"runtime"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/scrollbar"
)

// 1loop: a notch of a mouse wheel moves the content as in a browser: by
// Chromium's distance, 120 px on Linux and 100 on Windows, with Firefox's
// motion (ScrollAnimationBezierPhysics): 200 ms, or twice the time between
// the last notches when they come faster, along a curve that leaves at the
// speed the content already had. A notch that comes while the content still
// moves adds its distance to what is left. Between two frames the
// motion is where the clock says: a spun wheel gives notches faster than
// frames, and a motion that began again from its first frame at each of them
// fell far behind the wheel.
const (
	wheelTime = 200 * time.Millisecond
	wheelEnd  = 0.6 // where the curve begins to end, of its time
	wheelView = 0.8 // of the view at most in a notch, so nothing is skipped in a small list
)

func wheelStep() float32 {
	if runtime.GOOS == "windows" {
		return 100
	}
	return 120
}

// wheelTravel is a motion over one axis, its time from 0 to 1.
type wheelTravel struct {
	distance, speed float32 // what is left at its start, and how fast it went then
}

// at is how far the content has come, and its speed: a cubic Bézier curve
// from (0, 0) to (1, 1), its first handle a quarter long along the speed at
// the start, its second at (wheelEnd, 1).
func (t wheelTravel) at(u float32) (come, speed float32) {
	if t.distance == 0 || u >= 1 {
		return t.distance, 0
	}
	slope := float64(t.speed / t.distance)
	reach := 0.25 / math.Hypot(1, slope)
	x1, y1 := reach, slope*reach
	low, high := 0.0, 1.0 // of the curve's own parameter: x only grows with it
	for i := 0; i < 24; i++ {
		at := (low + high) / 2
		if x := 3*(1-at)*(1-at)*at*x1 + 3*(1-at)*at*at*wheelEnd + at*at*at; x < float64(u) {
			low = at
		} else {
			high = at
		}
	}
	at := (low + high) / 2
	y := 3*(1-at)*(1-at)*at*y1 + 3*(1-at)*at*at + at*at*at
	dx := 3*(1-at)*(1-at)*x1 + 6*(1-at)*at*(wheelEnd-x1) + 3*at*at*(1-wheelEnd)
	dy := 3*(1-at)*(1-at)*y1 + 6*(1-at)*at*(1-y1)
	return t.distance * float32(y), t.distance * float32(dy/dx)
}

// add is the motion from u on, with more to go, in a time pace times as
// long. Turning the other way drops
// what was left.
func (t wheelTravel) add(u, more, pace float32) wheelTravel {
	come, speed := t.at(u)
	left := t.distance - come
	if left*more < 0 {
		left, speed = 0, 0
	}
	return wheelTravel{distance: left + more, speed: speed * pace}
}

type wheelMotion struct {
	run          *fyne.Animation // calls wheelFrame at each frame
	x, y         wheelTravel
	start        time.Time
	lasts        time.Duration
	notches      [3]time.Time // the last ones, the newest first
	comeX, comeY float32      // distance already given to the content
}

// at is the motion's time, from 0 to 1.
func (motion *wheelMotion) at(now time.Time) float32 {
	return fyne.Min(1, float32(now.Sub(motion.start))/float32(motion.lasts))
}

// notch notes one that came now and returns how long the motion lasts from
// it. The notches before the first count as slow ones.
func (motion *wheelMotion) notch(now time.Time) time.Duration {
	if motion.notches[0].IsZero() {
		for i := range motion.notches {
			motion.notches[i] = now.Add(-time.Duration(i+1) * wheelTime / 2)
		}
	}
	lasts := 2 * now.Sub(motion.notches[2]) / 3
	motion.notches = [3]time.Time{now, motion.notches[0], motion.notches[1]}
	if lasts > wheelTime {
		return wheelTime
	}
	if lasts < time.Millisecond {
		return time.Millisecond
	}
	return lasts
}

// turnWheel moves the content by notches of a mouse wheel.
func (s *Scroll) turnWheel(notches fyne.Delta) {
	view, content := s.Size(), s.Content.MinSize()
	if view.Width < content.Width && view.Height >= content.Height && notches.DX == 0 {
		notches.DX, notches.DY = notches.DY, notches.DX // as scrollBy
	}
	dx := notches.DX * fyne.Min(wheelStep(), view.Width*wheelView)
	dy := notches.DY * fyne.Min(wheelStep(), view.Height*wheelView)
	if !scrollbar.Glides() {
		s.scrollBy(dx, dy)
		return
	}
	now := time.Now()
	if last := s.wheel; last != nil {
		s.wheelFrame(last, last.at(now)) // what it made since the last frame
	}
	if last := s.wheel; last != nil {
		u := last.at(now)
		lasts := last.notch(now)
		pace := float32(lasts) / float32(last.lasts) // a speed is over the motion's time
		last.x, last.y = last.x.add(u, dx, pace), last.y.add(u, dy, pace)
		last.start, last.lasts = now, lasts
		last.comeX, last.comeY = 0, 0
		return
	}
	motion := &wheelMotion{x: wheelTravel{distance: dx}, y: wheelTravel{distance: dy}, start: now}
	motion.lasts = motion.notch(now)
	s.wheel = motion
	// It outlasts any motion, which ends by itself: only its ticks matter.
	motion.run = &fyne.Animation{Duration: time.Hour, Curve: fyne.AnimationLinear, Tick: func(done float32) {
		u := motion.at(time.Now())
		if done >= 1 {
			u = 1 // animations are off
		}
		s.wheelFrame(motion, u)
	}}
	motion.run.Start()
}

// wheelFrame moves the content by what the motion made since the last frame:
// a change of the content above the view meanwhile keeps its own effect on
// the offset.
func (s *Scroll) wheelFrame(motion *wheelMotion, u float32) {
	if s.wheel != motion {
		return
	}
	x, _ := motion.x.at(u)
	y, _ := motion.y.at(u)
	dx, dy := x-motion.comeX, y-motion.comeY
	motion.comeX, motion.comeY = x, y
	before := s.Offset
	if dx != 0 || dy != 0 {
		s.scrollBy(dx, dy)
	}
	if atEdge := s.Offset == before && math.Abs(float64(dx))+math.Abs(float64(dy)) > 0.5; atEdge || u >= 1 {
		s.StopWheel()
	}
}

// StopWheel ends the motion of the last notches where it is.
func (s *Scroll) StopWheel() {
	if s.wheel == nil {
		return
	}
	run := s.wheel.run
	s.wheel = nil
	if run != nil {
		run.Stop()
	}
}
