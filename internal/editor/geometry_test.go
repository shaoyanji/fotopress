package editor

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/project"
)

func TestHitAndSelection(t *testing.T) {
	e := bookEditor(t)
	if got := e.Hit(1, 20, 20); got != 0 {
		t.Errorf("hit=%d want 0", got)
	}
	if got := e.Hit(1, 200, 20); got != 1 {
		t.Errorf("hit=%d want 1", got)
	}
	if got := e.Hit(1, 145, 20); got != -1 { // between the frames
		t.Errorf("hit=%d want -1", got)
	}
	// Overlap: the later (upper) frame wins.
	e.edit("overlap", func(p *project.Project) error {
		p.Pages[1].Items[1].X = 100
		return nil
	})
	if got := e.Hit(1, 120, 20); got != 1 {
		t.Errorf("topmost = %d, want 1", got)
	}
	if got := e.HitPhoto(1, 120, 20, 1); got != 0 {
		t.Errorf("skip: %d", got)
	}
	if err := e.Select(1, 1); err != nil {
		t.Fatal(err)
	}
	if pg, it, ok := e.Selected(); !ok || pg != 1 || it != 1 {
		t.Error("selection lost")
	}
	if err := e.Select(1, 9); err == nil {
		t.Error("invalid selection accepted")
	}
	if err := e.DeleteSelected(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := e.Selected(); ok || len(e.Project().Pages[1].Items) != 1 {
		t.Error("delete did not clear the selection")
	}
	if e.Used("sha002") {
		t.Error("deleted frame's photo should be unused")
	}
	e.Undo()
	if len(e.Project().Pages[1].Items) != 2 {
		t.Error("undo of delete failed")
	}
	// Background rects only win when nothing else is hit.
	e.edit("bg", func(p *project.Project) error {
		p.Pages[3].Items = []project.Item{{Kind: project.ItemRect, X: -3, Y: -3, W: 303, H: 216, Color: "#eee"}, {Kind: project.ItemText, X: 10, Y: 10, W: 50, H: 10, Text: "x"}}
		return nil
	})
	if e.Hit(3, 20, 15) != 1 || e.Hit(3, 200, 150) != 0 {
		t.Error("background handling")
	}
}

func TestMoveCommitsOneUndoStep(t *testing.T) {
	e := bookEditor(t)
	e.Snap.Enabled = false
	if err := e.BeginMove(0, 0, 50, 50); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 10; i++ { // many intermediate updates
		e.UpdateDrag(50+float64(i)*3, 50+float64(i), false)
	}
	// While dragging the project is untouched but the draft is visible.
	if it := e.Project().Pages[0].Items[0]; it.X != 20 {
		t.Errorf("project modified mid-drag: %+v", it)
	}
	if it, _ := e.Item(0, 0); !near(it.X, 50, 1e-9) || !near(it.Y, 20, 1e-9) {
		t.Errorf("draft %+v", it)
	}
	v := e.Version()
	if err := e.EndDrag(true); err != nil {
		t.Fatal(err)
	}
	if e.Version() != v+1 {
		t.Error("exactly one edit expected")
	}
	if it := e.Project().Pages[0].Items[0]; !near(it.X, 50, 1e-9) || !near(it.Y, 20, 1e-9) {
		t.Errorf("committed %+v", it)
	}
	if _, err := e.Undo(); err != nil || e.Project().Pages[0].Items[0].X != 20 {
		t.Error("one undo must restore the original position")
	}
	// Cancel leaves everything as is.
	_ = e.BeginMove(0, 0, 0, 0)
	e.UpdateDrag(40, 40, false)
	_ = e.EndDrag(false)
	if e.Project().Pages[0].Items[0].X != 20 || e.CanRedo() == false {
		t.Error("cancelled drag changed the project")
	}
	if _, ok := e.Dragging(); ok {
		t.Error("still dragging")
	}
	if err := e.BeginMove(0, 7, 0, 0); err == nil {
		t.Error("bad item accepted")
	}
	_ = e.BeginMove(0, 0, 0, 0)
	if err := e.BeginMove(0, 0, 0, 0); err == nil {
		t.Error("second concurrent drag accepted")
	}
	e.EndDrag(false)
}

func TestSnapToGridPageItemsAndGuides(t *testing.T) {
	e := bookEditor(t)
	e.Snap = DefaultSnap()
	e.Snap.GridMM = 5
	// Frame on page 0 starts at (20,10) size 100x80. Drag by (+1.0, +0.8): grid at 5 mm pulls x to 20 and y to 10.
	_ = e.BeginMove(0, 0, 0, 0)
	e.UpdateDrag(1.0, 0.8, true)
	it, _ := e.Item(0, 0)
	if !near(it.X, 20, 1e-9) || !near(it.Y, 10, 1e-9) {
		t.Errorf("grid snap: %+v", it)
	}
	if g := e.Guides(); len(g) != 2 {
		t.Errorf("guides %+v", g)
	}
	// Near the left page edge: x=0.9 snaps to the trim line (0), shown as a "page" guide.
	e.UpdateDrag(-19.1, 0, true)
	it, _ = e.Item(0, 0)
	if !near(it.X, 0, 1e-9) {
		t.Errorf("page edge snap: %+v", it)
	}
	foundPage := false
	for _, g := range e.Guides() {
		if g.Vertical && near(g.Pos, 0, 1e-9) && g.Kind == "page" {
			foundPage = true
		}
	}
	if !foundPage {
		t.Errorf("guides %+v", e.Guides())
	}
	// Right edge of the frame to the page centre line (148.5).
	e.UpdateDrag(48.5-0.7, 0, true) // frame right edge at 20+100+47.8 = 167.8? use explicit calc below
	e.EndDrag(false)

	// Align to another frame: on page 1 drag frame 1 so its left edge nears frame 0's right edge (140).
	e.Snap.GridMM = 0
	_ = e.BeginMove(1, 1, 0, 0)
	e.UpdateDrag(-9.2, 0, true) // left edge 150-9.2 = 140.8 -> snaps to 140
	it, _ = e.Item(1, 1)
	if !near(it.X, 140, 1e-9) {
		t.Errorf("item snap: %+v", it)
	}
	// Too far to snap: stays where the pointer put it.
	e.UpdateDrag(-5, 0, true)
	it, _ = e.Item(1, 1)
	if !near(it.X, 145, 1e-9) {
		t.Errorf("no snap expected: %+v", it)
	}
	// Snapping can be disabled by the tool or per-gesture.
	e.UpdateDrag(-9.2, 0, false)
	if it, _ = e.Item(1, 1); !near(it.X, 140.8, 1e-9) {
		t.Errorf("snap=false ignored: %+v", it)
	}
	e.Snap.Enabled = false
	e.UpdateDrag(-9.2, 0, true)
	if it, _ = e.Item(1, 1); !near(it.X, 140.8, 1e-9) || len(e.Guides()) != 0 {
		t.Errorf("disabled snap moved the frame: %+v", it)
	}
	e.EndDrag(false)
}

func TestResizeHandlesMinSizeAndSnap(t *testing.T) {
	e := bookEditor(t)
	e.Snap.Enabled = false
	// Frame (20,10,100,80): handle positions.
	if h, ok := e.HandleAt(0, 0, 120.5, 90.4, 2); !ok || h != HandleSE {
		t.Errorf("SE handle: %v %v", h, ok)
	}
	if h, ok := e.HandleAt(0, 0, 70, 10, 2); !ok || h != HandleN {
		t.Errorf("N handle: %v %v", h, ok)
	}
	if _, ok := e.HandleAt(0, 0, 70, 50, 2); ok {
		t.Error("centre is not a handle")
	}
	_ = e.BeginResize(0, 0, HandleSE, 120, 90)
	e.UpdateDrag(150, 100, false)
	it, _ := e.Item(0, 0)
	if it.X != 20 || it.Y != 10 || !near(it.W, 130, 1e-9) || !near(it.H, 90, 1e-9) {
		t.Errorf("SE resize %+v", it)
	}
	e.EndDrag(true)
	// NW handle drags the origin; minimum size clamps against the opposite edge.
	_ = e.BeginResize(0, 0, HandleNW, 20, 10)
	e.UpdateDrag(500, 500, false)
	it, _ = e.Item(0, 0)
	if !near(it.W, MinFrameMM, 1e-9) || !near(it.H, MinFrameMM, 1e-9) || !near(it.X+it.W, 150, 1e-9) || !near(it.Y+it.H, 100, 1e-9) {
		t.Errorf("min size: %+v", it)
	}
	e.EndDrag(false)
	// Edge handles only change one dimension.
	_ = e.BeginResize(0, 0, HandleE, 120, 50)
	e.UpdateDrag(130, 999, false)
	it, _ = e.Item(0, 0)
	if !near(it.W, 140, 1e-9) || it.H != 90 || it.Y != 10 { // the committed SE resize made it 130 x 90
		t.Errorf("E resize %+v", it)
	}
	e.EndDrag(false)
	// Snap pulls the dragged edge to the page's trim line.
	e.Snap = DefaultSnap()
	e.Snap.GridMM = 0
	_ = e.BeginResize(0, 0, HandleE, 120, 50)
	e.UpdateDrag(120+(297-150)-0.8, 50, true) // right edge starts at 150
	it, _ = e.Item(0, 0)
	if !near(it.X+it.W, 297, 1e-9) {
		t.Errorf("edge should snap to the trim: right=%v", it.X+it.W)
	}
	e.EndDrag(true)
	if err := e.BeginResize(0, 0, HandleNone, 0, 0); err == nil {
		t.Error("no-handle resize accepted")
	}
}

func TestNumericFrameAndOpacityValidation(t *testing.T) {
	e := bookEditor(t)
	if err := e.SetFrame(0, 0, 5, 6, 70, 40); err != nil {
		t.Fatal(err)
	}
	if it := e.Project().Pages[0].Items[0]; it.X != 5 || it.Y != 6 || it.W != 70 || it.H != 40 {
		t.Errorf("%+v", it)
	}
	for _, bad := range [][4]float64{{0, 0, 0, 10}, {0, 0, 10, 0.5}, {math.NaN(), 0, 10, 10}, {math.Inf(1), 0, 10, 10}} {
		if err := e.SetFrame(0, 0, bad[0], bad[1], bad[2], bad[3]); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	e.SetOpacity(0, 0, 3)
	if e.Project().Pages[0].Items[0].Opacity != 1 {
		t.Error("opacity not clamped")
	}
	e.SetOpacity(0, 0, -1)
	if e.Project().Pages[0].Items[0].Opacity != 0 {
		t.Error("opacity not clamped")
	}
	e.SetBorder(0, 0, 500, "#ff0000")
	if it := e.Project().Pages[0].Items[0]; it.BorderMM > 20 || it.BorderColor != "#ff0000" {
		t.Errorf("border %+v", it)
	}
}

func TestPanZoomClampingProperty(t *testing.T) {
	e := bookEditor(t)
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 400; i++ {
		var err error
		switch rng.Intn(3) {
		case 0:
			err = e.PanBy(0, 0, (rng.Float64()-0.5)*400, (rng.Float64()-0.5)*400)
		case 1:
			err = e.ZoomAt(0, 0, 20+rng.Float64()*100, 10+rng.Float64()*80, 0.5+rng.Float64()*1.5)
		default:
			e.edit("crop", func(p *project.Project) error { // switch between cover-fit and explicit crops
				it := &p.Pages[0].Items[0]
				if it.Crop == nil {
					it.Crop = &project.Crop{X: 0.1, Y: 0.1, W: 0.5, H: 0.4}
				} else {
					it.Crop = nil
				}
				return nil
			})
		}
		if err != nil {
			t.Fatal(err)
		}
		it := e.Project().Pages[0].Items[0]
		c := it.ResolveCrop(6000, 4000)
		if c.X < -1e-9 || c.Y < -1e-9 || c.X+c.W > 1+1e-9 || c.Y+c.H > 1+1e-9 || c.W <= 0 || c.H <= 0 {
			t.Fatalf("step %d: crop escaped the image: %+v (item %+v)", i, c, it)
		}
		if it.Crop == nil && (it.Zoom < 1 || it.Zoom > MaxZoom || math.Abs(it.FocusX) > 0.5+1e-9 || math.Abs(it.FocusY) > 0.5+1e-9) {
			t.Fatalf("step %d: zoom/focus out of range: %+v", i, it)
		}
	}
}

func TestZoomKeepsPointUnderCursorAndLimits(t *testing.T) {
	e := bookEditor(t)
	it := e.Project().Pages[0].Items[0] // frame (20,10,100,80), photo 3:2 in 1.25:1 frame
	before := it.ResolveCrop(6000, 4000)
	px, py := 90.0, 30.0
	u, v := (px-it.X)/it.W, (py-it.Y)/it.H
	sx, sy := before.X+u*before.W, before.Y+v*before.H
	if err := e.ZoomAt(0, 0, px, py, 2); err != nil {
		t.Fatal(err)
	}
	it = e.Project().Pages[0].Items[0]
	after := it.ResolveCrop(6000, 4000)
	if !near(it.Zoom, 2, 1e-9) || !near(after.W, before.W/2, 1e-9) {
		t.Fatalf("zoom %+v crop %+v", it, after)
	}
	if !near(after.X+u*after.W, sx, 1e-6) || !near(after.Y+v*after.H, sy, 1e-6) {
		t.Errorf("point moved: want (%v,%v) got (%v,%v)", sx, sy, after.X+u*after.W, after.Y+v*after.H)
	}
	// Zoom limits.
	for i := 0; i < 30; i++ {
		e.ZoomAt(0, 0, px, py, 3)
	}
	if z := e.Project().Pages[0].Items[0].Zoom; z != MaxZoom {
		t.Errorf("zoom %v want max %v", z, MaxZoom)
	}
	for i := 0; i < 30; i++ {
		e.ZoomAt(0, 0, px, py, 0.3)
	}
	if z := e.Project().Pages[0].Items[0].Zoom; z != 1 {
		t.Errorf("zoom %v want 1", z)
	}
	// Reset crop restores focus from the photo.
	e.edit("p", func(p *project.Project) error { p.Photos[0].FocusX = 0.2; return nil })
	e.PanBy(0, 0, 10, 10)
	if err := e.ResetCrop(0, 0); err != nil {
		t.Fatal(err)
	}
	if it := e.Project().Pages[0].Items[0]; it.Crop != nil || it.Zoom != 1 || it.FocusX != 0.2 {
		t.Errorf("%+v", it)
	}
	if err := e.ZoomAt(0, 5, 0, 0, 2); err == nil {
		t.Error("zoom on a missing item accepted")
	}
}

func TestPanFollowsPointerDirection(t *testing.T) {
	e := bookEditor(t)
	e.Snap.Enabled = false
	// Zoom in first so there is room to pan.
	e.ZoomAt(0, 0, 70, 50, 3)
	c0 := e.Project().Pages[0].Items[0].ResolveCrop(6000, 4000)
	_ = e.BeginPan(0, 0, 70, 50)
	e.UpdateDrag(80, 50, false) // drag the image 10 mm to the right
	_ = e.EndDrag(true)
	c1 := e.Project().Pages[0].Items[0].ResolveCrop(6000, 4000)
	if !(c1.X < c0.X) || !near(c1.W, c0.W, 1e-9) {
		t.Errorf("dragging right must reveal more of the left: %+v -> %+v", c0, c1)
	}
	if err := e.BeginPan(3, 0, 0, 0); err == nil {
		t.Error("pan of a missing item accepted")
	}
}

func TestZoomGestureIsOneUndoStep(t *testing.T) {
	e := bookEditor(t)
	for i := 0; i < 6; i++ {
		e.ZoomAt(0, 0, 70, 50, 1.2)
	}
	if e.Project().Pages[0].Items[0].Zoom < 2 {
		t.Fatal("zoom did not apply")
	}
	if _, err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	if z := e.Project().Pages[0].Items[0].Zoom; z != 1 {
		t.Errorf("one undo must undo the whole wheel gesture, zoom=%v", z)
	}
	// A pause longer than the coalescing window starts a new step.
	now := e.env.Now()
	e.env.Now = func() time.Time { return now }
	e.ZoomAt(0, 0, 70, 50, 1.5)
	now = now.Add(2 * time.Second)
	e.ZoomAt(0, 0, 70, 50, 1.5)
	e.Undo()
	if z := e.Project().Pages[0].Items[0].Zoom; !near(z, 1.5, 1e-9) {
		t.Errorf("zoom after one undo %v want 1.5", z)
	}
}

func TestFrameDPIBadge(t *testing.T) {
	e := bookEditor(t)
	dpi, sev, ok := e.FrameDPI(0, 0)
	if !ok || dpi < 250 || sev != 0 {
		t.Errorf("good dpi expected: %v %v", dpi, sev)
	}
	e.edit("lowres", func(p *project.Project) error { p.Photos[0].Width, p.Photos[0].Height = 1000, 667; return nil })
	if dpi, sev, _ = e.FrameDPI(0, 0); sev != project.Warning {
		t.Errorf("%.0f dpi should be amber", dpi)
	}
	e.edit("verylow", func(p *project.Project) error { p.Photos[0].Width, p.Photos[0].Height = 600, 400; return nil })
	if _, sev, _ = e.FrameDPI(0, 0); sev != project.Error {
		t.Error("expected red")
	}
	if _, _, ok := e.FrameDPI(0, 9); ok {
		t.Error("missing item")
	}
}
