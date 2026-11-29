// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

// The conversation takes the whole height, under the composer; the room at
// its end is the composer's height and 8.
func TestFloatFooterLayout(t *testing.T) {
	test.NewTempApp(t)
	mode := &loopyMode{feedRoom: canvas.NewRectangle(color.Transparent), pageRoom: canvas.NewRectangle(color.Transparent)}
	mode.scroll = newKineticVScroll(container.NewVBox(mode.feedRoom))
	mode.body = container.NewStack(mode.scroll)
	body, footer := canvas.NewRectangle(color.Black), canvas.NewRectangle(color.White)
	footer.SetMinSize(fyne.NewSize(100, 60))
	(&floatFooterLayout{mode: mode}).Layout([]fyne.CanvasObject{body, footer}, fyne.NewSize(400, 500))
	if body.Size() != fyne.NewSize(400, 500) || body.Position() != (fyne.Position{}) {
		t.Errorf("body %v at %v", body.Size(), body.Position())
	}
	if footer.Position().Y != 440 || footer.Size().Height != 60 {
		t.Errorf("footer %v at %v", footer.Size(), footer.Position())
	}
	if mode.feedRoom.MinSize().Height != 68 || mode.pageRoom.MinSize().Height != 68 {
		t.Errorf("rooms %v %v", mode.feedRoom.MinSize(), mode.pageRoom.MinSize())
	}
}
