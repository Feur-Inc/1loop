// SPDX-License-Identifier: MPL-2.0

package ui

// The frame hook: one function that runs on the interface thread at every
// turn of Fyne's loop (driver.TurnHook, at 60 Hz or the screen's refresh
// rate, drawing or not), just before a frame may be drawn. It carries what must follow the loop itself:
//
//   - frame pacing on Wayland (see framePaceWait in chrome_wayland.go);
//   - the scroll's inertia (kinetic.go);
//   - three safety nets against a window that stops showing what the
//     application does, described below;
//   - the developer log's frame statistics and stall reports.
//
// The safety nets. Fyne only redraws a window when one of its objects is
// refreshed, and it finds the window of an object in a registry whose
// entries expire after a minute. An entry is renewed when its own object is
// refreshed, or by a walk of the whole window that Fyne only does while the
// window is NOT being redrawn. So during a long animation (the work ring of
// a running agent) objects nobody refreshes can drop out of the registry,
// and from then on refreshing them does nothing: the application goes on,
// the screen stays as it was until the window is resized. So
//
//  1. every object's entry is renewed at each frame drawn, by the walk
//     that measures the window (third_party/fyne: cache.SetCanvasForObject;
//     1loop walked the whole window itself every five seconds, 5 to 10 ms
//     each time, #474), and an idle window's by Fyne's own walk;
//  2. 1loop checks at each frame that the window's root is still
//     registered, and if it is not, redraws and refreshes everything;
//  3. it redraws the window every two seconds while anything is refreshed,
//     so that no cause, known or not, can leave a stale picture on screen
//     for long. A window where nothing was refreshed has nothing new to show,
//     and is not redrawn: idle means no frames (#474).

import (
	"reflect"
	"time"
	"unsafe"

	"fyne.io/fyne/v2"
	fyneDriver "fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/scrollbar"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/platform"
)

const (
	redrawEvery  = 2 * time.Second        // 3.
	stallLogged  = 120 * time.Millisecond // a longer gap between two turns is reported (-dev)
	stallHealed  = 2 * time.Second        // after a longer one everything is refreshed
	framesLogged = 10 * time.Second       // how often the frame statistics are logged (-dev)
)

type frameHook struct {
	ui      *desktopUI
	at      time.Time  // the previous turn
	redrawn time.Time  // when the window was last redrawn on principle
	walked  *time.Time // Fyne's own record of its last redraw, nil when unavailable
	seen    time.Time  // its value at the previous turn
	drew    bool       // the last turn drew a frame
	refresh int        // turns left before everything is refreshed, 0 when idle
	asked   uint64     // driver.Refreshes at the last safety redraw

	// developer log
	since   time.Time
	turns   int
	painted int
	partial uint64 // driver.PartialFrames at since
	worst   time.Duration
}

// startFrames installs the hook on the driver's loop. (It was a Fyne
// animation that never ended, which kept the animation runner busy.)
func (ui *desktopUI) startFrames() {
	hook := &frameHook{ui: ui, at: time.Now(), since: time.Now()}
	// Fyne notes the time of each redraw in the window; reading it tells
	// whether the last turn drew (the pacing waits for that frame only).
	if w := reflect.ValueOf(ui.window); w.Kind() == reflect.Pointer && w.Elem().Kind() == reflect.Struct {
		if field := w.Elem().FieldByName("lastWalkedTime"); field.IsValid() && field.CanAddr() && field.Type() == reflect.TypeOf(time.Time{}) {
			hook.walked = (*time.Time)(unsafe.Pointer(field.UnsafeAddr()))
			hook.seen = *hook.walked
		}
	}
	platform.Devf("frame", "frame hook on, redraw record %v", hook.walked != nil)
	framePaceSetup(ui.window)
	fyneDriver.TurnHook = hook.turn
	fyneDriver.PaceHook = hook.pace
	// With Animations off the caret stays solid instead of blinking.
	widget.CaretBlinks = motionOn
	scrollbar.WheelGlides = motionOn // nor does the content glide over a wheel's notch
	ui.frames = hook
}

// pace waits for the last frame to be on screen, before the input of the
// next one is read.
func (hook *frameHook) pace() {
	hook.drew = false
	if hook.walked != nil {
		hook.drew = !hook.walked.Equal(hook.seen)
		hook.seen = *hook.walked
	}
	framePaceWait(hook.drew)
}

func (hook *frameHook) turn() {
	ui, now := hook.ui, time.Now()
	gap := now.Sub(hook.at)
	hook.at = now
	platform.FrameBeat.Store(now.UnixNano())

	if platform.Dev != nil {
		hook.turns++
		if hook.drew {
			hook.painted++
		}
		if gap > hook.worst {
			hook.worst = gap
		}
		if gap > stallLogged {
			platform.Devf("perf", "the interface thread was busy for %s", gap.Round(time.Millisecond))
		}
		if span := now.Sub(hook.since); span > framesLogged {
			partial := fyneDriver.PartialFrames.Load()
			platform.Devf("perf", "%.0f s: %d turns, %d frames drawn (%d of them in part), longest turn %s", span.Seconds(), hook.turns, hook.painted, partial-hook.partial, hook.worst.Round(100*time.Microsecond))
			hook.since, hook.turns, hook.painted, hook.partial, hook.worst = now, 0, 0, partial, 0
		}
	}

	kineticFrame(now, gap)

	canvas := ui.window.Canvas()
	driver := fyne.CurrentApp().Driver()
	lost := driver.CanvasForObject(ui.root) == nil
	switch {
	case lost:
		platform.Devf("frame", "the window no longer knew its content: redrawing and refreshing everything")
		hook.heal()
	case gap > stallHealed:
		platform.Devf("frame", "after a %s stall: redrawing and refreshing everything", gap.Round(time.Millisecond))
		hook.heal()
	case now.Sub(hook.redrawn) > redrawEvery:
		hook.redrawn = now
		if asked := fyneDriver.Refreshes.Load(); asked != hook.asked {
			hook.asked = asked
			setDirty(canvas)
		}
	}
	if hook.refresh > 0 {
		if hook.refresh--; hook.refresh == 0 {
			// The redraw asked by heal has registered every object again:
			// now a refresh reaches them all, and drops what they had drawn
			// from the state they were in when their refreshes were lost.
			ui.window.Content().Refresh()
		}
	}
	for _, view := range ui.allPanes() {
		view.advanceChatLoad()
		view.remeasure()
	}
	for _, win := range ui.allWindows() {
		if win.panel != nil {
			win.panel.flushResize()
		}
		win.flushSidebarResize()
	}
}

// heal redraws now and refreshes everything two turns later.
func (hook *frameHook) heal() {
	setDirty(hook.ui.window.Canvas())
	hook.redrawn = time.Now()
	if hook.refresh == 0 {
		hook.refresh = 2
	}
}

// setDirty makes Fyne draw the window at this turn. The method belongs to
// Fyne's canvas implementation, not to its public interface.
func setDirty(canvas fyne.Canvas) {
	if c, ok := canvas.(interface{ SetDirty() }); ok {
		c.SetDirty()
	}
}

// stop takes the hook off the driver's loop.
func (hook *frameHook) stop() {
	fyneDriver.TurnHook, fyneDriver.PaceHook = nil, nil
}
