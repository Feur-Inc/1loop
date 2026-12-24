package widget

import (
	"math"
	"testing"
	"time"
)

func TestWheelTravel(t *testing.T) {
	near := func(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }
	one := wheelTravel{distance: 120}
	if come, speed := one.at(1); !near(come, 120) || !near(speed, 0) {
		t.Errorf("ends at %v with a speed of %v", come, speed)
	}
	// A wheel spun: a notch at each quarter of the motion, always forward,
	// without a jump of the speed, and all the notches' distance in the end.
	travel, total := one, float32(0)
	for i := 0; i < 10; i++ {
		come, before := travel.at(0.25)
		total += come
		travel = travel.add(0.25, 120, 1)
		if _, after := travel.at(0); !near(before, after) {
			t.Fatalf("the speed went from %v to %v", before, after)
		}
		last := float32(0)
		for u := float32(0); u <= 1; u += 0.02 {
			come, _ := travel.at(u)
			if come < last-0.01 || come > travel.distance+0.01 {
				t.Fatalf("at %v the content is at %v, after %v, of %v", u, come, last, travel.distance)
			}
			last = come
		}
	}
	if come, _ := travel.at(1); !near(total+come, 11*120) {
		t.Errorf("11 notches moved %v", total+come)
	}
	// Turned back, what was left does not count.
	if back := one.add(0.5, -120, 1); back.distance != -120 || back.speed != 0 {
		t.Errorf("turned back: %+v", back)
	}
}

// Notches that come fast make a shorter motion, so the content keeps up with
// the wheel; a slow one, or the first, takes its whole time.
func TestWheelMotionKeepsUpWithTheWheel(t *testing.T) {
	motion, now := &wheelMotion{}, time.Now()
	if got := motion.notch(now); got != wheelTime {
		t.Errorf("the first notch takes %v", got)
	}
	var got time.Duration
	for i := 0; i < 3; i++ {
		now = now.Add(25 * time.Millisecond)
		got = motion.notch(now)
	}
	if got != 50*time.Millisecond {
		t.Errorf("notches 25 ms apart take %v, want 50ms", got)
	}
	if got := motion.notch(now.Add(time.Second)); got != wheelTime {
		t.Errorf("a notch after a pause takes %v", got)
	}
}

// For scroller_jump_test.go, which needs an app and so its own package.

func (s *Scroll) SetWheelGoing() {
	s.wheel = &wheelMotion{y: wheelTravel{distance: -120}, start: time.Now(), lasts: wheelTime}
}

func (s *Scroll) WheelGoing() bool { return s.wheel != nil }

func (s *Scroll) DragBarTo(offset float32) {
	newScrollBarArea(s, scrollBarOrientationVertical).scrollTo(offset)
}
