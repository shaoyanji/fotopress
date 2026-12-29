package project

import (
	"fmt"
	"math"
)

// Severity of a preflight finding.
type Severity int

const (
	Warning Severity = iota + 1
	Error
)

func (s Severity) String() string {
	if s == Error {
		return "error"
	}
	return "warning"
}

// DPI thresholds from the product spec.
const (
	DPIGood    = 250.0 // >= green
	DPIMinimum = 180.0 // < red error; between is amber warning
)

// Issue is one preflight finding. Page and Item are zero-based; Item is -1
// for page-level and project-level findings, Page is -1 for project-level.
type Issue struct {
	Severity Severity
	Code     string
	Page     int
	Item     int
	Message  string
}

// Report is the result of Preflight.
type Report struct {
	Issues   []Issue
	Errors   int
	Warnings int
}

// OK reports whether there are no errors (warnings are allowed).
func (r Report) OK() bool { return r.Errors == 0 }

func (r *Report) add(sev Severity, code string, page, item int, format string, a ...any) {
	r.Issues = append(r.Issues, Issue{sev, code, page, item, fmt.Sprintf(format, a...)})
	if sev == Error {
		r.Errors++
	} else {
		r.Warnings++
	}
}

// EffectiveDPI returns the print resolution of an image placed in a frame
// with cover-fit scaling and the given zoom (>=1). Dimensions are pixels and
// millimetres. It returns +Inf for degenerate frames.
func EffectiveDPI(imgW, imgH int, frameWmm, frameHmm, zoom float64) float64 {
	if imgW <= 0 || imgH <= 0 || frameWmm <= 0 || frameHmm <= 0 {
		return math.Inf(1)
	}
	if zoom < 1 {
		zoom = 1
	}
	mmPerPx := math.Max(frameWmm/float64(imgW), frameHmm/float64(imgH)) * zoom
	return 25.4 / mmPerPx
}

// DPISeverity classifies a DPI value: 0 = good, Warning, or Error.
func DPISeverity(dpi float64) Severity {
	switch {
	case dpi >= DPIGood:
		return 0
	case dpi >= DPIMinimum:
		return Warning
	default:
		return Error
	}
}

const eps = 0.01 // mm

// Preflight validates the project against print rules: effective DPI, bleed
// coverage, text safe margins, gutter safe zone, page count parity and
// missing photo references.
func Preflight(p *Project) Report {
	var r Report
	size, err := p.TrimSize()
	if err != nil {
		r.add(Error, "format", -1, -1, "%v", err)
		return r
	}
	bleed := p.BleedMM
	if bleed <= 0 {
		bleed = DefaultBleedMM
	}
	if p.Type == Photobook && len(p.Pages)%2 != 0 {
		r.add(Error, "page-count", -1, -1, "photobook has %d pages; page count must be even", len(p.Pages))
	}
	if p.Type == Calendar && len(p.Pages) != 0 && len(p.Pages) < 12 {
		r.add(Warning, "page-count", -1, -1, "calendar has %d pages; 12 month pages expected", len(p.Pages))
	}
	for pi, pg := range p.Pages {
		for ii, it := range pg.Items {
			switch it.Kind {
			case ItemPhoto:
				preflightPhoto(&r, p, pi, ii, it, size, bleed)
			case ItemText:
				preflightText(&r, p, pi, ii, it, size)
			case ItemRect:
				// decorative fill: no print rules apply
			default:
				r.add(Error, "item-kind", pi, ii, "unknown item kind %q", it.Kind)
			}
		}
	}
	return r
}

func preflightPhoto(r *Report, p *Project, pi, ii int, it Item, size Size, bleed float64) {
	ref, ok := p.PhotoBySHA(it.Photo)
	if !ok {
		r.add(Error, "missing-photo", pi, ii, "photo %.12s is not part of the project", it.Photo)
		return
	}
	if it.W <= 0 || it.H <= 0 {
		r.add(Error, "frame-size", pi, ii, "frame has non-positive size")
		return
	}
	if p.Type == Calendar && p.Calendar != nil && p.Calendar.PunchMM > 0 {
		c := it.ResolveCrop(ref.Width, ref.Height)
		fx, fy := 0.5+ref.FocusX, 0.5+ref.FocusY // focal point in image coordinates
		if c.W > 0 && c.H > 0 && fx >= c.X && fx <= c.X+c.W && fy >= c.Y && fy <= c.Y+c.H {
			py := it.Y + (fy-c.Y)/c.H*it.H
			px := it.X + (fx-c.X)/c.W*it.W
			if py >= 0 && py < p.Calendar.PunchMM && px >= 0 && px <= size.W {
				r.add(Warning, "punch-focal", pi, ii, "the photo's focal point lies inside the %.0f mm Wire-O punch zone", p.Calendar.PunchMM)
			}
		}
	}
	dpi := CropDPI(ref.Width, ref.Height, it.ResolveCrop(ref.Width, ref.Height), it.W, it.H)
	switch DPISeverity(dpi) {
	case Error:
		r.add(Error, "dpi", pi, ii, "effective resolution %.0f DPI is below %.0f", dpi, DPIMinimum)
	case Warning:
		r.add(Warning, "dpi", pi, ii, "effective resolution %.0f DPI is below %.0f", dpi, DPIGood)
	}
	// Bleed: edges that sit on the trim line or only partly into the bleed.
	edges := []struct {
		name string
		out  float64 // how far the edge lies outside the trim box (mm); <0 means inside
	}{
		{"left", -it.X},
		{"top", -it.Y},
		{"right", it.X + it.W - size.W},
		{"bottom", it.Y + it.H - size.H},
	}
	for _, e := range edges {
		if p.Type == Photobook && e.name == gutterEdge(pi) && e.out >= -eps && e.out <= eps {
			continue // the binding edge is folded, not trimmed: no bleed needed
		}
		switch {
		case e.out > bleed+eps:
			r.add(Error, "outside-bleed", pi, ii, "%s edge extends %.1f mm past the trim, beyond the %.1f mm bleed", e.name, e.out, bleed)
		case e.out >= -eps && e.out < bleed-eps:
			if math.Abs(e.out) <= eps {
				r.add(Error, "missing-bleed", pi, ii, "%s edge sits on the trim line; extend it %.1f mm into the bleed", e.name, bleed)
			} else {
				r.add(Warning, "partial-bleed", pi, ii, "%s edge extends only %.1f mm into the %.1f mm bleed", e.name, e.out, bleed)
			}
		}
	}
}

// gutterEdge names the page edge next to the binding. Page 0 is a
// right-hand page, so its binding edge is the left one.
func gutterEdge(pi int) string {
	if pi%2 == 0 {
		return "left"
	}
	return "right"
}

func preflightText(r *Report, p *Project, pi, ii int, it Item, size Size) {
	if it.Text == "" {
		r.add(Warning, "empty-text", pi, ii, "text frame is empty")
	}
	left, top, right, bottom := DefaultSafeMM, DefaultSafeMM, size.W-DefaultSafeMM, size.H-DefaultSafeMM
	if it.X < left-eps || it.Y < top-eps || it.X+it.W > right+eps || it.Y+it.H > bottom+eps {
		r.add(Error, "text-clipping", pi, ii, "text frame leaves the %.0f mm safe margin and may be clipped", DefaultSafeMM)
	}
	if p.Type == Photobook && p.Binding != Layflat {
		// Odd pages (1-based) are right-hand pages with the gutter on the left.
		if pi%2 == 0 {
			if it.X < DefaultGutterSafeMM-eps {
				r.add(Warning, "gutter", pi, ii, "text is within %.0f mm of the binding gutter", DefaultGutterSafeMM)
			}
		} else if it.X+it.W > size.W-DefaultGutterSafeMM+eps {
			r.add(Warning, "gutter", pi, ii, "text is within %.0f mm of the binding gutter", DefaultGutterSafeMM)
		}
	}
	if p.Type == Calendar && p.Calendar != nil && p.Calendar.PunchMM > 0 && it.Y < p.Calendar.PunchMM-eps {
		r.add(Error, "punch-zone", pi, ii, "text lies inside the %.0f mm Wire-O punch zone", p.Calendar.PunchMM)
	}
}
