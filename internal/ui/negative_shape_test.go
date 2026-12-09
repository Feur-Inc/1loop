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

// A shape laid out smaller than its padding has a negative size, as the
// composer's box has while a window is being laid out. Capturing the window
// then (the frosted glass of a dialog) panicked in Fyne's CPU painter:
// "slice bounds out of range [:-3102]" (third_party/fyne/1LOOP.md).
func TestCaptureSkipsNegativeSizeShapes(t *testing.T) {
	rounded := canvas.NewRectangle(color.White)
	rounded.CornerRadius = 8
	stroked := canvas.NewRectangle(color.White)
	stroked.StrokeColor, stroked.StrokeWidth = color.Black, 1
	shapes := []fyne.CanvasObject{rounded, stroked, canvas.NewCircle(color.White),
		canvas.NewArc(0, 90, 0.5, color.White), canvas.NewPolygon(5, color.White)}
	window := test.NewTempWindow(t, container.NewWithoutLayout(shapes...))
	window.Resize(fyne.NewSize(200, 100))
	for _, shape := range shapes {
		shape.Resize(fyne.NewSize(-94, 33))
	}
	window.Canvas().Capture()
}
