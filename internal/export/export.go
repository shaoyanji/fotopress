// Package export renders a project to print-ready PDFs. Photobooks can be
// written as one combined PDF (cover page first) or as separate wraparound
// cover and single-page interior PDFs; calendars are always one PDF.
package export

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Mode selects how a photobook is split into files.
type Mode int

const (
	// Combined writes cover and interior into a single PDF (cover first).
	Combined Mode = iota
	// Separate writes <base>-cover.pdf (one wraparound page) and
	// <base>-interior.pdf (single pages, never spreads), as Lulu requires.
	Separate
)

// Role says what a rendered file contains.
type Role string

const (
	RoleCombined Role = "combined"
	RoleCover    Role = "cover"
	RoleInterior Role = "interior"
)

// Options configure export.
type Options struct {
	Mode  Mode
	Marks pdf.Marks // printer's marks; zero value = none

	// SpineMM overrides the project's spine width (e.g. a provider figure).
	SpineMM float64
	// WrapMM overrides the cover wrap allowance; nil uses the binding default.
	WrapMM *float64

	// Load reads the bytes of a photo. Default: os.ReadFile(ref.Path).
	Load func(ref project.PhotoRef) ([]byte, error)

	MaxDPI, TargetDPI float64 // 0 = pdf defaults (450 / 300)

	// Cover overrides the estimated cover size with provider-reported
	// dimensions (spine, wrap and total size).
	Cover *layout.CoverDimensions
	// BleedMM overrides the project's bleed (e.g. 3.175 for Lulu).
	BleedMM float64
	// BleedMode selects three- or four-edge bleed for interior pages.
	BleedMode pdf.BleedMode
	// NoOutputIntent omits the sRGB output intent.
	NoOutputIntent bool
}

// File describes one written PDF.
type File struct {
	Role     Role
	Path     string
	Pages    int
	Bytes    int64
	MD5      string // 32-char hex, as required by Prodigi asset checksums
	SHA256   string
	Warnings []string
}

// Result is returned by Export.
type Result struct {
	Files     []File
	Preflight project.Report
	SpineMM   float64
}

func (o *Options) load(ref project.PhotoRef) ([]byte, error) {
	if o.Load != nil {
		return o.Load(ref)
	}
	return os.ReadFile(ref.Path)
}

// Export writes the project's PDFs into outDir as <base>.pdf (combined and
// calendars) or <base>-cover.pdf and <base>-interior.pdf.
func Export(p *project.Project, outDir, base string, o Options) (*Result, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	roles := []Role{RoleCombined}
	if p.Type == project.Photobook && o.Mode == Separate {
		roles = []Role{RoleCover, RoleInterior}
	}
	res := &Result{Preflight: project.Preflight(p), SpineMM: spine(p, o)}
	for _, r := range roles {
		name := base + ".pdf"
		if r != RoleCombined {
			name = base + "-" + string(r) + ".pdf"
		}
		path := filepath.Join(outDir, name)
		f, err := writeFile(p, r, path, o)
		if err != nil {
			for _, done := range res.Files {
				_ = os.Remove(done.Path)
			}
			return nil, err
		}
		res.Files = append(res.Files, f)
	}
	return res, nil
}

func writeFile(p *project.Project, r Role, path string, o Options) (File, error) {
	tmp := path + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return File{}, err
	}
	sh := sha256.New()
	f, err := Render(p, r, io.MultiWriter(out, sh), o)
	cerr := out.Close()
	if err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return File{}, err
	}
	f.Path = path
	f.SHA256 = hex.EncodeToString(sh.Sum(nil))
	return f, nil
}

func spine(p *project.Project, o Options) float64 {
	if o.Cover != nil {
		return o.Cover.SpineMM
	}
	if o.SpineMM > 0 {
		return o.SpineMM
	}
	if p.SpineMM > 0 {
		return p.SpineMM
	}
	return layout.SpineWidthMM(len(p.Pages), p.Binding, p.PaperGSM)
}

func wrap(p *project.Project, o Options) float64 {
	if o.WrapMM != nil {
		return *o.WrapMM
	}
	return layout.DefaultWrapMM(p.Binding)
}

// Render writes one PDF of the given role to w.
func Render(p *project.Project, role Role, w io.Writer, o Options) (File, error) {
	size, err := p.TrimSize()
	if err != nil {
		return File{}, err
	}
	if role != RoleCombined && p.Type != project.Photobook {
		return File{}, fmt.Errorf("export: role %q only applies to photobooks", role)
	}
	bleed := p.BleedMM
	if o.BleedMM > 0 {
		bleed = o.BleedMM
	}
	if bleed <= 0 {
		bleed = project.DefaultBleedMM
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
	pages := 0

	if p.Type == project.Photobook && (role == RoleCover || role == RoleCombined) {
		sp := spine(p, o)
		g := layout.NewCoverGeometry(size, sp, wrap(p, o), bleed)
		if o.Cover != nil {
			var err error
			if g, err = layout.NewCoverGeometryFromDims(size, *o.Cover, bleed); err != nil {
				return File{}, err
			}
		}
		pg, err := doc.NewPage(pdf.PageSpec{TrimW: g.W, TrimH: g.H, Bleed: bleed, Marks: marksFor(o.Marks, p, nil)})
		if err != nil {
			return File{}, err
		}
		pg.FillRect(-bleed, -bleed, g.W+2*bleed, g.H+2*bleed, pdf.ParseColor(coverOf(p).Color, pdf.White), 0)
		if err := r.items(pg, coverItems(p, g, refs)); err != nil {
			return File{}, err
		}
		pages++
	}
	if role == RoleInterior || role == RoleCombined {
		for i, page := range p.Pages {
			pg, err := doc.NewPage(pdf.PageSpec{TrimW: size.W, TrimH: size.H, Bleed: bleed, BleedMode: o.BleedMode, Marks: marksFor(o.Marks, p, &i)})
			if err != nil {
				return File{}, err
			}
			if page.Background != "" {
				pg.FillRect(-bleed, -bleed, size.W+2*bleed, size.H+2*bleed, pdf.ParseColor(page.Background, pdf.White), 0)
			}
			if err := r.items(pg, page.Items); err != nil {
				return File{}, fmt.Errorf("page %d: %w", i+1, err)
			}
			pages++
		}
	}
	if pages == 0 {
		return File{}, errors.New("export: nothing to render")
	}
	n, sum, err := doc.Finish()
	if err != nil {
		return File{}, err
	}
	return File{Role: role, Pages: pages, Bytes: n, MD5: sum, Warnings: doc.Warnings()}, nil
}

func marksFor(m pdf.Marks, p *project.Project, _ *int) pdf.Marks {
	if m.Crop && p.Type == project.Calendar && p.Calendar != nil && p.Calendar.PunchMM > 0 && m.PunchYMM == 0 {
		m.PunchYMM = p.Calendar.PunchMM
	}
	return m
}

type renderer struct {
	doc  *pdf.Doc
	refs map[string]project.PhotoRef
	opt  Options
}

func (r *renderer) items(pg *pdf.Page, items []project.Item) error {
	for i, it := range items {
		switch it.Kind {
		case project.ItemPhoto:
			ref, ok := r.refs[it.Photo]
			if !ok {
				return fmt.Errorf("item %d: photo %.12s not in project", i, it.Photo)
			}
			c := it.ResolveCrop(ref.Width, ref.Height)
			src := pdf.ImageSource{Key: ref.SHA256, W: ref.Width, H: ref.Height,
				Load: func() ([]byte, error) { return r.opt.load(ref) }}
			if err := pg.Image(src, it.X, it.Y, it.W, it.H, pdf.Crop{X: c.X, Y: c.Y, W: c.W, H: c.H}, it.Opacity); err != nil {
				return fmt.Errorf("item %d: %w", i, err)
			}
			drawBorder(pg, it)
		case project.ItemText:
			drawText(pg, it)
		case project.ItemRect:
			pg.FillRect(it.X, it.Y, it.W, it.H, pdf.ParseColor(it.Color, pdf.Black), it.Opacity)
			drawBorder(pg, it)
		default:
			return fmt.Errorf("item %d: unknown kind %q", i, it.Kind)
		}
	}
	return nil
}

// drawBorder paints a frame of it.BorderMM inside the item's rectangle.
func drawBorder(pg *pdf.Page, it project.Item) {
	b := it.BorderMM
	if b <= 0 || b*2 >= it.W || b*2 >= it.H {
		return
	}
	c := pdf.ParseColor(it.BorderColor, pdf.White)
	pg.FillRect(it.X, it.Y, it.W, b, c, 0)
	pg.FillRect(it.X, it.Y+it.H-b, it.W, b, c, 0)
	pg.FillRect(it.X, it.Y+b, b, it.H-2*b, c, 0)
	pg.FillRect(it.X+it.W-b, it.Y+b, b, it.H-2*b, c, 0)
}

// ascentFactor places the baseline of top-aligned text: baseline = Y + 0.8 em.
const ascentFactor = 0.8

func drawText(pg *pdf.Page, it project.Item) {
	size := it.SizePt
	if size <= 0 {
		size = 10
	}
	sizeMM := size / pdf.MMToPt
	face := pdf.StdFace(it.Font)
	o := pdf.TextOpts{Color: pdf.ParseColor(it.Color, pdf.ParseColor("#222222", pdf.Black)), Align: it.Align,
		Rotate: it.Rotate, Opacity: it.Opacity, Tracking: it.Tracking, Shadow: it.Shadow}
	var x, y float64
	if it.Rotate == 0 {
		switch it.Align {
		case "center":
			x = it.X + it.W/2
		case "right":
			x = it.X + it.W
		default:
			x = it.X
		}
		y = it.Y + ascentFactor*sizeMM
	} else {
		// Rotated text is centred on its box; the baseline sits 0.35 em below
		// the centre line in the text's own frame.
		o.Align = "center"
		cx, cy := it.X+it.W/2, it.Y+it.H/2
		th := it.Rotate * math.Pi / 180
		dy := 0.35 * sizeMM
		x = cx + dy*math.Sin(th)
		y = cy + dy*math.Cos(th)
	}
	pg.Text(face, size, x, y, it.Text, o)
}

func coverOf(p *project.Project) project.Cover {
	if p.Cover != nil {
		return *p.Cover
	}
	return project.Cover{Title: p.Name}
}

// coverItems builds the wraparound cover content in flat-cover trim
// coordinates.
func coverItems(p *project.Project, g layout.CoverGeometry, refs map[string]project.PhotoRef) []project.Item {
	c := coverOf(p)
	textColor := c.TextColor
	if textColor == "" {
		textColor = "#222222"
	}
	var items []project.Item
	hasPhoto := false
	if ref, ok := refs[c.Photo]; ok && c.Photo != "" {
		hasPhoto = true
		fx, fy := g.FrontX, -g.Bleed
		items = append(items, project.Item{Kind: project.ItemPhoto, Photo: ref.SHA256, X: fx, Y: fy,
			W: g.W + g.Bleed - fx, H: g.H + 2*g.Bleed, Zoom: 1, FocusX: ref.FocusX, FocusY: ref.FocusY})
	}
	if hasPhoto && textColor == "#222222" {
		textColor = "#ffffff"
	}
	u := g.PageW / 210
	cx := g.FrontX + g.PageW/2
	fit := func(text, font string, size, maxW float64) float64 {
		for size > 6 && pdf.StdFace(font).Width(text, size, 0)/pdf.MMToPt > maxW {
			size -= 0.5
		}
		return size
	}
	if c.Title != "" {
		sz := fit(c.Title, "sans-bold", 36*u, g.PageW*0.8)
		items = append(items, project.Item{Kind: project.ItemText, Text: c.Title, Font: "sans-bold", SizePt: sz, Align: "center",
			X: cx - g.PageW*0.4, Y: g.Wrap + g.PageH*0.16, W: g.PageW * 0.8, H: sz / pdf.MMToPt * 1.2, Color: textColor, Shadow: hasPhoto})
	}
	if c.Subtitle != "" {
		sz := fit(c.Subtitle, "sans", 16*u, g.PageW*0.8)
		items = append(items, project.Item{Kind: project.ItemText, Text: c.Subtitle, Font: "sans", SizePt: sz, Align: "center",
			X: cx - g.PageW*0.4, Y: g.Wrap + g.PageH*0.16 + 18*u, W: g.PageW * 0.8, H: sz / pdf.MMToPt * 1.2, Color: textColor, Shadow: hasPhoto})
	}
	if g.Spine >= 6 {
		txt := c.SpineText
		if txt == "" {
			txt = c.Title
		}
		if txt != "" {
			sz := math.Min(14, g.Spine*0.5/0.3528*0.8)
			sz = fit(txt, "sans-bold", sz, g.PageH*0.8)
			items = append(items, project.Item{Kind: project.ItemText, Text: txt, Font: "sans-bold", SizePt: sz, Rotate: -90,
				X: g.SpineX, Y: g.Wrap, W: g.Spine, H: g.PageH, Color: "#222222"})
		}
	}
	if c.BackText != "" {
		lines := strings.Split(c.BackText, "\n")
		for i, l := range lines {
			items = append(items, project.Item{Kind: project.ItemText, Text: l, Font: "sans", SizePt: 10 * u, Align: "center",
				X: g.BackX + g.PageW*0.1, Y: g.Wrap + g.PageH*0.75 + float64(i)*5*u, W: g.PageW * 0.8, H: 5 * u, Color: "#222222"})
		}
	}
	return items
}
