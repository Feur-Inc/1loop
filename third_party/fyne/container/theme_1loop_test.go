package container

import (
	"image"
	"image/color"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/internal/cache"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

type refreshCounter struct {
	widget.Label
	refreshes int
}

func (c *refreshCounter) Refresh() {
	c.refreshes++
	c.Label.Refresh()
}

// 1loop: content just made takes the theme without being refreshed for it,
// and the icons already drawn for the window stay.
func TestNewUndrawnThemeOverride(t *testing.T) {
	test.NewTempApp(t)
	icon := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	cache.SetSvg("icon", nil, icon, 1, 1)
	label := &refreshCounter{}
	label.ExtendBaseWidget(label)
	label.SetText("text")
	label.refreshes = 0
	th := test.NewTheme()
	override := NewUndrawnThemeOverride(label, th)
	if label.refreshes != 0 {
		t.Error("the content was refreshed")
	}
	override.Resize(fyne.NewSize(100, 40))
	if cache.GetSvg("icon", nil, 1, 1) != icon {
		t.Error("the window's icons were dropped")
	}
	if cache.WidgetTheme(label) == nil {
		t.Error("the content did not take the theme")
	}
	if got, want := override.MinSize(), NewThemeOverride(widget.NewLabel("text"), th).MinSize(); got != want {
		t.Errorf("MinSize = %v, want %v", got, want)
	}
}

// lastTick moves the caches' clock on from one test to the next: they are
// cleaned every 10 s at most.
var lastTick = time.Now()

func laterClock(t *testing.T) time.Time {
	lastTick = lastTick.Add(time.Hour)
	cache.Tick(lastTick)
	t.Cleanup(func() { cache.Tick(lastTick) })
	return lastTick
}

// 1loop: what an override holds is forgotten once nothing of it is drawn
// any more, its texts and lines too, not only its widgets.
func TestThemeOverrideIsForgotten(t *testing.T) {
	test.NewTempApp(t)
	now := laterClock(t)
	block := func() (*widget.Label, *canvas.Text, *ThemeOverride) {
		label, line := widget.NewLabel("text"), canvas.NewText("line", color.Black)
		return label, line, NewUndrawnThemeOverride(NewVBox(label, line), test.NewTheme())
	}
	_, gone, _ := block()
	label, kept, _ := block()
	if cache.WidgetTheme(gone) == nil || cache.WidgetTheme(kept) == nil {
		t.Fatal("the texts did not take the theme")
	}
	cache.Tick(now.Add(cache.ValidDuration / 2))
	cache.Renderer(label) // drawn again
	cache.Tick(now.Add(cache.ValidDuration + time.Second))
	cache.Clean(true)
	if cache.WidgetTheme(gone) != nil {
		t.Error("a text drawn no more is still held")
	}
	if cache.WidgetTheme(kept) == nil {
		t.Error("a text still drawn lost its theme")
	}
}

// 1loop: what expires at once is destroyed over the next frames, all of it,
// without waiting for the next cleaning.
func TestExpiredRenderersGoOverFrames(t *testing.T) {
	test.NewTempApp(t)
	now := laterClock(t)
	labels := make([]*widget.Label, 20000)
	for i := range labels {
		labels[i] = widget.NewLabel("text")
		cache.Renderer(labels[i])
	}
	cache.Tick(now.Add(cache.ValidDuration + time.Second))
	left, frames := len(labels), 0
	for ; left > 0 && frames < 1000; frames++ {
		cache.Clean(true)
		cache.Clean(false) // a turn of the loop that draws nothing
		left = 0
		for _, label := range labels {
			if cache.IsRendered(label) {
				left++
			}
		}
	}
	if left > 0 {
		t.Fatalf("%d of %d are still there after %d frames", left, len(labels), frames)
	}
}
