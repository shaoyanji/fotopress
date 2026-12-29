// Package layout builds photobook pages and calendar months from photos:
// event clustering, aspect-ratio-aware template selection, panorama spreads,
// spine/cover geometry and the calendar month sheet.
package layout

import (
	"fmt"
	"math"
	"sort"
	"sync"

	"github.com/shaoyanji/fotopress/internal/project"
)

// Rect is a rectangle in millimetres.
type Rect struct{ X, Y, W, H float64 }

// slot is a cell of a template in the unit square.
type slot struct{ x, y, w, h float64 }

var (
	tplMu    sync.Mutex
	tplCache = map[int][][]slot{}
)

// templates returns every guillotine layout of n equal-area cells, built by
// recursively splitting the unit square vertically or horizontally with the
// cell count on each side proportional to its share. Duplicates are removed.
func templates(n int) [][]slot {
	tplMu.Lock()
	defer tplMu.Unlock()
	return templatesLocked(n)
}

func templatesLocked(n int) [][]slot {
	if t, ok := tplCache[n]; ok {
		return t
	}
	var out [][]slot
	if n == 1 {
		out = [][]slot{{{0, 0, 1, 1}}}
	} else {
		seen := map[string]bool{}
		for k := 1; k < n; k++ {
			f := float64(k) / float64(n)
			for _, l := range templatesLocked(k) {
				for _, r := range templatesLocked(n - k) {
					// vertical cut: left gets f of the width
					v := make([]slot, 0, n)
					for _, s := range l {
						v = append(v, slot{s.x * f, s.y, s.w * f, s.h})
					}
					for _, s := range r {
						v = append(v, slot{f + s.x*(1-f), s.y, s.w * (1 - f), s.h})
					}
					// horizontal cut: top gets f of the height
					h := make([]slot, 0, n)
					for _, s := range l {
						h = append(h, slot{s.x, s.y * f, s.w, s.h * f})
					}
					for _, s := range r {
						h = append(h, slot{s.x, f + s.y*(1-f), s.w, s.h * (1 - f)})
					}
					for _, c := range [][]slot{v, h} {
						key := canon(c)
						if !seen[key] {
							seen[key] = true
							out = append(out, c)
						}
					}
				}
			}
		}
	}
	tplCache[n] = out
	return out
}

func canon(s []slot) string {
	c := append([]slot(nil), s...)
	sort.Slice(c, func(i, j int) bool {
		if c[i].y != c[j].y {
			return c[i].y < c[j].y
		}
		return c[i].x < c[j].x
	})
	return fmt.Sprintf("%.4f", c)
}

// Placement assigns a photo (index into the input slice) to a frame.
type Placement struct {
	Photo int
	Frame Rect
}

const edgeEps = 1e-9

// realize converts a template into frames inside area, leaving gap mm between
// neighbouring frames (frames on the area border stay flush with it).
func realize(t []slot, area Rect, gap float64) []Rect {
	out := make([]Rect, len(t))
	for i, s := range t {
		x0, y0 := area.X+s.x*area.W, area.Y+s.y*area.H
		x1, y1 := x0+s.w*area.W, y0+s.h*area.H
		h := gap / 2
		if s.x > edgeEps {
			x0 += h
		}
		if s.y > edgeEps {
			y0 += h
		}
		if s.x+s.w < 1-edgeEps {
			x1 -= h
		}
		if s.y+s.h < 1-edgeEps {
			y1 -= h
		}
		out[i] = Rect{x0, y0, x1 - x0, y1 - y0}
	}
	return out
}

func aspect(p project.PhotoRef) float64 {
	if p.Width <= 0 || p.Height <= 0 {
		return 1.5
	}
	return float64(p.Width) / float64(p.Height)
}

// Fit chooses the template and photo-to-slot assignment for the given photos
// that minimises the total |ln(slotAspect / photoAspect)|, i.e. the amount of
// cropping needed. Because the cost is convex in the log-aspect, matching
// photos and slots in sorted order is optimal for a fixed template. It
// returns the placements (in slot order) and the cost.
func Fit(photos []project.PhotoRef, area Rect, gap float64) ([]Placement, float64) {
	n := len(photos)
	if n == 0 {
		return nil, 0
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return aspect(photos[idx[a]]) < aspect(photos[idx[b]]) })

	best := math.Inf(1)
	var bestFrames []Rect
	var bestOrder []int
	order := make([]int, n)
	for _, t := range templates(n) {
		frames := realize(t, area, gap)
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool {
			return frames[order[a]].W/frames[order[a]].H < frames[order[b]].W/frames[order[b]].H
		})
		cost := 0.0
		for rank := 0; rank < n; rank++ {
			f := frames[order[rank]]
			cost += math.Abs(math.Log(f.W / f.H / aspect(photos[idx[rank]])))
		}
		if cost < best-1e-12 {
			best = cost
			bestFrames = frames
			bestOrder = append(bestOrder[:0], order...)
		}
	}
	out := make([]Placement, n)
	for rank := 0; rank < n; rank++ {
		out[bestOrder[rank]] = Placement{Photo: idx[rank], Frame: bestFrames[bestOrder[rank]]}
	}
	return out, best
}

// photoItem builds a photo frame item using the photo's focal point.
func photoItem(p project.PhotoRef, f Rect) project.Item {
	return project.Item{Kind: project.ItemPhoto, Photo: p.SHA256, X: f.X, Y: f.Y, W: f.W, H: f.H,
		Zoom: 1, FocusX: p.FocusX, FocusY: p.FocusY}
}
