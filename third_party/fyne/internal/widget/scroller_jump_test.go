package widget_test

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/internal/widget"
	"fyne.io/fyne/v2/test"
)

// The bar and a jump put the content somewhere: what was left of the wheel's
// motion would take it away from there. Asking for the place it is at, as
// the bars' refresh does, changes nothing.
func TestJumpsEndTheWheelMotion(t *testing.T) {
	test.NewTempApp(t)
	for name, tc := range map[string]struct {
		do   func(*widget.Scroll)
		goes bool
	}{
		"the bar":        {func(s *widget.Scroll) { s.DragBarTo(40) }, false},
		"an offset":      {func(s *widget.Scroll) { s.ScrollToOffset(fyne.NewPos(0, 300)) }, false},
		"the top":        {func(s *widget.Scroll) { s.ScrollToTop() }, false},
		"the same place": {func(s *widget.Scroll) { s.ScrollToOffset(s.Offset) }, true},
	} {
		content := canvas.NewRectangle(nil)
		content.SetMinSize(fyne.NewSize(100, 2000))
		scroll := widget.NewVScroll(content)
		scroll.Resize(fyne.NewSize(100, 200))
		scroll.ScrollToOffset(fyne.NewPos(0, 500))
		scroll.SetWheelGoing()
		tc.do(scroll)
		if scroll.WheelGoing() != tc.goes {
			t.Errorf("%s: the motion goes on: %v, want %v", name, scroll.WheelGoing(), tc.goes)
		}
	}
}
