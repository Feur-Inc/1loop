package glfw

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/internal"
	"fyne.io/fyne/v2/internal/driver/common"
)

func TestRetentionAllowsPartialWithinGap(t *testing.T) {
	t0 := time.Unix(1000, 0)
	r := retention{last: t0, held: true}
	if !r.retains(t0.Add(20*time.Millisecond), true) {
		t.Fatal("a small change close to the last frame is painted in part")
	}
	if r.retains(t0.Add(20*time.Millisecond), false) {
		t.Fatal("whole frames back to back need no copy of the retained frame")
	}
	if !r.retains(t0.Add(retainGap), false) {
		t.Fatal("a whole frame far from the last one is retained")
	}
	// The one that follows a whole frame painted into the window is painted
	// whole but retained, or the work ring would keep every frame whole.
	r = retention{last: t0}
	if !r.retains(t0.Add(20*time.Millisecond), true) {
		t.Fatal("a small change after a frame that was not held")
	}
	r.off = true
	if r.retains(t0.Add(time.Second), true) {
		t.Fatal("a GL that cannot retain is asked again")
	}
}

// testScene paints objects frame after frame, without a window.
type testScene struct {
	scene
	canvas *glCanvas
	nodes  map[fyne.CanvasObject]*common.RenderCacheNode
}

func newTestScene() *testScene {
	return &testScene{canvas: &glCanvas{size: fyne.NewSize(1000, 800), scale: 1, texScale: 1}, nodes: map[fyne.CanvasObject]*common.RenderCacheNode{}}
}

func (s *testScene) paint(objects ...fyne.CanvasObject) (small bool) {
	s.begin(s.canvas)
	for _, obj := range objects {
		if s.nodes[obj] == nil {
			s.nodes[obj] = common.NewRenderCacheNode(obj)
		}
		s.see(s.nodes[obj], obj.Position(), nil)
	}
	small = s.end()
	s.cover()
	return small
}

func box(x, y, w, h float32, fill color.Color) *canvas.Rectangle {
	r := canvas.NewRectangle(fill)
	r.Resize(fyne.NewSize(w, h))
	r.Move(fyne.NewPos(x, y))
	return r
}

func TestScenePaintsOnlyWhatDiffers(t *testing.T) {
	s := newTestScene()
	back := box(0, 0, 1000, 800, color.NRGBA{A: 255})
	dot := box(100, 100, 10, 10, color.White)
	text := canvas.NewText("hello", color.White)
	text.TextSize = 14
	text.Resize(fyne.NewSize(60, 20))
	text.Move(fyne.NewPos(300, 500))
	if s.paint(back, dot, text) {
		t.Fatal("the first frame is painted whole")
	}
	if !s.paint(back, dot, text) || len(s.areas) != 0 {
		t.Fatalf("nothing differs: %v", s.areas)
	}
	dot.Move(fyne.NewPos(400, 100)) // a layout moves it away and back
	dot.Move(fyne.NewPos(100, 100))
	if !s.paint(back, dot, text) || len(s.areas) != 0 {
		t.Fatalf("moved back: %v", s.areas)
	}

	covers := func(what string, x, y float32) {
		t.Helper()
		for _, a := range s.areas {
			if x >= a.pos.X && x <= a.pos.X+a.size.Width && y >= a.pos.Y && y <= a.pos.Y+a.size.Height {
				return
			}
		}
		t.Fatalf("%s: nothing painted at %v,%v: %v", what, x, y, s.areas)
	}
	dot.Move(fyne.NewPos(200, 300))
	if !s.paint(back, dot, text) {
		t.Fatal("a dot moved: painted in part")
	}
	covers("where it was", 105, 105)
	covers("where it is", 205, 305)

	dot.FillColor = color.Black // without a refresh: any frame shows it
	if !s.paint(back, dot, text) {
		t.Fatal("a dot recoloured: painted in part")
	}
	covers("recoloured", 205, 305)
	text.Text = "hello world, longer"
	if !s.paint(back, dot, text) {
		t.Fatal("a line changed: painted in part")
	}
	covers("the line's new end", 420, 510)
	if !s.paint(back, text) {
		t.Fatal("a dot removed: painted in part")
	}
	covers("where it was", 205, 305)
	if s.paint(text, back) {
		t.Fatal("another order is painted whole")
	}
	s.paint(back, text)
	back.FillColor = color.NRGBA{R: 1, A: 255}
	if s.paint(back, text) {
		t.Fatal("the background changed: painted whole")
	}
	s.valid = false
	if s.paint(back, text) {
		t.Fatal("asked whole")
	}
}

func TestScenePaintsAnImageWithoutItsTexture(t *testing.T) {
	s := newTestScene()
	img := canvas.NewImageFromImage(image.NewNRGBA(image.Rect(0, 0, 4, 4)))
	img.Resize(fyne.NewSize(20, 20))
	s.paint(img)
	if !s.paint(img) || len(s.areas) != 1 {
		t.Fatal("a refreshed image has no texture: it is painted again")
	}
}

func TestSceneCovers(t *testing.T) {
	s := newTestScene()
	back, under := box(0, 0, 1000, 800, color.White), box(100, 100, 50, 50, color.White)
	edge := box(98, 100, 50, 50, color.White)
	page := box(90, 90, 600, 600, color.White)
	hidden := func() (out []bool) {
		for _, item := range s.now {
			out = append(out, item.hidden)
		}
		return out
	}
	s.paint(back, under, edge, page)
	if got := hidden(); got[0] || !got[1] || !got[2] || got[3] {
		t.Fatalf("under an opaque page: %v", got)
	}
	edge.Move(fyne.NewPos(91, 100)) // its margin reaches past the page
	page.FillColor = color.NRGBA{R: 255, A: 254}
	s.paint(back, under, page)
	if got := hidden(); got[1] {
		t.Fatal("seen through a page that is not opaque")
	}
	page.FillColor, page.CornerRadius = color.White, 8
	s.paint(back, under, page)
	if got := hidden(); got[1] {
		t.Fatal("a rounded page does not cover its corners")
	}
	page.CornerRadius = 0
	s.paint(back, edge, page)
	if got := hidden(); got[1] {
		t.Fatal("at the page's edge")
	}
	clip := (*internal.ClipItem)(nil).Intersect(fyne.NewPos(0, 0), fyne.NewSize(1000, 110))
	s.begin(s.canvas)
	s.see(s.nodes[under], under.Position(), nil)
	s.see(s.nodes[page], page.Position(), clip)
	s.end()
	s.cover()
	if s.now[0].hidden {
		t.Fatal("a page clipped covers only within its clip")
	}
}

// At a scale that is not whole, an area ends in the middle of a pixel: it
// takes whole ones, with one more around.
func TestAreasAreWholePixels(t *testing.T) {
	s := &scene{size: fyne.NewSize(800, 600), scale: 1.25, texel: 1}
	s.differs(damageArea{fyne.NewPos(280, 46), fyne.NewSize(300.3, 20)})
	area := s.areas[0]
	for _, edge := range []float32{area.pos.X, area.pos.Y, area.pos.X + area.size.Width, area.pos.Y + area.size.Height} {
		if in := float64(edge * 1.25); math.Abs(in-math.Round(in)) > 0.001 {
			t.Errorf("an edge at %v, in a pixel", in)
		}
	}
	if area.pos.X > 280-0.8 || area.pos.Y > 46-0.8 || area.pos.X+area.size.Width < 580.3+0.8 || area.pos.Y+area.size.Height < 66+0.8 {
		t.Errorf("%v leaves out a pixel beside what changed", area)
	}
	s.areas = nil
	s.differs(damageArea{size: fyne.NewSize(10, 10)})
	if s.areas[0].pos != (fyne.Position{}) {
		t.Errorf("%v is out of the window", s.areas[0])
	}
}
