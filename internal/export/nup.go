package export

import (
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

// NUpSpec describes an N-up imposition: Cols x Rows copies of the project's
// pages per sheet, in reading order.
type NUpSpec struct {
	Sheet      project.Size // sheet size in mm
	Cols, Rows int
	Gap        float64 // between cells
	Margin     float64 // around the block of cells
}

// Cell is a placed page slot on the sheet.
type Cell struct{ X, Y, W, H float64 }

// NUpPlan computes the cell rectangles for pages of the given size. Cells are
// scaled down uniformly if the grid does not fit at full size (never up), and
// the block is centred on the sheet. It returns the scale (1 = real size).
func NUpPlan(page project.Size, s NUpSpec) (scale float64, cells []Cell, err error) {
	if s.Cols < 1 || s.Rows < 1 || page.W <= 0 || page.H <= 0 || s.Sheet.W <= 0 || s.Sheet.H <= 0 {
		return 0, nil, errors.New("export: invalid N-up spec")
	}
	availW := s.Sheet.W - 2*s.Margin - float64(s.Cols-1)*s.Gap
	availH := s.Sheet.H - 2*s.Margin - float64(s.Rows-1)*s.Gap
	if availW <= 0 || availH <= 0 {
		return 0, nil, fmt.Errorf("export: margins and gaps leave no room on a %.0f x %.0f mm sheet", s.Sheet.W, s.Sheet.H)
	}
	scale = math.Min(1, math.Min(availW/(float64(s.Cols)*page.W), availH/(float64(s.Rows)*page.H)))
	cw, ch := page.W*scale, page.H*scale
	blockW := float64(s.Cols)*cw + float64(s.Cols-1)*s.Gap
	blockH := float64(s.Rows)*ch + float64(s.Rows-1)*s.Gap
	x0, y0 := (s.Sheet.W-blockW)/2, (s.Sheet.H-blockH)/2
	for r := 0; r < s.Rows; r++ {
		for c := 0; c < s.Cols; c++ {
			cells = append(cells, Cell{x0 + float64(c)*(cw+s.Gap), y0 + float64(r)*(ch+s.Gap), cw, ch})
		}
	}
	return scale, cells, nil
}

// RenderNUp writes the project's pages imposed N-up on sheets. Artwork that
// extends into a page's bleed is clipped to the cell.
func RenderNUp(p *project.Project, s NUpSpec, w io.Writer, o Options) (File, error) {
	size, err := p.TrimSize()
	if err != nil {
		return File{}, err
	}
	scale, cells, err := NUpPlan(size, s)
	if err != nil {
		return File{}, err
	}
	if len(p.Pages) == 0 {
		return File{}, errors.New("export: project has no pages")
	}
	refs := make(map[string]project.PhotoRef, len(p.Photos))
	for _, ph := range p.Photos {
		refs[ph.SHA256] = ph
	}
	doc, err := pdf.NewDoc(w, pdf.Info{Title: p.Name})
	if err != nil {
		return File{}, err
	}
	doc.NoOutputIntent = o.NoOutputIntent
	if o.MaxDPI > 0 {
		doc.MaxDPI = o.MaxDPI
	}
	if o.TargetDPI > 0 {
		doc.TargetDPI = o.TargetDPI
	}
	r := &renderer{doc: doc, refs: refs, opt: o}
	per := len(cells)
	sheets := 0
	for start := 0; start < len(p.Pages); start += per {
		pg, err := doc.NewPage(pdf.PageSpec{TrimW: s.Sheet.W, TrimH: s.Sheet.H})
		if err != nil {
			return File{}, err
		}
		sheets++
		for i, c := range cells {
			if start+i >= len(p.Pages) {
				break
			}
			page := p.Pages[start+i]
			var ierr error
			pg.Cell(c.X, c.Y, c.W, c.H, scale, func() {
				if page.Background != "" {
					pg.FillRect(0, 0, size.W, size.H, pdf.ParseColor(page.Background, pdf.White), 0)
				}
				ierr = r.items(pg, page.Items)
			})
			if ierr != nil {
				return File{}, fmt.Errorf("page %d: %w", start+i+1, ierr)
			}
		}
	}
	n, sum, err := doc.Finish()
	if err != nil {
		return File{}, err
	}
	return File{Role: RoleCombined, Pages: sheets, Bytes: n, MD5: sum, Warnings: doc.Warnings()}, nil
}
