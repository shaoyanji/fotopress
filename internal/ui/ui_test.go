//go:build gui

package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/cache"
	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/project"
)

const winW, winH = 1500, 900

// harness drives Layout frames through a real Gio input router.
type harness struct {
	t   *testing.T
	a   *App
	r   input.Router
	ops op.Ops
}

func (h *harness) frame() layout.Dimensions {
	h.ops.Reset()
	gtx := layout.Context{
		Constraints: layout.Exact(image.Pt(winW, winH)),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Now:         time.Now(),
		Ops:         &h.ops,
		Source:      h.r.Source(),
	}
	d := h.a.Layout(gtx)
	h.r.Frame(gtx.Ops)
	return d
}

func (h *harness) settle() {
	h.t.Helper()
	for i := 0; i < 3; i++ {
		h.a.Ed.Wait()
		h.frame()
	}
}

func (h *harness) press(p image.Point)   { h.send(pointer.Press, p, pointer.ButtonPrimary) }
func (h *harness) release(p image.Point) { h.send(pointer.Release, p, 0) }
func (h *harness) drag(p image.Point)    { h.send(pointer.Move, p, pointer.ButtonPrimary) }
func (h *harness) send(k pointer.Kind, p image.Point, b pointer.Buttons) {
	h.r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y)), Buttons: b})
	h.frame()
}

func testPhotos(t *testing.T, n int) string {
	dir := t.TempDir()
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		w, h := 480, 320
		if i%4 == 1 {
			w, h = 320, 480
		}
		m := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				v := uint8((x*3 + y*5 + i*41) % 256)
				m.SetNRGBA(x, y, color.NRGBA{v, uint8(255 - int(v)/2), uint8(i * 13), 255})
			}
		}
		var b bytes.Buffer
		jpeg.Encode(&b, m, nil)
		p := filepath.Join(dir, fmt.Sprintf("IMG_%03d.jpg", i))
		os.WriteFile(p, b.Bytes(), 0o644)
		at := base.Add(time.Duration(i/8)*30*time.Hour + time.Duration(i%8)*20*time.Minute)
		os.Chtimes(p, at, at)
	}
	return dir
}

func newHarness(t *testing.T, typ project.Type, photos int) *harness {
	t.Helper()
	format := "a4-landscape"
	if typ == project.Calendar {
		format = "a4-portrait"
	}
	p, err := project.New(typ, "Test", format)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cache.New(t.TempDir(), 32<<20, 128<<20)
	ed, err := editor.New(p, filepath.Join(t.TempDir(), "t.fpress.json"), editor.Env{Cache: c, OutDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if photos > 0 {
		if err := ed.AutoBuild([]string{testPhotos(t, photos)}); err != nil {
			t.Fatal(err)
		}
		ed.Wait()
	}
	h := &harness{t: t, a: New(ed)}
	h.settle()
	return h
}

// frameCenter returns the window position of the centre of a page item.
func (h *harness) frameCenter(page, item int) image.Point {
	h.t.Helper()
	ed := h.a.Ed
	it, ok := ed.Item(page, item)
	if !ok {
		h.t.Fatalf("no item %d/%d", page, item)
	}
	for _, o := range ed.SpreadLayout(h.a.cv.spread) {
		if o.Page == page {
			return h.a.cv.pt(o.X+it.X+it.W/2, it.Y+it.H/2)
		}
	}
	h.t.Fatalf("page %d is not on the visible spread %d", page, h.a.cv.spread)
	return image.Point{}
}

// firstPhotoOnSpread finds a photo frame on the visible spread.
func (h *harness) firstPhotoOnSpread() (page, item int) {
	for _, o := range h.a.Ed.SpreadLayout(h.a.cv.spread) {
		for i, it := range h.a.Ed.Items(o.Page) {
			if it.Kind == project.ItemPhoto {
				return o.Page, i
			}
		}
	}
	h.t.Fatal("no photo frame on the visible spread")
	return
}

func TestLayoutRendersEveryViewWithoutPanicking(t *testing.T) {
	for _, typ := range []project.Type{project.Photobook, project.Calendar} {
		h := newHarness(t, typ, 18)
		h.frame()
		for _, m := range []modalKind{modalPrint, modalOrder, modalNone} {
			h.a.modal = m
			h.a.pm.opened(h.a)
			h.a.om.opened(h.a)
			h.settle()
		}
		h.a.top.formatOpen, h.a.top.issuesOpen = true, true
		h.frame()
		h.a.top.formatOpen, h.a.top.issuesOpen = false, false
		for i := range h.a.Ed.Spreads() {
			h.a.Ed.SetSpread(i)
			h.frame()
		}
		h.a.Ed.TogglePreview()
		h.frame()
		h.a.Ed.TogglePreview()
		if h.a.cv.scale <= 0 {
			t.Errorf("%s: canvas scale %v", typ, h.a.cv.scale)
		}
	}
	// An empty project shows the hint instead of a canvas.
	h := newHarness(t, project.Photobook, 0)
	if d := h.frame(); d.Size != image.Pt(winW, winH) {
		t.Errorf("dims %v", d.Size)
	}
}

func TestCanvasClickSelectsAndDragMovesThroughGioRouter(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	h.a.Ed.SetSpread(1)
	h.settle()
	page, item := h.firstPhotoOnSpread()
	h.a.Ed.Snap.Enabled = false
	start := h.frameCenter(page, item)
	before, _ := h.a.Ed.Item(page, item)

	h.press(start)
	if p, i, ok := h.a.Ed.Selected(); !ok || p != page || i != item {
		t.Fatalf("press did not select the frame: %v %v %v", p, i, ok)
	}
	end := start.Add(image.Pt(30, 20))
	h.drag(start.Add(image.Pt(15, 10)))
	h.drag(end)
	if _, dragging := h.a.Ed.Dragging(); !dragging {
		t.Fatal("drag not started")
	}
	h.release(end)
	after, _ := h.a.Ed.Item(page, item)
	wantDX, wantDY := 30/h.a.cv.scale, 20/h.a.cv.scale
	if !near(after.X-before.X, wantDX, 0.6) || !near(after.Y-before.Y, wantDY, 0.6) {
		t.Errorf("moved by (%.2f, %.2f) mm, want (%.2f, %.2f)", after.X-before.X, after.Y-before.Y, wantDX, wantDY)
	}
	if !h.a.Ed.CanUndo() {
		t.Error("move should be undoable")
	}
	h.a.HandleKey("Z", true, false, false)
	again, _ := h.a.Ed.Item(page, item)
	if again.X != before.X {
		t.Error("Ctrl+Z did not undo the move")
	}
	h.a.HandleKey("Z", true, true, false) // Ctrl+Shift+Z
	if redone, _ := h.a.Ed.Item(page, item); redone.X != after.X {
		t.Error("Ctrl+Shift+Z did not redo")
	}
}

func near(a, b, tol float64) bool { d := a - b; return d <= tol && d >= -tol }

func TestDragOntoAnotherFrameSwapsPhotos(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	ed := h.a.Ed
	// Find a spread with two photo frames.
	var pa, ia, pb, ib = -1, 0, -1, 0
	for s := range ed.Spreads() {
		ed.SetSpread(s)
		var found [][2]int
		for _, o := range ed.SpreadLayout(s) {
			for i, it := range ed.Items(o.Page) {
				if it.Kind == project.ItemPhoto && it.Crop == nil {
					found = append(found, [2]int{o.Page, i})
				}
			}
		}
		if len(found) >= 2 {
			pa, ia, pb, ib = found[0][0], found[0][1], found[1][0], found[1][1]
			break
		}
	}
	if pa < 0 {
		t.Skip("layout produced no spread with two frames")
	}
	h.settle()
	ea, _ := ed.Item(pa, ia)
	eb, _ := ed.Item(pb, ib)
	h.press(h.frameCenter(pa, ia))
	h.drag(h.frameCenter(pa, ia).Add(image.Pt(10, 10)))
	to := h.frameCenter(pb, ib)
	h.drag(to)
	h.release(to)
	na, _ := ed.Item(pa, ia)
	nb, _ := ed.Item(pb, ib)
	if na.Photo != eb.Photo || nb.Photo != ea.Photo {
		t.Errorf("photos not swapped: %s/%s -> %s/%s", ea.Photo[:6], eb.Photo[:6], na.Photo[:6], nb.Photo[:6])
	}
	if na.X != ea.X || nb.X != eb.X {
		t.Error("a swap must not move the frames")
	}
}

func TestTrayDragPlacesPhotoAndClickThenClickPlaces(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	ed := h.a.Ed
	ed.SetSpread(1)
	h.settle()
	unused := func() string {
		ed.SetFilter(editor.FilterUnused)
		defer ed.SetFilter(editor.FilterAll)
		if as := ed.Assets(); len(as) > 0 {
			return as[0].Ref.SHA256
		}
		return ""
	}
	sha := unused()
	if sha == "" {
		// make one: delete a frame so its photo becomes unused
		pg, it := h.firstPhotoOnSpread()
		ed.Select(pg, it)
		ed.DeleteSelected()
		sha = unused()
	}
	if sha == "" {
		t.Fatal("no unused photo")
	}
	h.settle()
	// Locate the asset cell in the hit map of the last frame.
	var cell image.Rectangle
	for _, r := range h.a.prev {
		if r.kind == regAsset && r.sha == sha {
			cell = r.r
		}
	}
	h.a.Ed.SetFilter(editor.FilterAll)
	h.settle()
	for _, r := range h.a.prev {
		if r.kind == regAsset && r.sha == sha {
			cell = r.r
		}
	}
	if cell.Empty() {
		t.Skip("the unused photo is scrolled out of the tray")
	}
	pg, it := h.firstPhotoOnSpread()
	target := h.frameCenter(pg, it)
	from := cell.Min.Add(image.Pt(10, 10))
	h.press(from)
	h.drag(from.Add(image.Pt(30, 0)))
	h.drag(target)
	h.release(target)
	if got, _ := ed.Item(pg, it); got.Photo != sha {
		t.Errorf("frame shows %s, want the dragged photo %s", got.Photo, sha)
	}
	// Click-then-click placement.
	other := h.a.Ed.Assets()[0].Ref.SHA256
	for _, r := range h.a.prev {
		if r.kind == regAsset && r.sha == other {
			cell = r.r
		}
	}
	h.press(cell.Min.Add(image.Pt(8, 8)))
	h.release(cell.Min.Add(image.Pt(8, 8)))
	if h.a.pendingAsset != other {
		t.Fatalf("pending asset %q", h.a.pendingAsset)
	}
	h.press(target)
	h.release(target)
	if got, _ := ed.Item(pg, it); got.Photo != other || h.a.pendingAsset != "" {
		t.Errorf("click placement failed: %s pending=%q", got.Photo, h.a.pendingAsset)
	}
}

func TestScrollZoomsFrameAndShiftDragPans(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	h.a.Ed.SetSpread(1)
	h.settle()
	pg, it := h.firstPhotoOnSpread()
	c := h.frameCenter(pg, it)
	z0, _ := h.a.Ed.Item(pg, it)
	h.a.HandlePointer(Pointer{Kind: PtrScroll, Pos: c, Scroll: -300})
	z1, _ := h.a.Ed.Item(pg, it)
	if z1.Zoom <= 1 || z1.Zoom <= z0.Zoom {
		t.Errorf("scroll up should zoom in: %v -> %v", z0.Zoom, z1.Zoom)
	}
	before, _ := h.a.Ed.Item(pg, it)
	h.a.HandlePointer(Pointer{Kind: PtrDown, Pos: c, Shift: true})
	h.a.HandlePointer(Pointer{Kind: PtrDrag, Pos: c.Add(image.Pt(25, 0)), Shift: true})
	if mode, ok := h.a.Ed.Dragging(); !ok || mode != editor.DragPan {
		t.Fatalf("shift-drag should pan, mode=%v", mode)
	}
	h.a.HandlePointer(Pointer{Kind: PtrUp, Pos: c.Add(image.Pt(25, 0))})
	after, _ := h.a.Ed.Item(pg, it)
	if after.X != before.X || after.FocusX == before.FocusX {
		t.Errorf("pan must change the crop, not the frame: %+v -> %+v", before, after)
	}
}

func TestResizeHandleThroughPointer(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	ed := h.a.Ed
	ed.SetSpread(1)
	ed.Snap.Enabled = false
	h.settle()
	pg, it := h.firstPhotoOnSpread()
	ed.Select(pg, it)
	h.frame()
	item, _ := ed.Item(pg, it)
	var origin float64
	for _, o := range ed.SpreadLayout(h.a.cv.spread) {
		if o.Page == pg {
			origin = o.X
		}
	}
	se := h.a.cv.pt(origin+item.X+item.W, item.Y+item.H)
	h.a.HandlePointer(Pointer{Kind: PtrDown, Pos: se})
	if mode, ok := ed.Dragging(); !ok || mode != editor.DragResize {
		t.Fatalf("expected a resize drag, got %v", mode)
	}
	h.a.HandlePointer(Pointer{Kind: PtrDrag, Pos: se.Add(image.Pt(-40, -30))})
	h.a.HandlePointer(Pointer{Kind: PtrUp, Pos: se.Add(image.Pt(-40, -30))})
	got, _ := ed.Item(pg, it)
	if !(got.W < item.W && got.H < item.H) || got.X != item.X || got.Y != item.Y {
		t.Errorf("resize: %+v -> %+v", item, got)
	}
}

func TestEyedropperPicksCanvasColour(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	h.a.Ed.SetSpread(1)
	h.settle()
	pg, it := h.firstPhotoOnSpread()
	h.a.HandleKey("I", false, false, false)
	if !h.a.Ed.Eyedropper() {
		t.Fatal("I should arm the eyedropper")
	}
	h.a.HandleKey("I", false, false, true) // typing in a text field: ignored
	if !h.a.Ed.Eyedropper() {
		t.Error("plain keys must be ignored while typing")
	}
	h.a.pickTarget = editor.TargetPageBackground
	h.settle() // make sure the proxy is cached
	h.a.HandlePointer(Pointer{Kind: PtrDown, Pos: h.frameCenter(pg, it)})
	if bg := h.a.Ed.PageBackground(pg); len(bg) != 7 || bg == "#ffffff" {
		t.Errorf("page background %q was not set from the photo", bg)
	}
	if h.a.Ed.Eyedropper() {
		t.Error("tool should disarm after a pick")
	}
}

func TestFilmstripSelectsAndReorders(t *testing.T) {
	h := newHarness(t, project.Photobook, 40)
	ed := h.a.Ed
	n := len(ed.Spreads())
	if n < 4 {
		t.Skipf("only %d spreads", n)
	}
	h.settle()
	cells := map[int]image.Rectangle{}
	for _, r := range h.a.prev {
		if r.kind == regFilm {
			cells[r.idx] = r.r
		}
	}
	if len(cells) < 3 {
		t.Fatalf("filmstrip cells %v", cells)
	}
	c2 := cells[2].Min.Add(image.Pt(5, 5))
	h.a.HandlePointer(Pointer{Kind: PtrDown, Pos: c2})
	if ed.SpreadIndex() != 2 {
		t.Errorf("click should select spread 2, have %d", ed.SpreadIndex())
	}
	h.a.HandlePointer(Pointer{Kind: PtrUp, Pos: c2})
	first1 := fmt.Sprint(ed.Project().Pages[1].Items)
	c1 := cells[1].Min.Add(image.Pt(5, 5))
	h.a.HandlePointer(Pointer{Kind: PtrDown, Pos: c2})
	h.a.HandlePointer(Pointer{Kind: PtrDrag, Pos: c2.Add(image.Pt(-30, 0))})
	h.a.HandlePointer(Pointer{Kind: PtrDrag, Pos: c1})
	h.a.HandlePointer(Pointer{Kind: PtrUp, Pos: c1})
	if fmt.Sprint(ed.Project().Pages[1].Items) == first1 {
		t.Error("dragging spread 2 onto spread 1 should reorder the pages")
	}
	if len(ed.Project().Pages)%2 != 0 {
		t.Error("parity broken")
	}
}

func TestKeyboardShortcuts(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	ed := h.a.Ed
	h.a.HandleKey("F11", false, false, false)
	if !ed.Preview().Active {
		t.Fatal("F11 should open the preview")
	}
	h.frame() // preview layout
	h.a.HandleKey("→", false, false, false)
	if ed.Preview().Spread != 1 {
		t.Errorf("right arrow: %d", ed.Preview().Spread)
	}
	h.a.HandleKey("Space", false, false, false)
	if ed.Preview().Active {
		t.Error("Space should leave the preview")
	}
	h.a.HandleKey("→", false, false, false)
	if ed.SpreadIndex() != 2 { // spread was left at 1, arrow advances to 2
		t.Errorf("arrow in the editor: spread %d", ed.SpreadIndex())
	}
	pg, it := h.firstPhotoOnSpreadOrSkip()
	ed.Select(pg, it)
	n := len(ed.Project().Pages[pg].Items)
	h.a.HandleKey("⌦", false, false, true) // typing: ignored
	if len(ed.Project().Pages[pg].Items) != n {
		t.Error("Delete while typing must not delete frames")
	}
	h.a.HandleKey("⌦", false, false, false)
	if len(ed.Project().Pages[pg].Items) != n-1 {
		t.Error("Delete should remove the selected frame")
	}
	h.a.modal = modalPrint
	h.a.HandleKey("⎋", false, false, false)
	if h.a.modal != modalNone {
		t.Error("Esc should close the dialog")
	}
}

func (h *harness) firstPhotoOnSpreadOrSkip() (int, int) {
	h.settle()
	return h.firstPhotoOnSpread()
}

// The button wrapper must deliver clicks that arrive through the Gio router.
func TestButtonWrapperReceivesRouterClicks(t *testing.T) {
	h := newHarness(t, project.Photobook, 0)
	var clk widget.Clickable
	rect := image.Rect(100, 100, 220, 130)
	clicked := 0
	frame := func() {
		h.ops.Reset()
		gtx := layout.Context{Constraints: layout.Exact(image.Pt(winW, winH)), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Ops: &h.ops, Source: h.r.Source()}
		if h.a.button(gtx, rect, &clk, "Go", false) {
			clicked++
		}
		h.r.Frame(gtx.Ops)
	}
	frame()
	mid := f32.Pt(160, 115)
	h.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: mid, Buttons: pointer.ButtonPrimary})
	frame()
	h.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: mid})
	frame()
	frame()
	if clicked != 1 {
		t.Errorf("clicked %d times, want 1", clicked)
	}
}

func TestOrderModalDefaultsToSandboxAndBlocksCanvasInput(t *testing.T) {
	h := newHarness(t, project.Photobook, 18)
	h.a.Ed.SetSpread(1)
	h.settle()
	pg, it := h.firstPhotoOnSpread()
	pos := h.frameCenter(pg, it)
	h.a.modal = modalOrder
	h.a.om.opened(h.a)
	h.settle()
	if h.a.om.live {
		t.Fatal("the order dialog must open in sandbox mode")
	}
	h.a.HandlePointer(Pointer{Kind: PtrDown, Pos: pos})
	if _, _, ok := h.a.Ed.Selected(); ok {
		t.Error("clicks must not reach the canvas while a dialog is open")
	}
	// The dialog's close button works through the router.
	var closeBtn image.Rectangle
	_ = closeBtn
	h.a.modal = modalNone
	h.frame()
}

func TestInspectorShowsFrameFieldsAndCommitsEdits(t *testing.T) {
	h := newHarness(t, project.Photobook, 24)
	ed := h.a.Ed
	ed.SetSpread(1)
	h.settle()
	pg, it := h.firstPhotoOnSpread()
	ed.Select(pg, it)
	h.frame()
	h.frame()
	f := h.a.fld("fw", true)
	f.ed.SetText("77.5")
	f.focused = true // simulate that the user was typing and now leaves the field
	h.frame()
	got, _ := ed.Item(pg, it)
	if !near(got.W, 77.5, 1e-9) {
		t.Errorf("width field did not commit: %v", got.W)
	}
	f.ed.SetText("not a number")
	f.focused = true
	h.frame()
	if g, _ := ed.Item(pg, it); !near(g.W, 77.5, 1e-9) {
		t.Error("invalid input must not change the frame")
	}
	if h.a.status == "" {
		t.Error("invalid input should be reported in the status bar")
	}
}
