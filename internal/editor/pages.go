package editor

import (
	"errors"
	"fmt"
	"sort"

	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Spread is what the canvas shows at once: one or two pages.
type Spread struct{ Pages []int }

// Spreads groups the pages. In a photobook page 0 is a lone right-hand page,
// the middle pages pair up (1,2), (3,4), ... and an even page count ends with
// a lone left-hand page. Calendars show one page at a time.
func (e *Editor) Spreads() []Spread {
	p := e.Project()
	n := len(p.Pages)
	var out []Spread
	if p.Type != project.Photobook {
		for i := 0; i < n; i++ {
			out = append(out, Spread{Pages: []int{i}})
		}
		return out
	}
	if n == 0 {
		return nil
	}
	out = append(out, Spread{Pages: []int{0}})
	i := 1
	for ; i+1 < n; i += 2 {
		out = append(out, Spread{Pages: []int{i, i + 1}})
	}
	if i < n {
		out = append(out, Spread{Pages: []int{i}})
	}
	return out
}

// SpreadIndex is the spread shown on the canvas.
func (e *Editor) SpreadIndex() int { return e.spread }

// SpreadOf returns the spread containing a page.
func (e *Editor) SpreadOf(page int) int {
	for i, s := range e.Spreads() {
		for _, p := range s.Pages {
			if p == page {
				return i
			}
		}
	}
	return 0
}

// SetSpread selects the spread to show.
func (e *Editor) SetSpread(i int) error {
	if i < 0 || i >= len(e.Spreads()) {
		return fmt.Errorf("editor: spread %d out of range", i)
	}
	e.spread = i
	return nil
}

func (e *Editor) clampSpread() {
	n := len(e.Spreads())
	if e.spread >= n {
		e.spread = n - 1
	}
	if e.spread < 0 {
		e.spread = 0
	}
}

// PageOrigin is where a page of a spread sits in spread coordinates (mm): the
// left page of a pair at x = 0, the right page at x = page width. A lone
// right-hand page (page 0) sits on the right of an empty left half.
type PageOrigin struct {
	Page int
	X    float64
}

// SpreadLayout places the pages of a spread. Photobook spreads always span
// two page widths so the binding stays in the middle.
func (e *Editor) SpreadLayout(s int) []PageOrigin {
	sp := e.Spreads()
	if s < 0 || s >= len(sp) {
		return nil
	}
	w := e.PageSize().W
	pages := sp[s].Pages
	if e.Project().Type != project.Photobook {
		return []PageOrigin{{pages[0], 0}}
	}
	if len(pages) == 2 {
		return []PageOrigin{{pages[0], 0}, {pages[1], w}}
	}
	if pages[0] == 0 {
		return []PageOrigin{{0, w}}
	}
	return []PageOrigin{{pages[0], 0}}
}

// SpreadWidth is the canvas width in mm of a spread.
func (e *Editor) SpreadWidth() float64 {
	if e.Project().Type == project.Photobook {
		return 2 * e.PageSize().W
	}
	return e.PageSize().W
}

// ToPage converts a point in spread coordinates to (page, page-local mm).
func (e *Editor) ToPage(s int, x, y float64) (page int, px, py float64, ok bool) {
	w := e.PageSize().W
	b := e.BleedMM()
	for _, o := range e.SpreadLayout(s) {
		if x >= o.X-b && x <= o.X+w+b {
			return o.Page, x - o.X, y, true
		}
	}
	return 0, 0, 0, false
}

func (e *Editor) bookOnly() error {
	if e.Project().Type != project.Photobook {
		return errors.New("editor: pages of a calendar are fixed (one per month)")
	}
	return nil
}

// MoveSpread moves a two-page spread to a new position in the book. The lone
// first and last pages stay where they are.
func (e *Editor) MoveSpread(from, to int) error {
	if err := e.bookOnly(); err != nil {
		return err
	}
	sp := e.Spreads()
	if !pairIndex(sp, from) || !pairIndex(sp, to) {
		return errors.New("editor: only the inner spreads can be reordered")
	}
	if from == to {
		return nil
	}
	err := e.edit("Move spread", func(p *project.Project) error {
		old := p.Pages
		order := make([]int, 0, len(sp)-2)
		for i := 1; i < len(sp)-1; i++ {
			order = append(order, i)
		}
		idx := from - 1
		moved := order[idx]
		order = append(order[:idx], order[idx+1:]...)
		order = append(order[:to-1], append([]int{moved}, order[to-1:]...)...)
		pages := []project.Page{old[0]}
		for _, si := range order {
			for _, pg := range sp[si].Pages {
				pages = append(pages, old[pg])
			}
		}
		pages = append(pages, old[len(old)-1])
		p.Pages = pages
		return nil
	})
	if err == nil {
		e.spread = to
		e.sel = Selection{Item: -1}
	}
	return err
}

// pairIndex reports whether spread i is an inner two-page spread of a book
// that also has a first and last single page.
func pairIndex(sp []Spread, i int) bool {
	return i >= 1 && i < len(sp)-1 && len(sp[i].Pages) == 2
}

// InsertSpread adds two blank pages after spread `after`.
func (e *Editor) InsertSpread(after int) error {
	if err := e.bookOnly(); err != nil {
		return err
	}
	sp := e.Spreads()
	if after < 0 || after >= len(sp) {
		return fmt.Errorf("editor: spread %d out of range", after)
	}
	if len(sp[after].Pages) == 1 && after == len(sp)-1 && len(sp) > 1 {
		return errors.New("editor: insert before the last page, not after it")
	}
	pos := sp[after].Pages[len(sp[after].Pages)-1] + 1
	err := e.edit("Insert spread", func(p *project.Project) error {
		pages := append([]project.Page(nil), p.Pages[:pos]...)
		pages = append(pages, project.Page{Items: []project.Item{}}, project.Page{Items: []project.Item{}})
		p.Pages = append(pages, p.Pages[pos:]...)
		return nil
	})
	if err == nil {
		e.spread = after + 1
	}
	return err
}

// DeleteSpread removes an inner two-page spread. The lone first and last page
// cannot be removed (the page count must stay even); use ClearPage for them.
func (e *Editor) DeleteSpread(i int) error {
	if err := e.bookOnly(); err != nil {
		return err
	}
	sp := e.Spreads()
	if !pairIndex(sp, i) {
		return errors.New("editor: the first and last page cannot be deleted; clear them instead")
	}
	first := sp[i].Pages[0]
	err := e.edit("Delete spread", func(p *project.Project) error {
		p.Pages = append(p.Pages[:first:first], p.Pages[first+2:]...)
		return nil
	})
	if err == nil {
		e.clampSpread()
		e.sel = Selection{Item: -1}
	}
	return err
}

// ClearPage removes all items of a page.
func (e *Editor) ClearPage(page int) error {
	if err := e.validPage(page); err != nil {
		return err
	}
	return e.edit("Clear page", func(p *project.Project) error {
		p.Pages[page] = project.Page{Items: []project.Item{}}
		return nil
	})
}

// ---- layout templates ----

// Template is a layout for the photos of one page.
type Template int

// Templates 1 to 6 are grids with that many photos; FullBleed is one photo
// filling the page including bleed.
const (
	Grid1 Template = iota + 1
	Grid2
	Grid3
	Grid4
	Grid5
	Grid6
	FullBleed
)

// ApplyTemplate re-arranges the photos of a page. If the template has more
// slots than the page has photos, unused photos from the tray fill the rest
// (best score first); surplus photos return to the tray. Text and other
// non-photo layers stay.
func (e *Editor) ApplyTemplate(page int, t Template) error {
	if err := e.validPage(page); err != nil {
		return err
	}
	p := e.Project()
	n := int(t)
	if t == FullBleed {
		n = 1
	}
	if n < 1 || n > 6 {
		return errors.New("editor: unknown template")
	}
	var photos []project.PhotoRef
	var keep []project.Item
	for _, it := range p.Pages[page].Items {
		if it.Kind == project.ItemPhoto {
			if ref, ok := p.PhotoBySHA(it.Photo); ok && it.Crop == nil {
				photos = append(photos, *ref)
			}
			continue
		}
		keep = append(keep, it)
	}
	if len(photos) > n {
		photos = photos[:n]
	}
	if len(photos) < n {
		used := e.usedSet()
		for _, ph := range photos {
			used[ph.SHA256] = true
		}
		var spare []project.PhotoRef
		for _, r := range p.Photos {
			if !r.Hidden && !used[r.SHA256] {
				spare = append(spare, r)
			}
		}
		sort.SliceStable(spare, func(i, j int) bool { return spare[i].Score > spare[j].Score })
		for _, r := range spare {
			if len(photos) == n {
				break
			}
			photos = append(photos, r)
		}
	}
	if len(photos) == 0 {
		return errors.New("editor: no photos to arrange")
	}
	size, b := e.PageSize(), e.BleedMM()
	var items []project.Item
	switch {
	case t == FullBleed:
		items = []project.Item{photoItem(photos[0], layout.Rect{X: -b, Y: -b, W: size.W + 2*b, H: size.H + 2*b})}
	default:
		area := e.templateArea(page)
		pl, _ := layout.Fit(photos, area, 4)
		for _, x := range pl {
			items = append(items, photoItem(photos[x.Photo], x.Frame))
		}
	}
	return e.edit("Apply template", func(p *project.Project) error {
		p.Pages[page].Items = append(items, keep...)
		return nil
	})
}

// templateArea is where a template may place photos: the page's usable area
// in books, the existing photo zone in calendars.
func (e *Editor) templateArea(page int) layout.Rect {
	p := e.Project()
	if p.Type == project.Photobook {
		return e.bookOptions().PageArea(page)
	}
	var u *layout.Rect
	for _, it := range p.Pages[page].Items {
		if it.Kind != project.ItemPhoto {
			continue
		}
		r := layout.Rect{X: it.X, Y: it.Y, W: it.W, H: it.H}
		if u == nil {
			u = &r
			continue
		}
		x0, y0 := minf(u.X, r.X), minf(u.Y, r.Y)
		x1, y1 := maxf(u.X+u.W, r.X+r.W), maxf(u.Y+u.H, r.Y+r.H)
		*u = layout.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	if u != nil {
		return *u
	}
	s, b := e.PageSize(), e.BleedMM()
	return layout.Rect{X: -b, Y: -b, W: s.W + 2*b, H: s.H*0.54 + b}
}

func photoItem(r project.PhotoRef, f layout.Rect) project.Item {
	return project.Item{Kind: project.ItemPhoto, Photo: r.SHA256, X: f.X, Y: f.Y, W: f.W, H: f.H, Zoom: 1, FocusX: r.FocusX, FocusY: r.FocusY}
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// ---- preview ----

// Preview is the fullscreen spread view.
type Preview struct {
	Active bool
	Spread int
}

// Preview returns the preview state.
func (e *Editor) Preview() Preview { return e.pv }

// TogglePreview enters or leaves fullscreen preview (F11 / Space).
func (e *Editor) TogglePreview() {
	e.pv.Active = !e.pv.Active
	if e.pv.Active {
		e.pv.Spread = e.spread
		e.cancelDrag()
	} else {
		e.spread = e.pv.Spread
	}
}

// PreviewStep moves the preview by delta spreads (left/right arrows) and
// returns whether it moved.
func (e *Editor) PreviewStep(delta int) bool {
	if !e.pv.Active {
		return false
	}
	n := e.pv.Spread + delta
	if n < 0 || n >= len(e.Spreads()) {
		return false
	}
	e.pv.Spread = n
	return true
}

// GutterShading reports whether the preview should shade the centre gutter:
// two-page photobook spreads that are not layflat.
func (e *Editor) GutterShading() bool {
	p := e.Project()
	if p.Type != project.Photobook || p.Binding == project.Layflat {
		return false
	}
	sp := e.Spreads()
	return e.pv.Spread >= 0 && e.pv.Spread < len(sp) && len(sp[e.pv.Spread].Pages) == 2
}
