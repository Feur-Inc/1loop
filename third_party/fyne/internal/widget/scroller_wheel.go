package widget

import (
	"math"
	"runtime"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/scrollbar"
)

// 1loop: a notch of a mouse wheel moves the content as in a browser. The
// distance and the motion are Chromium's: 120 px a notch on Linux and 100
// on Windows, over 180 ms, starting and ending gently. A notch that comes
// while the content still moves adds its distance and keeps the speed, so
// a spun wheel is one motion, and the content rests 180 ms after the last
// notch.
const (
	wheelTime = 180 * time.Millisecond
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

// at is how far the content has come, and its speed.
func (t wheelTravel) at(u float32) (come, speed float32) {
	return t.distance*u*u*(3-2*u) + t.speed*u*(1-u)*(1-u),
		t.distance*6*u*(1-u) + t.speed*(1-u)*(1-3*u)
}

// add is the motion from u on, with more to go. Turning the other way drops
// what was left.
func (t wheelTravel) add(u, more float32) wheelTravel {
	come, speed := t.at(u)
	left := t.distance - come
	if left*more < 0 {
		left, speed = 0, 0
	}
	next := wheelTravel{distance: left + more, speed: speed}
	limit := 3 * float32(math.Abs(float64(next.distance))) // faster would pass the end and come back
	next.speed = fyne.Max(-limit, fyne.Min(limit, next.speed))
	return next
}

type wheelMotion struct {
	run          *fyne.Animation
	x, y         wheelTravel
	u            float32 // time gone, from 0 to 1
	comeX, comeY float32 // distance already given to the content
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
	motion := &wheelMotion{x: wheelTravel{distance: dx}, y: wheelTravel{distance: dy}}
	if last := s.wheel; last != nil {
		motion.x, motion.y = last.x.add(last.u, dx), last.y.add(last.u, dy)
	}
	s.StopWheel()
	s.wheel = motion
	motion.run = &fyne.Animation{Duration: wheelTime, Curve: fyne.AnimationLinear, Tick: func(u float32) { s.wheelFrame(motion, u) }}
	motion.run.Start()
}

// wheelFrame moves the content by what the motion made since the last frame:
// a change of the content above the view meanwhile keeps its own effect on
// the offset.
func (s *Scroll) wheelFrame(motion *wheelMotion, u float32) {
	if s.wheel != motion {
		return
	}
	motion.u = u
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
