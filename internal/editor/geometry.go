package editor

import (
	"errors"
	"math"
	"sort"

	"github.com/shaoyanji/fotopress/internal/project"
)

// SnapOptions configure magnetic snapping (all values in millimetres).
type SnapOptions struct {
	Enabled     bool
	GridMM      float64 // 0 disables grid lines
	ThresholdMM float64 // pull distance
	ToItems     bool    // align to edges/centres of other frames
	ToPage      bool    // trim, bleed, safe margin and centre lines
}

// DefaultSnap is the snapping used by new editors.
func DefaultSnap() SnapOptions {
	return SnapOptions{Enabled: true, GridMM: 5, ThresholdMM: 1.5, ToItems: true, ToPage: true}
}

// Guide is a snap line shown while dragging, in page mm coordinates.
type Guide struct {
	Vertical bool // true: a vertical line at x = Pos
	Pos      float64
	Kind     string // "grid", "page", "item"
}

// MinFrameMM is the smallest width/height a frame can be resized to.
const MinFrameMM = 3.0

// Hit returns the topmost item containing the point (page mm), or -1. Frames
// that fill the whole page including bleed (backgrounds) are only hit if
// nothing else is.
func (e *Editor) Hit(page int, x, y float64) int {
	items := e.Items(page)
	size, b := e.PageSize(), e.BleedMM()
	bg := -1
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if x < it.X || y < it.Y || x > it.X+it.W || y > it.Y+it.H {
			continue
		}
		if it.Kind == project.ItemRect && it.W >= size.W+2*b-0.01 && it.H >= size.H+2*b-0.01 {
			if bg < 0 {
				bg = i
			}
			continue
		}
		return i
	}
	return bg
}

// HitPhoto is like Hit but only returns photo frames, excluding skip.
func (e *Editor) HitPhoto(page int, x, y float64, skip int) int {
	items := e.Items(page)
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if i == skip || it.Kind != project.ItemPhoto {
			continue
		}
		if x >= it.X && y >= it.Y && x <= it.X+it.W && y <= it.Y+it.H {
			return i
		}
	}
	return -1
}

// Handle is a resize handle of a selected frame.
type Handle int

// Resize handles, clockwise from the top-left corner.
const (
	HandleNone Handle = iota
	HandleNW
	HandleN
	HandleNE
	HandleE
	HandleSE
	HandleS
	HandleSW
	HandleW
)

// HandleAt returns the handle of an item within tol mm of the point.
func (e *Editor) HandleAt(page, item int, x, y, tol float64) (Handle, bool) {
	it, ok := e.Item(page, item)
	if !ok {
		return HandleNone, false
	}
	cx, cy := it.X+it.W/2, it.Y+it.H/2
	pts := map[Handle][2]float64{
		HandleNW: {it.X, it.Y}, HandleN: {cx, it.Y}, HandleNE: {it.X + it.W, it.Y}, HandleE: {it.X + it.W, cy},
		HandleSE: {it.X + it.W, it.Y + it.H}, HandleS: {cx, it.Y + it.H}, HandleSW: {it.X, it.Y + it.H}, HandleW: {it.X, cy},
	}
	best, bestD := HandleNone, tol
	for h := HandleNW; h <= HandleW; h++ { // fixed order => deterministic ties
		p := pts[h]
		if d := math.Hypot(p[0]-x, p[1]-y); d <= bestD {
			best, bestD = h, d
		}
	}
	return best, best != HandleNone
}

// DragMode is the kind of direct manipulation in progress.
type DragMode int

const (
	DragNone DragMode = iota
	DragMove
	DragResize
	DragPan
)

type dragState struct {
	mode   DragMode
	page   int
	item   int
	handle Handle
	start  project.Item
	px, py float64 // pointer position at the start
	draft  project.Item
	guides []Guide
	moved  bool
}

// Dragging reports the current manipulation.
func (e *Editor) Dragging() (DragMode, bool) {
	if e.drag == nil {
		return DragNone, false
	}
	return e.drag.mode, true
}

// Guides returns the snap lines active during the current drag.
func (e *Editor) Guides() []Guide {
	if e.drag == nil {
		return nil
	}
	return append([]Guide(nil), e.drag.guides...)
}

func (e *Editor) begin(mode DragMode, page, item int, h Handle, x, y float64) error {
	if e.drag != nil {
		return errors.New("editor: a drag is already in progress")
	}
	if err := e.validItem(page, item); err != nil {
		return err
	}
	it := e.Project().Pages[page].Items[item]
	if mode == DragPan && it.Kind != project.ItemPhoto {
		return errors.New("editor: only photo frames can be panned")
	}
	e.drag = &dragState{mode: mode, page: page, item: item, handle: h, start: it, draft: it, px: x, py: y}
	e.sel = Selection{page, item}
	return nil
}

// BeginMove, BeginResize and BeginPan start a drag at pointer position (x, y)
// in the page's mm coordinates.
func (e *Editor) BeginMove(page, item int, x, y float64) error {
	return e.begin(DragMove, page, item, HandleNone, x, y)
}

// BeginResize starts resizing by a handle.
func (e *Editor) BeginResize(page, item int, h Handle, x, y float64) error {
	if h == HandleNone {
		return errors.New("editor: no handle")
	}
	return e.begin(DragResize, page, item, h, x, y)
}

// BeginPan starts panning the image inside a photo frame.
func (e *Editor) BeginPan(page, item int, x, y float64) error {
	return e.begin(DragPan, page, item, HandleNone, x, y)
}

// UpdateDrag moves the dragged item to the pointer position. Coordinates are
// in the mm system of the page the drag started on (they may lie outside it).
// With snap true (and snapping enabled) edges and centres are pulled to
// guides, which Guides then reports.
func (e *Editor) UpdateDrag(x, y float64, snap bool) {
	d := e.drag
	if d == nil {
		return
	}
	dx, dy := x-d.px, y-d.py
	if dx == 0 && dy == 0 && !d.moved {
		return
	}
	d.moved = true
	d.guides = d.guides[:0]
	it := d.start
	useSnap := snap && e.Snap.Enabled
	switch d.mode {
	case DragMove:
		it.X, it.Y = d.start.X+dx, d.start.Y+dy
		if useSnap {
			sx, sy, g := e.snapRect(d.page, d.item, it.X, it.Y, it.W, it.H, true, true, true, true, false)
			it.X, it.Y = it.X+sx, it.Y+sy
			d.guides = g
		}
	case DragResize:
		l, t, r, b := d.start.X, d.start.Y, d.start.X+d.start.W, d.start.Y+d.start.H
		switch d.handle {
		case HandleNW, HandleW, HandleSW:
			l += dx
		case HandleNE, HandleE, HandleSE:
			r += dx
		}
		switch d.handle {
		case HandleNW, HandleN, HandleNE:
			t += dy
		case HandleSW, HandleS, HandleSE:
			b += dy
		}
		if useSnap {
			movesL := d.handle == HandleNW || d.handle == HandleW || d.handle == HandleSW
			movesR := d.handle == HandleNE || d.handle == HandleE || d.handle == HandleSE
			movesT := d.handle == HandleNW || d.handle == HandleN || d.handle == HandleNE
			movesB := d.handle == HandleSW || d.handle == HandleS || d.handle == HandleSE
			sx, sy, g := e.snapRect(d.page, d.item, l, t, r-l, b-t, movesL, movesR, movesT, movesB, true)
			if movesL {
				l += sx
			} else if movesR {
				r += sx
			}
			if movesT {
				t += sy
			} else if movesB {
				b += sy
			}
			d.guides = g
		}
		if r-l < MinFrameMM {
			if d.handle == HandleNW || d.handle == HandleW || d.handle == HandleSW {
				l = r - MinFrameMM
			} else {
				r = l + MinFrameMM
			}
		}
		if b-t < MinFrameMM {
			if d.handle == HandleNW || d.handle == HandleN || d.handle == HandleNE {
				t = b - MinFrameMM
			} else {
				b = t + MinFrameMM
			}
		}
		it.X, it.Y, it.W, it.H = l, t, r-l, b-t
	case DragPan:
		if ref, ok := e.photoRef(it.Photo); ok {
			it = panItem(d.start, ref, dx, dy)
		}
	}
	d.draft = it
}

// EndDrag finishes the drag. With commit true the result becomes one undo
// step; otherwise the item snaps back.
func (e *Editor) EndDrag(commit bool) error {
	d := e.drag
	e.drag = nil
	if d == nil || !commit || !d.moved {
		return nil
	}
	name := map[DragMode]string{DragMove: "Move frame", DragResize: "Resize frame", DragPan: "Pan photo"}[d.mode]
	return e.edit(name, func(p *project.Project) error {
		if d.page >= len(p.Pages) || d.item >= len(p.Pages[d.page].Items) {
			return errors.New("editor: dragged item no longer exists")
		}
		p.Pages[d.page].Items[d.item] = d.draft
		return nil
	})
}

func (e *Editor) cancelDrag() { e.drag = nil }

// snapRect computes the offset that pulls a rectangle onto the nearest guide.
// The flags say which edges may snap; for moves all four are set and the
// centre lines are used too.
func (e *Editor) snapRect(page, self int, x, y, w, h float64, l, r, t, b, resize bool) (dx, dy float64, guides []Guide) {
	thr := e.Snap.ThresholdMM
	if thr <= 0 {
		thr = 1.5
	}
	size, bleed := e.PageSize(), e.BleedMM()
	var xs, ys []cand
	if e.Snap.ToPage {
		for _, v := range []float64{0, size.W, size.W / 2, -bleed, size.W + bleed, project.DefaultSafeMM, size.W - project.DefaultSafeMM} {
			xs = append(xs, cand{v, "page"})
		}
		for _, v := range []float64{0, size.H, size.H / 2, -bleed, size.H + bleed, project.DefaultSafeMM, size.H - project.DefaultSafeMM} {
			ys = append(ys, cand{v, "page"})
		}
	}
	if e.Snap.GridMM > 0 {
		g := e.Snap.GridMM
		for _, v := range []float64{x, x + w/2, x + w} {
			xs = append(xs, cand{math.Round(v/g) * g, "grid"})
		}
		for _, v := range []float64{y, y + h/2, y + h} {
			ys = append(ys, cand{math.Round(v/g) * g, "grid"})
		}
	}
	if e.Snap.ToItems {
		for i, o := range e.Project().Pages[page].Items {
			if i == self {
				continue
			}
			xs = append(xs, cand{o.X, "item"}, cand{o.X + o.W/2, "item"}, cand{o.X + o.W, "item"})
			ys = append(ys, cand{o.Y, "item"}, cand{o.Y + o.H/2, "item"}, cand{o.Y + o.H, "item"})
		}
	}
	var xe, ye []float64
	if l {
		xe = append(xe, x)
	}
	if r {
		xe = append(xe, x+w)
	}
	if t {
		ye = append(ye, y)
	}
	if b {
		ye = append(ye, y+h)
	}
	if !resize { // moving: centre lines count too
		xe = append(xe, x+w/2)
		ye = append(ye, y+h/2)
	}
	dx, gx := nearest(xe, xs, thr)
	dy, gy := nearest(ye, ys, thr)
	if gx != nil {
		guides = append(guides, Guide{Vertical: true, Pos: gx.pos, Kind: gx.kind})
	}
	if gy != nil {
		guides = append(guides, Guide{Vertical: false, Pos: gy.pos, Kind: gy.kind})
	}
	// Show every other line that coincides with the snapped position too.
	return dx, dy, guides
}

type cand struct {
	pos  float64
	kind string
}

// nearest finds the smallest correction bringing any edge onto any candidate.
// Priority for equal distances: page, item, grid (stable by kind order).
func nearest(edges []float64, cands []cand, thr float64) (float64, *cand) {
	rank := map[string]int{"page": 0, "item": 1, "grid": 2}
	sort.SliceStable(cands, func(i, j int) bool { return rank[cands[i].kind] < rank[cands[j].kind] })
	best := math.Inf(1)
	var bc *cand
	var off float64
	for _, e := range edges {
		for i := range cands {
			d := cands[i].pos - e
			if math.Abs(d) <= thr && math.Abs(d) < best-1e-9 {
				best, bc, off = math.Abs(d), &cands[i], d
			}
		}
	}
	if bc == nil {
		return 0, nil
	}
	return off, bc
}
