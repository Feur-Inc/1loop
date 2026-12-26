package container

import (
	"image"
	"testing"

	"fyne.io/fyne/v2"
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
