package pdf

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// RGB is a colour with components in 0..1.
type RGB struct{ R, G, B float64 }

// Common colours.
var (
	Black = RGB{0, 0, 0}
	White = RGB{1, 1, 1}
)

// ParseColor parses "#rrggbb" (or "rrggbb"). The empty string yields def.
func ParseColor(s string, def RGB) RGB {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return def
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return def
	}
	return RGB{float64(v>>16&0xFF) / 255, float64(v>>8&0xFF) / 255, float64(v&0xFF) / 255}
}

func (c RGB) fill() string { return fmt.Sprintf("%s %s %s rg", fmtNum(c.R), fmtNum(c.G), fmtNum(c.B)) }
func (c RGB) stroke() string {
	return fmt.Sprintf("%s %s %s RG", fmtNum(c.R), fmtNum(c.G), fmtNum(c.B))
}

// Marks configures printer's marks drawn outside the bleed. Marks need extra
// media around the bleed box, so enabling any of them grows the MediaBox.
type Marks struct {
	Crop     bool
	FoldXMM  []float64 // fold lines: x positions from the trim's left edge
	PunchYMM float64   // Wire-O punch line: y from the trim's top edge (0 = none)
	// MarginMM is the extra media between bleed box and media box. Default 10
	// when any mark is enabled.
	MarginMM float64
}

func (m Marks) any() bool { return m.Crop || len(m.FoldXMM) > 0 || m.PunchYMM > 0 }

func (m Marks) margin() float64 {
	if !m.any() {
		return 0
	}
	if m.MarginMM <= 0 {
		return 10
	}
	return m.MarginMM
}

// BleedMode says on which edges artwork must carry bleed.
type BleedMode int

const (
	// ThreeEdge leaves artwork on the binding edge flush with the trim; the
	// writer does not extend it. Layout supplies bleed on the other edges.
	ThreeEdge BleedMode = iota
	// FourEdge makes Page.Image extend any frame that sits flush against a
	// trim edge into the bleed, so every edge of the page carries bleed
	// (providers such as Lulu require this for interior pages).
	FourEdge
)

// PageSpec describes page geometry in millimetres.
type PageSpec struct {
	TrimW, TrimH float64
	Bleed        float64
	BleedMode    BleedMode
	Marks        Marks
}

// Page is one page under construction. All coordinates passed to drawing
// methods are millimetres from the top-left corner of the trim box, y down;
// negative values and values beyond the trim reach into the bleed.
type Page struct {
	doc    *Doc
	spec   PageSpec
	ref    int
	off    float64 // mm from media edge to trim edge
	totalW float64 // mm
	totalH float64
	buf    bytes.Buffer

	fonts  map[string]int // resource -> ref
	images map[string]int
	alphas map[string]string // gs resource -> alpha
	closed bool

	// Current logical page size and scale; they differ from spec inside Cell.
	curW, curH float64
	scale      float64
	inCell     bool
}

// Boxes returns the page boxes in points: media, bleed and trim, each as
// [llx lly urx ury].
func (s PageSpec) Boxes() (media, bleed, trim [4]float64) {
	m := s.Marks.margin()
	tw := s.TrimW + 2*s.Bleed + 2*m
	th := s.TrimH + 2*s.Bleed + 2*m
	media = [4]float64{0, 0, tw * MMToPt, th * MMToPt}
	bleed = [4]float64{m * MMToPt, m * MMToPt, (tw - m) * MMToPt, (th - m) * MMToPt}
	trim = [4]float64{(m + s.Bleed) * MMToPt, (m + s.Bleed) * MMToPt, (tw - m - s.Bleed) * MMToPt, (th - m - s.Bleed) * MMToPt}
	return
}

// NewPage closes any open page and starts a new one.
func (d *Doc) NewPage(spec PageSpec) (*Page, error) {
	if d.done {
		return nil, fmt.Errorf("pdf: document finished")
	}
	if spec.TrimW <= 0 || spec.TrimH <= 0 || spec.Bleed < 0 {
		return nil, fmt.Errorf("pdf: invalid page size %vx%v bleed %v", spec.TrimW, spec.TrimH, spec.Bleed)
	}
	if d.page != nil {
		if err := d.page.Close(); err != nil {
			return nil, err
		}
	}
	m := spec.Marks.margin()
	p := &Page{
		doc: d, spec: spec, ref: d.alloc(), off: m + spec.Bleed,
		totalW: spec.TrimW + 2*spec.Bleed + 2*m, totalH: spec.TrimH + 2*spec.Bleed + 2*m,
		fonts: map[string]int{}, images: map[string]int{}, alphas: map[string]string{},
	}
	p.curW, p.curH, p.scale = spec.TrimW, spec.TrimH, 1
	d.page = p
	p.drawMarks()
	return p, nil
}

// px/py convert trim-relative mm to page points.
func (p *Page) px(x float64) float64 { return (p.off + x) * MMToPt }
func (p *Page) py(y float64) float64 { return (p.totalH - p.off - y) * MMToPt }

func (p *Page) op(format string, a ...any) {
	fmt.Fprintf(&p.buf, format, a...)
	p.buf.WriteByte('\n')
}

func (p *Page) alpha(a float64) {
	if a <= 0 || a >= 1 {
		return
	}
	name := "GS" + strings.ReplaceAll(fmtNum(a), ".", "_")
	p.alphas[name] = fmtNum(a)
	p.op("/%s gs", name)
}

// FillRect fills a rectangle. alpha 0 means opaque.
func (p *Page) FillRect(x, y, w, h float64, c RGB, alpha float64) {
	p.op("q")
	p.alpha(alpha)
	p.op("%s", c.fill())
	p.op("%s %s %s %s re f", fmtNum(p.px(x)), fmtNum(p.py(y+h)), fmtNum(w*MMToPt), fmtNum(h*MMToPt))
	p.op("Q")
}

// Line strokes a straight line with the given width in mm.
func (p *Page) Line(x1, y1, x2, y2, widthMM float64, c RGB) {
	p.op("q %s w %s [] 0 d", fmtNum(widthMM*MMToPt), c.stroke())
	p.op("%s %s m %s %s l S Q", fmtNum(p.px(x1)), fmtNum(p.py(y1)), fmtNum(p.px(x2)), fmtNum(p.py(y2)))
}

// TextOpts controls Text rendering.
type TextOpts struct {
	Color    RGB
	Align    string  // "left" (default), "center", "right"
	Rotate   float64 // degrees counter-clockwise around the anchor
	Opacity  float64 // 0 means opaque
	Tracking float64 // extra letter spacing in pt
	Shadow   bool    // soft drop shadow (offset 0.35 mm, 35% black)
}

// Text draws s with its baseline anchored at (x, y) mm.
func (p *Page) Text(face *Face, sizePt float64, x, y float64, s string, o TextOpts) {
	if s == "" || sizePt <= 0 {
		return
	}
	ef := p.doc.font(face)
	p.fonts[ef.res] = ef.ref
	hexStr := ef.encode(p.doc, s)
	w := face.Width(s, sizePt, o.Tracking)
	dx := 0.0
	switch o.Align {
	case "center":
		dx = -w / 2
	case "right":
		dx = -w
	}
	rad := o.Rotate * math.Pi / 180
	cos, sin := math.Cos(rad), math.Sin(rad)
	draw := func(ox, oy float64, c RGB, alpha float64) {
		p.op("q")
		p.alpha(alpha)
		p.op("%s %s %s %s %s %s cm", fmtNum(cos), fmtNum(sin), fmtNum(-sin), fmtNum(cos), fmtNum(p.px(x)+ox), fmtNum(p.py(y)+oy))
		p.op("BT /%s %s Tf %s %s Tc 1 0 0 1 %s 0 Tm %s Tj ET", ef.res, fmtNum(sizePt), c.fill(), fmtNum(o.Tracking), fmtNum(dx), hexStr)
		p.op("Q")
	}
	if o.Shadow {
		off := 0.35 * MMToPt
		draw(off, -off, Black, 0.35*orOne(o.Opacity))
	}
	draw(0, 0, o.Color, o.Opacity)
}

func orOne(v float64) float64 {
	if v <= 0 {
		return 1
	}
	return v
}

func (p *Page) drawMarks() {
	m := p.spec.Marks
	if !m.any() {
		return
	}
	b, tw, th := p.spec.Bleed, p.spec.TrimW, p.spec.TrimH
	const gap, ln, wd = 1.0, 5.0, 0.088 // mm; 0.088 mm = 0.25 pt
	if m.Crop {
		for _, cx := range []float64{0, tw} {
			for _, cy := range []float64{0, th} {
				sx, sy := 1.0, 1.0
				if cx == 0 {
					sx = -1
				}
				if cy == 0 {
					sy = -1
				}
				p.Line(cx+sx*(b+gap), cy, cx+sx*(b+gap+ln), cy, wd, Black)
				p.Line(cx, cy+sy*(b+gap), cx, cy+sy*(b+gap+ln), wd, Black)
			}
		}
	}
	for _, fx := range m.FoldXMM {
		p.Line(fx, -(b + gap), fx, -(b + gap + ln), wd, Black)
		p.Line(fx, th+b+gap, fx, th+b+gap+ln, wd, Black)
	}
	if m.PunchYMM > 0 {
		y := m.PunchYMM
		p.Line(-(b + gap), y, -(b + gap + ln), y, wd, Black)
		p.Line(tw+b+gap, y, tw+b+gap+ln, y, wd, Black)
	}
}

// Close writes the page's content and page objects. It is called implicitly
// by NewPage and Doc.Finish.
func (p *Page) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	d := p.doc
	d.page = nil
	contentRef := d.alloc()
	if err := d.stream(contentRef, "", p.buf.Bytes(), true); err != nil {
		return err
	}
	var res strings.Builder
	res.WriteString("<< /ProcSet [/PDF /Text /ImageB /ImageC /ImageI]")
	if len(p.fonts) > 0 {
		res.WriteString(" /Font <<")
		for _, k := range sortedKeys(p.fonts) {
			fmt.Fprintf(&res, " /%s %d 0 R", k, p.fonts[k])
		}
		res.WriteString(" >>")
	}
	if len(p.images) > 0 {
		res.WriteString(" /XObject <<")
		for _, k := range sortedKeys(p.images) {
			fmt.Fprintf(&res, " /%s %d 0 R", k, p.images[k])
		}
		res.WriteString(" >>")
	}
	if len(p.alphas) > 0 {
		res.WriteString(" /ExtGState <<")
		keys := make([]string, 0, len(p.alphas))
		for k := range p.alphas {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&res, " /%s << /ca %s /CA %s >>", k, p.alphas[k], p.alphas[k])
		}
		res.WriteString(" >>")
	}
	res.WriteString(" >>")
	media, bleed, trim := p.spec.Boxes()
	box := func(b [4]float64) string {
		return fmt.Sprintf("[%s %s %s %s]", fmtNum(b[0]), fmtNum(b[1]), fmtNum(b[2]), fmtNum(b[3]))
	}
	body := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox %s /CropBox %s /BleedBox %s /TrimBox %s /Resources %s /Contents %d 0 R >>",
		pagesObj, box(media), box(media), box(bleed), box(trim), res.String(), contentRef)
	if err := d.object(p.ref, body); err != nil {
		return err
	}
	d.pages = append(d.pages, p.ref)
	return nil
}

func sortedKeys(m map[string]int) []string {
	k := make([]string, 0, len(m))
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}

// Cell draws into a rectangle (x, y, w, h mm) of the current page as if it
// were a page of its own, scaled by scale (1 = real size) and clipped to the
// rectangle. Inside draw, coordinates are millimetres from the top-left of
// the cell's unscaled area (so a page of size w/scale x h/scale can be drawn
// unchanged). It is used for N-up imposition.
func (p *Page) Cell(x, y, w, h, scale float64, draw func()) {
	if scale <= 0 {
		scale = 1
	}
	ax, ay := p.px(x), p.py(y+h)
	saved := *p
	p.op("q")
	p.op("%s %s %s %s re W n", fmtNum(ax), fmtNum(ay), fmtNum(w*MMToPt), fmtNum(h*MMToPt))
	p.op("%s 0 0 %s %s %s cm", fmtNum(scale), fmtNum(scale), fmtNum(ax), fmtNum(ay))
	p.off, p.totalH = 0, h/scale
	p.curW, p.curH = w/scale, h/scale
	p.scale *= scale
	p.inCell = true
	draw()
	p.op("Q")
	p.off, p.totalH = saved.off, saved.totalH
	p.curW, p.curH, p.scale, p.inCell = saved.curW, saved.curH, saved.scale, saved.inCell
}
