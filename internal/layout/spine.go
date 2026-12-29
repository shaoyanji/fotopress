package layout

import (
	"fmt"
	"math"

	"github.com/shaoyanji/fotopress/internal/project"
)

// PaperThicknessMM estimates the thickness of one sheet (two pages) of paper
// with the given weight. TODO(verify-caliper): approximate coated-silk
// caliper of 0.95 micron per gsm; replace with the provider's figure.
func PaperThicknessMM(gsm int) float64 {
	if gsm <= 0 {
		gsm = 170
	}
	return float64(gsm) * 0.00095
}

// BoardAllowanceMM is the binding-dependent spine addition.
// TODO(verify-spine): placeholder values; prefer the spine width reported by
// the print provider and set Project.SpineMM.
func BoardAllowanceMM(b project.Binding) float64 {
	switch b {
	case project.Hardcover:
		return 4.0
	case project.Layflat:
		return 3.0
	default:
		return 0.6
	}
}

// SpineWidthMM implements spine = (pages/2) * sheetThickness + boardAllowance.
// An odd page count is rounded up to a whole sheet.
func SpineWidthMM(pages int, b project.Binding, gsm int) float64 {
	sheets := (pages + 1) / 2
	return round2(float64(sheets)*PaperThicknessMM(gsm) + BoardAllowanceMM(b))
}

// DefaultWrapMM is the cover material folded around the boards.
// TODO(verify-wrap): placeholder; hard covers differ per provider.
func DefaultWrapMM(b project.Binding) float64 {
	if b == project.Hardcover || b == project.Layflat {
		return 17
	}
	return 0
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// CoverGeometry describes a flat wraparound cover in trim coordinates (the
// bleed lies outside [0,W]x[0,H]).
type CoverGeometry struct {
	W, H          float64 // flat size excluding bleed
	Wrap, Spine   float64
	Bleed         float64
	BackX, FrontX float64 // left edge of each panel
	SpineX        float64
	PageW, PageH  float64
}

// NewCoverGeometry computes the flat cover for a page size, spine width and
// wrap allowance.
func NewCoverGeometry(page project.Size, spine, wrap, bleed float64) CoverGeometry {
	g := CoverGeometry{Wrap: wrap, Spine: spine, Bleed: bleed, PageW: page.W, PageH: page.H}
	g.W = 2*page.W + spine + 2*wrap
	g.H = page.H + 2*wrap
	g.BackX = wrap
	g.SpineX = wrap + page.W
	g.FrontX = wrap + page.W + spine
	return g
}

// CoverDimensions are exact flat-cover measurements reported by a print
// provider, in millimetres. TotalW and TotalH include the provider's bleed.
type CoverDimensions struct {
	TotalW, TotalH float64
	SpineMM        float64
}

// NewCoverGeometryFromDims builds the cover from provider-reported dimensions,
// which override the spine, board and wrap estimates. The spine is centred;
// the wrap is taken from the extra height beyond the page height.
func NewCoverGeometryFromDims(page project.Size, d CoverDimensions, bleed float64) (CoverGeometry, error) {
	w, h := d.TotalW-2*bleed, d.TotalH-2*bleed
	if w <= 0 || h <= 0 || d.SpineMM < 0 {
		return CoverGeometry{}, fmt.Errorf("layout: invalid cover dimensions %+v", d)
	}
	wrap := (h - page.H) / 2
	if wrap < -0.5 || w < 2*page.W+d.SpineMM-1 {
		return CoverGeometry{}, fmt.Errorf("layout: cover %.1f x %.1f mm (spine %.1f) is smaller than two %.0f x %.0f mm pages",
			w, h, d.SpineMM, page.W, page.H)
	}
	wrap = math.Max(0, wrap)
	g := CoverGeometry{W: w, H: h, Wrap: wrap, Spine: d.SpineMM, Bleed: bleed, PageW: page.W, PageH: page.H}
	g.BackX = wrap
	g.FrontX = w - wrap - page.W
	g.SpineX = (w - d.SpineMM) / 2
	return g, nil
}
