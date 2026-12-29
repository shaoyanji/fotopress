// Package localprint prepares photo-paper and N-up PDFs for home printers and
// dispatches them through CUPS (`lp`). All process execution goes through the
// Runner interface so everything is testable without a printer.
package localprint

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/project"
)

// OversprayMM is how far borderless artwork extends past each paper edge so
// the printer's slight enlargement never leaves a white hairline.
const OversprayMM = 2.5

// Paper is a sheet size in portrait orientation plus its CUPS media name.
type Paper struct {
	Key       string
	W, H      float64
	CUPSMedia string
}

// Papers are the built-in photo-paper profiles.
var Papers = map[string]Paper{
	"10x15": {"10x15", 100, 150, "Custom.100x150mm"}, // TODO(verify-media): many drivers also offer "4x6" / "w288h432"
	"13x18": {"13x18", 130, 180, "Custom.130x180mm"}, // TODO(verify-media): 5x7in drivers: "5x7"
	"a5":    {"a5", 148, 210, "A5"},
	"a4":    {"a4", 210, 297, "A4"},
	"a3":    {"a3", 297, 420, "A3"},
	"a3+":   {"a3+", 329, 483, "Custom.329x483mm"}, // TODO(verify-media): 13x19in; drivers name it "Super B" / "13x19"
}

// PaperKeys returns the profile keys in a stable order.
func PaperKeys() []string {
	k := make([]string, 0, len(Papers))
	for key := range Papers {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// LookupPaper resolves a case-insensitive key such as "A3+" or "10x15".
func LookupPaper(key string) (Paper, error) {
	p, ok := Papers[strings.ToLower(strings.TrimSpace(key))]
	if !ok {
		return Paper{}, fmt.Errorf("localprint: unknown paper %q (have %s)", key, strings.Join(PaperKeys(), ", "))
	}
	return p, nil
}

// Size returns the paper size, rotated to landscape if asked.
func (p Paper) Size(landscape bool) project.Size {
	if landscape {
		return project.Size{W: p.H, H: p.W}
	}
	return project.Size{W: p.W, H: p.H}
}

// Finish is the surface of the photo paper.
type Finish string

const (
	Glossy Finish = "glossy"
	Luster Finish = "luster"
	Matte  Finish = "matte"
	Baryta Finish = "baryta"
)

// DefaultMediaTypes maps finishes to the CUPS MediaType option value.
// TODO(verify-mediatype): driver specific. Override in config.toml under
// [localprint.mediatype] once you know your printer's names (`lpoptions -p
// <printer> -l`).
var DefaultMediaTypes = map[Finish]string{
	Glossy: "Glossy",
	Luster: "Luster",
	Matte:  "Matte",
	Baryta: "FineArt",
}

// ParseFinish validates a finish name.
func ParseFinish(s string) (Finish, error) {
	f := Finish(strings.ToLower(strings.TrimSpace(s)))
	if _, ok := DefaultMediaTypes[f]; !ok {
		return "", fmt.Errorf("localprint: unknown finish %q (glossy, luster, matte, baryta)", s)
	}
	return f, nil
}

// PrintOptions control BuildPrints.
type PrintOptions struct {
	Paper       Paper
	Orientation string  // "auto" (default), "portrait" or "landscape"
	Borderless  bool    // fill the sheet and overspray by OversprayMM
	Margin      float64 // white border for bordered prints, default 5 mm
}

// BuildPrints makes a "prints" project with one sheet per photo. Bordered
// prints fit the whole photo inside the margins; borderless prints fill the
// sheet using the photo's focal point and extend OversprayMM past each edge.
// With Orientation "auto" the sheet orientation follows the majority of
// photos.
func BuildPrints(photos []project.PhotoRef, o PrintOptions) (*project.Project, error) {
	if len(photos) == 0 {
		return nil, fmt.Errorf("localprint: no photos")
	}
	if o.Margin <= 0 {
		o.Margin = 5
	}
	landscape := false
	switch o.Orientation {
	case "landscape":
		landscape = true
	case "portrait":
	default:
		n := 0
		for _, p := range photos {
			if p.Width >= p.Height {
				n++
			}
		}
		landscape = n*2 > len(photos)
	}
	size := o.Paper.Size(landscape)
	p, err := project.New(project.Prints, "prints "+o.Paper.Key, project.CustomFormat)
	if err != nil {
		return nil, err
	}
	p.CustomSize = &size
	p.Photos = append(p.Photos, photos...)
	p.BleedMM = 0
	if o.Borderless {
		p.BleedMM = OversprayMM
	}
	for _, ph := range photos {
		var it project.Item
		if o.Borderless {
			it = project.Item{Kind: project.ItemPhoto, Photo: ph.SHA256, X: -OversprayMM, Y: -OversprayMM,
				W: size.W + 2*OversprayMM, H: size.H + 2*OversprayMM, Zoom: 1, FocusX: ph.FocusX, FocusY: ph.FocusY}
		} else {
			aw, ah := size.W-2*o.Margin, size.H-2*o.Margin
			ia := float64(ph.Width) / float64(ph.Height)
			w, h := aw, aw/ia
			if h > ah {
				w, h = ah*ia, ah
			}
			it = project.Item{Kind: project.ItemPhoto, Photo: ph.SHA256, X: (size.W - w) / 2, Y: (size.H - h) / 2, W: w, H: h,
				Crop: &project.Crop{X: 0, Y: 0, W: 1, H: 1}}
		}
		p.Pages = append(p.Pages, project.Page{Items: []project.Item{it}})
	}
	return p, nil
}

// PlanNUp picks the grid (cols x rows) and sheet orientation for n copies of
// a page on a sheet of the given paper, maximising the scale (ties prefer the
// sheet orientation that is closer to the page's own orientation).
func PlanNUp(page project.Size, sheet Paper, n int, gap, margin float64) (export.NUpSpec, float64, error) {
	if n < 1 {
		return export.NUpSpec{}, 0, fmt.Errorf("localprint: n-up count must be >= 1")
	}
	var best export.NUpSpec
	bestScale := -1.0
	for _, landscape := range []bool{false, true} {
		sz := sheet.Size(landscape)
		for cols := 1; cols <= n; cols++ {
			if n%cols != 0 {
				continue
			}
			spec := export.NUpSpec{Sheet: sz, Cols: cols, Rows: n / cols, Gap: gap, Margin: margin}
			scale, _, err := export.NUpPlan(page, spec)
			if err != nil {
				continue
			}
			if scale > bestScale+1e-9 {
				best, bestScale = spec, scale
			}
		}
	}
	if bestScale < 0 {
		return export.NUpSpec{}, 0, fmt.Errorf("localprint: %d pages of %.0f x %.0f mm do not fit on %s", n, page.W, page.H, sheet.Key)
	}
	return best, math.Round(bestScale*10000) / 10000, nil
}
