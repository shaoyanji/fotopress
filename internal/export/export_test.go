package export

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/ingest"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/pdf/pdftest"
	"github.com/shaoyanji/fotopress/internal/project"
)

// fixture JPEG with EXIF DateTimeOriginal and Orientation.
func fixtureJPEG(t testing.TB, seed, w, h int, orientation uint16, taken time.Time) []byte {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*3 + y*5 + seed*37) % 256)
			if (x/20+y/20+seed)%2 == 0 {
				m.SetNRGBA(x, y, color.NRGBA{v, 255 - v, uint8(seed * 20), 255})
			} else {
				m.SetNRGBA(x, y, color.NRGBA{uint8(seed * 9), v, 255 - v, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 88}); err != nil {
		t.Fatal(err)
	}
	// TIFF (big endian): IFD0 {Orientation, ExifIFD ptr}; ExifIFD {DateTimeOriginal}.
	dt := append([]byte(taken.Format("2006:01:02 15:04:05")), 0)
	var tf bytes.Buffer
	tf.Write([]byte{'M', 'M', 0, 42, 0, 0, 0, 8})
	tf.Write([]byte{0, 2})
	tf.Write([]byte{0x01, 0x12, 0, 3, 0, 0, 0, 1, byte(orientation >> 8), byte(orientation), 0, 0})
	tf.Write([]byte{0x87, 0x69, 0, 4, 0, 0, 0, 1, 0, 0, 0, 38})
	tf.Write([]byte{0, 0, 0, 0})
	tf.Write([]byte{0, 1})
	tf.Write([]byte{0x90, 0x03, 0, 2, 0, 0, 0, byte(len(dt)), 0, 0, 0, 56})
	tf.Write([]byte{0, 0, 0, 0})
	tf.Write(dt)
	ex := append([]byte("Exif\x00\x00"), tf.Bytes()...)
	seg := []byte{0xFF, 0xE1, byte((len(ex) + 2) >> 8), byte(len(ex) + 2)}
	seg = append(seg, ex...)
	out := append([]byte{}, b.Bytes()[:2]...)
	out = append(out, seg...)
	return append(out, b.Bytes()[2:]...)
}

func fixtures(t *testing.T, dir string, n int) map[string][]byte {
	files := map[string][]byte{}
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		w, h, o := 360, 240, uint16(1)
		switch {
		case i%5 == 1:
			w, h, o = 360, 240, 6 // stored landscape, displays portrait
		case i%7 == 3:
			w, h = 240, 360
		case i == n-1:
			w, h = 720, 240 // panorama 3:1
		}
		at := base.Add(time.Duration(i/10)*30*time.Hour + time.Duration(i%10)*17*time.Minute)
		data := fixtureJPEG(t, i, w, h, o, at)
		name := filepath.Join(dir, fmt.Sprintf("img%03d.jpg", i))
		if err := os.WriteFile(name, data, 0o644); err != nil {
			t.Fatal(err)
		}
		files[name] = data
	}
	return files
}

func ingestAll(t *testing.T, dir string) []*ingest.Photo {
	ph, err := ingest.Scan(context.Background(), []string{dir}, ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return ph
}

// outDir returns a temp dir, or a persistent sub-directory of
// $FOTOPRESS_SAMPLE_DIR so the generated PDFs can be inspected by hand.
func outDir(t *testing.T, name string) string {
	if d := os.Getenv("FOTOPRESS_SAMPLE_DIR"); d != "" {
		d = filepath.Join(d, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	return t.TempDir()
}

func md5hex(b []byte) string { s := md5.Sum(b); return hex.EncodeToString(s[:]) }
func sha256hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func bookFromPhotos(t *testing.T, phs []*ingest.Photo, binding project.Binding) *project.Project {
	p, err := project.New(project.Photobook, "Urlaub Südtirol – Größe", "a4-landscape")
	if err != nil {
		t.Fatal(err)
	}
	p.Binding = binding
	p.AddPhotos(phs)
	p.MarkBursts(ingest.ClusterBursts(phs))
	pages, err := layout.AutoBook(p.Photos, layout.BookOptions{Size: project.Formats[p.Format], Binding: binding, FullBleed: true, Captions: true})
	if err != nil {
		t.Fatal(err)
	}
	p.Pages = pages
	p.Cover = &project.Cover{Title: "Südtirol 2026", Subtitle: "Mariä Himmelfahrt & Größenwahn", SpineText: "Südtirol 2026", Photo: p.Photos[0].SHA256, BackText: "Fotos: Familie Müller\nGedruckt auf 170 g/m²"}
	return p
}

func TestEndToEndPhotobookCombinedAndSeparate(t *testing.T) {
	dir := t.TempDir()
	files := fixtures(t, dir, 33)
	phs := ingestAll(t, dir)
	if len(phs) != 33 {
		t.Fatalf("ingested %d", len(phs))
	}
	p := bookFromPhotos(t, phs, project.Hardcover)
	out := outDir(t, "book")

	// ---- combined ----
	res, err := Export(p, out, "book", Options{Mode: Combined})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Role != RoleCombined || res.Files[0].Pages != len(p.Pages)+1 {
		t.Fatalf("files=%+v", res.Files)
	}
	f := res.Files[0]
	raw, _ := os.ReadFile(f.Path)
	if f.MD5 != md5hex(raw) || len(f.MD5) != 32 || f.SHA256 != sha256hex(raw) || f.Bytes != int64(len(raw)) {
		t.Errorf("checksums wrong: %+v", f)
	}
	doc := pdftest.Parse(t, raw)
	pages := doc.Pages()
	if len(pages) != len(p.Pages)+1 {
		t.Fatalf("pdf pages=%d", len(pages))
	}
	// Cover page geometry: 2*297 + spine + 2*wrap wide, 210 + 2*wrap tall, + bleed.
	k := pdf.MMToPt
	sp := layout.SpineWidthMM(len(p.Pages), project.Hardcover, p.PaperGSM)
	wrap := layout.DefaultWrapMM(project.Hardcover)
	tb := pdftest.Box(pages[0].Dict, "TrimBox")
	wantW, wantH := (2*297+sp+2*wrap)*k, (210+2*wrap)*k
	if math.Abs((tb[2]-tb[0])-wantW) > 0.01 || math.Abs((tb[3]-tb[1])-wantH) > 0.01 {
		t.Errorf("cover trim %.3f x %.3f want %.3f x %.3f", tb[2]-tb[0], tb[3]-tb[1], wantW, wantH)
	}
	if math.Abs(res.SpineMM-sp) > 1e-9 {
		t.Errorf("spine %v want %v", res.SpineMM, sp)
	}
	// Interior pages are exactly A4 landscape with 3 mm bleed.
	it := pdftest.Box(pages[1].Dict, "TrimBox")
	mb := pdftest.Box(pages[1].Dict, "MediaBox")
	if math.Abs((it[2]-it[0])-297*k) > 0.01 || math.Abs((it[3]-it[1])-210*k) > 0.01 || math.Abs(mb[2]-303*k) > 0.01 {
		t.Errorf("interior boxes trim=%v media=%v", it, mb)
	}
	// Cover text decodes cleanly.
	text := strings.Join(doc.PageText(t, pages[0]), "|")
	for _, want := range []string{"Südtirol 2026", "Mariä Himmelfahrt & Größenwahn", "Fotos: Familie Müller", "Gedruckt auf 170 g/m²"} {
		if !strings.Contains(text, want) {
			t.Errorf("cover text missing %q in %q", want, text)
		}
	}
	// Caption on the first interior page.
	if got := strings.Join(doc.PageText(t, pages[1]), "|"); !strings.Contains(got, "Juni 2026") {
		t.Errorf("caption missing: %q", got)
	}
	// Every original JPEG that was placed is embedded byte-for-byte (including
	// EXIF), and rotated photos use a non-axis-aligned matrix.
	placed := map[string]bool{}
	for _, pg := range p.Pages {
		for _, it := range pg.Items {
			if it.Kind == project.ItemPhoto {
				placed[it.Photo] = true
			}
		}
	}
	embedded := 0
	for _, ph := range p.Photos {
		if !placed[ph.SHA256] {
			continue
		}
		if !bytes.Contains(raw, files[ph.Path]) {
			t.Errorf("%s not embedded unchanged", filepath.Base(ph.Path))
		}
		embedded++
	}
	if embedded == 0 || bytes.Count(raw, []byte("/DCTDecode")) < embedded {
		t.Errorf("embedded=%d dct=%d", embedded, bytes.Count(raw, []byte("/DCTDecode")))
	}
	rotated := regexp.MustCompile(`\n0 -[\d.]+ [\d.]+ 0 [\d.-]+ [\d.-]+ cm /Im`)
	var nRot int
	for _, pg := range pages {
		nRot += len(rotated.FindAllString(doc.Content(t, pg), -1))
	}
	if nRot == 0 {
		t.Error("no EXIF-rotated placements found although fixtures include orientation 6")
	}
	if len(res.Files[0].Warnings) != 0 {
		t.Errorf("font warnings: %v", res.Files[0].Warnings)
	}

	// ---- separate ----
	res2, err := Export(p, out, "lulu", Options{Mode: Separate})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Files) != 2 || res2.Files[0].Role != RoleCover || res2.Files[1].Role != RoleInterior {
		t.Fatalf("files=%+v", res2.Files)
	}
	if res2.Files[0].Pages != 1 || res2.Files[1].Pages != len(p.Pages) {
		t.Errorf("page counts %d / %d", res2.Files[0].Pages, res2.Files[1].Pages)
	}
	for _, f := range res2.Files {
		raw, _ := os.ReadFile(f.Path)
		if f.MD5 != md5hex(raw) {
			t.Errorf("%s md5 mismatch", f.Role)
		}
		pdftest.Parse(t, raw)
	}
	if !strings.HasSuffix(res2.Files[0].Path, "lulu-cover.pdf") || !strings.HasSuffix(res2.Files[1].Path, "lulu-interior.pdf") {
		t.Errorf("names: %s %s", res2.Files[0].Path, res2.Files[1].Path)
	}
	// Every interior page of the separate file is a single page (never a spread).
	iraw, _ := os.ReadFile(res2.Files[1].Path)
	idoc := pdftest.Parse(t, iraw)
	for i, pg := range idoc.Pages() {
		b := pdftest.Box(pg.Dict, "TrimBox")
		if math.Abs((b[2]-b[0])-297*k) > 0.01 {
			t.Errorf("interior page %d is %v pt wide", i, b[2]-b[0])
		}
	}
	// Spine override (provider-reported) changes the cover width.
	res3, err := Export(p, out, "override", Options{Mode: Separate, SpineMM: 12.5})
	if err != nil {
		t.Fatal(err)
	}
	craw, _ := os.ReadFile(res3.Files[0].Path)
	cb := pdftest.Box(pdftest.Parse(t, craw).Pages()[0].Dict, "TrimBox")
	if math.Abs((cb[2]-cb[0])-(2*297+12.5+2*wrap)*k) > 0.01 {
		t.Errorf("spine override ignored: %v", cb[2]-cb[0])
	}
}

func TestEndToEndCalendar2027(t *testing.T) {
	dir := t.TempDir()
	fixtures(t, dir, 26)
	phs := ingestAll(t, dir)
	p, _ := project.New(project.Calendar, "Kalender 2027", "a4-portrait")
	p.AddPhotos(phs)
	p.Calendar = &project.CalendarSettings{StartYear: 2027, StartMonth: 1, WeekStart: int(time.Monday), ISOWeeks: true, Region: "DE-BW", PunchMM: 15,
		Events: []calendar.Event{{Month: time.March, Day: 12, Label: "Müllers Hochzeitstag", Color: "#e91e63"}}}
	pages, err := layout.AutoCalendar(p.Photos, layout.CalendarOptions{Size: project.Formats[p.Format], Settings: *p.Calendar, Cover: true})
	if err != nil {
		t.Fatal(err)
	}
	p.Pages = pages
	res, err := Export(p, outDir(t, "calendar"), "cal", Options{Marks: pdf.Marks{Crop: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Pages != 13 {
		t.Fatalf("%+v", res.Files)
	}
	raw, _ := os.ReadFile(res.Files[0].Path)
	doc := pdftest.Parse(t, raw)
	pgs := doc.Pages()
	k := pdf.MMToPt
	// With marks: media 210+6+20 wide; trim still exactly A4.
	mb, tb := pdftest.Box(pgs[1].Dict, "MediaBox"), pdftest.Box(pgs[1].Dict, "TrimBox")
	if math.Abs(mb[2]-236*k) > 0.01 || math.Abs((tb[2]-tb[0])-210*k) > 0.01 || math.Abs((tb[3]-tb[1])-297*k) > 0.01 {
		t.Errorf("media=%v trim=%v", mb, tb)
	}
	// Punch mark line present: 4 corners*2 + 2 punch = 10 stroked lines.
	if n := strings.Count(doc.Content(t, pgs[1]), " S Q"); n != 10 {
		t.Errorf("mark lines=%d want 10", n)
	}
	all := map[int]string{}
	for i, pg := range pgs {
		all[i] = strings.Join(doc.PageText(t, pg), "|")
	}
	checks := map[int][]string{
		0:  {"Kalender 2027"},
		1:  {"Januar", "2027", "Neujahr", "Heilige Drei Könige", "KW", "53"},
		3:  {"März", "Karfreitag", "Ostermontag", "Müllers Hochzeitstag"},
		4:  {"April"},
		8:  {"August"},
		10: {"Oktober", "Tag der Deutsch"},
		11: {"November", "Allerheiligen"},
		12: {"Dezember", "1. Weihnachtstag", "2. Weihnachtstag"},
	}
	for page, wants := range checks {
		for _, w := range wants {
			if !strings.Contains(all[page], w) {
				t.Errorf("page %d lacks %q:\n%s", page, w, all[page])
			}
		}
	}
	if len(res.Files[0].Warnings) != 0 {
		t.Errorf("warnings %v", res.Files[0].Warnings)
	}
	if !res.Preflight.OK() {
		for _, i := range res.Preflight.Issues {
			if i.Severity == project.Error {
				t.Logf("preflight error (fixture photos are tiny): %s", i.Message)
				break
			}
		}
	}
	// Mojibake guard: no Latin-1/UTF-8 confusion sequences anywhere.
	for i, s := range all {
		for _, bad := range []string{"Ã", "Â", "�"} {
			if strings.Contains(s, bad) {
				t.Errorf("page %d contains mojibake %q", i, bad)
			}
		}
	}
}

func TestExportErrorsLeaveNoFiles(t *testing.T) {
	p, _ := project.New(project.Photobook, "x", "a4-portrait")
	p.Photos = []project.PhotoRef{{Path: "/nonexistent/x.jpg", SHA256: "aa", Width: 100, Height: 100}}
	p.Pages = []project.Page{{Items: []project.Item{{Kind: project.ItemPhoto, Photo: "aa", X: 0, Y: 0, W: 50, H: 50}}}, {}}
	out := t.TempDir()
	if _, err := Export(p, out, "bad", Options{Mode: Separate}); err == nil {
		t.Fatal("expected error for missing photo file")
	}
	ents, _ := os.ReadDir(out)
	if len(ents) != 0 {
		t.Errorf("leftover files: %v", ents)
	}
	p.Pages[0].Items[0].Photo = "unknown"
	if _, err := Export(p, out, "bad", Options{}); err == nil {
		t.Error("expected error for unknown photo reference")
	}
	cal, _ := project.New(project.Calendar, "c", "a4-portrait")
	var buf bytes.Buffer
	if _, err := Render(cal, RoleCover, &buf, Options{}); err == nil {
		t.Error("cover role must fail for calendars")
	}
	if _, err := Render(cal, RoleCombined, &buf, Options{}); err == nil {
		t.Error("empty calendar must fail")
	}
}

func TestDownsamplingKeepsHugeImagesSmall(t *testing.T) {
	// A 3000x2000 photo on an A6-ish tiny frame is far above 450 DPI.
	data := fixtureJPEG(t, 1, 3000, 2000, 1, time.Now())
	sum := sha256hex(data)
	p, _ := project.New(project.Photobook, "x", "a5-portrait")
	p.Photos = []project.PhotoRef{{Path: "mem", SHA256: sum, Width: 3000, Height: 2000}}
	p.Pages = []project.Page{{Items: []project.Item{{Kind: project.ItemPhoto, Photo: sum, X: 10, Y: 10, W: 60, H: 40}}}, {}}
	var buf bytes.Buffer
	f, err := Render(p, RoleInterior, &buf, Options{Load: func(project.PhotoRef) ([]byte, error) { return data, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if int(f.Bytes) >= len(data) {
		t.Errorf("pdf (%d bytes) should be smaller than the original (%d)", f.Bytes, len(data))
	}
	if bytes.Contains(buf.Bytes(), data[200:400]) {
		t.Error("original JPEG embedded despite excessive resolution")
	}
}

func memProject(t *testing.T, format string, pages int, photoBytes []byte) (*project.Project, Options) {
	sum := sha256hex(photoBytes)
	p, _ := project.New(project.Photobook, "n", format)
	p.Photos = []project.PhotoRef{{Path: "mem", SHA256: sum, Width: 360, Height: 240}}
	for i := 0; i < pages; i++ {
		p.Pages = append(p.Pages, project.Page{Items: []project.Item{
			{Kind: project.ItemPhoto, Photo: sum, X: 10, Y: 10, W: 90, H: 60},
			{Kind: project.ItemText, Text: fmt.Sprintf("Seite %d – Größe", i+1), X: 10, Y: 100, W: 100, H: 8, SizePt: 12},
		}})
	}
	return p, Options{Load: func(project.PhotoRef) ([]byte, error) { return photoBytes, nil }}
}

func TestNUpPlanAndRender(t *testing.T) {
	a5 := project.Formats["a5-portrait"]
	scale, cells, err := NUpPlan(a5, NUpSpec{Sheet: project.Size{W: 297, H: 210}, Cols: 2, Rows: 1})
	if err != nil || scale != 1 || len(cells) != 2 || math.Abs(cells[1].X-cells[0].X-148) > 1e-9 || math.Abs(cells[0].X-0.5) > 1e-9 {
		t.Fatalf("2xA5 on A4: scale=%v cells=%+v err=%v", scale, cells, err)
	}
	scale, cells, _ = NUpPlan(project.Size{W: 100, H: 150}, NUpSpec{Sheet: project.Formats["a4-portrait"], Cols: 2, Rows: 2})
	if scale >= 1 || scale < 0.98 || len(cells) != 4 {
		t.Errorf("4x10x15 on A4 should shrink slightly: %v", scale)
	}
	for _, c := range cells {
		if c.X < -1e-9 || c.Y < -1e-9 || c.X+c.W > 210+1e-9 || c.Y+c.H > 297+1e-9 {
			t.Errorf("cell off sheet: %+v", c)
		}
	}
	if _, _, err := NUpPlan(a5, NUpSpec{Sheet: project.Size{W: 50, H: 50}, Cols: 0, Rows: 1}); err == nil {
		t.Error("zero columns must fail")
	}
	if _, _, err := NUpPlan(a5, NUpSpec{Sheet: project.Size{W: 50, H: 50}, Cols: 2, Rows: 1, Margin: 30}); err == nil {
		t.Error("no room must fail")
	}

	data := fixtureJPEG(t, 3, 360, 240, 1, time.Now())
	p, opt := memProject(t, "a5-portrait", 5, data)
	var buf bytes.Buffer
	f, err := RenderNUp(p, NUpSpec{Sheet: project.Size{W: 297, H: 210}, Cols: 2, Rows: 1}, &buf, opt)
	if err != nil {
		t.Fatal(err)
	}
	if f.Pages != 3 { // 5 pages, 2 per sheet
		t.Errorf("sheets=%d want 3", f.Pages)
	}
	doc := pdftest.Parse(t, buf.Bytes())
	pg := doc.Pages()[0]
	tb := pdftest.Box(pg.Dict, "TrimBox")
	if math.Abs((tb[2]-tb[0])-297*pdf.MMToPt) > 0.01 {
		t.Errorf("sheet width %v", tb[2]-tb[0])
	}
	text := strings.Join(doc.PageText(t, pg), "|")
	if !strings.Contains(text, "Seite 1 – Größe") || !strings.Contains(text, "Seite 2 – Größe") {
		t.Errorf("text %q", text)
	}
	if got := strings.Join(doc.PageText(t, doc.Pages()[2]), "|"); !strings.Contains(got, "Seite 5") || strings.Contains(got, "Seite 6") {
		t.Errorf("last sheet %q", got)
	}
	if n := strings.Count(doc.Content(t, pg), " cm\n"); n < 3 {
		t.Errorf("expected cell transforms, got %d cm", n)
	}
}

func TestProviderCoverDimensionsOverrideEstimate(t *testing.T) {
	data := fixtureJPEG(t, 3, 360, 240, 1, time.Now())
	p, opt := memProject(t, "a4-landscape", 24, data)
	p.Binding = project.Hardcover
	opt.Cover = &layout.CoverDimensions{TotalW: 2*297 + 11.7 + 2*18 + 2*3, TotalH: 210 + 2*18 + 2*3, SpineMM: 11.7}
	var buf bytes.Buffer
	f, err := Render(p, RoleCover, &buf, opt)
	if err != nil {
		t.Fatal(err)
	}
	doc := pdftest.Parse(t, buf.Bytes())
	tb := pdftest.Box(doc.Pages()[0].Dict, "TrimBox")
	if math.Abs((tb[2]-tb[0])-(2*297+11.7+36)*pdf.MMToPt) > 0.01 || math.Abs((tb[3]-tb[1])-(210+36)*pdf.MMToPt) > 0.01 {
		t.Errorf("cover trim %v x %v", tb[2]-tb[0], tb[3]-tb[1])
	}
	if f.Pages != 1 {
		t.Error(f.Pages)
	}
	// Too-small dimensions are rejected.
	opt.Cover = &layout.CoverDimensions{TotalW: 300, TotalH: 220, SpineMM: 5}
	if _, err := Render(p, RoleCover, &bytes.Buffer{}, opt); err == nil {
		t.Error("undersized cover dimensions must fail")
	}
}

func TestFourEdgeBleedInteriorAndBleedOverride(t *testing.T) {
	data := fixtureJPEG(t, 3, 360, 240, 1, time.Now())
	p, opt := memProject(t, "a4-landscape", 2, data)
	sum := p.Photos[0].SHA256
	// Page 0 is right-hand: the photo is flush with its left (binding) edge.
	p.Pages[0].Items = []project.Item{{Kind: project.ItemPhoto, Photo: sum, X: 0, Y: -3.175, W: 300.175, H: 216.35, Zoom: 1}}
	clip := regexp.MustCompile(`([\d.]+) ([\d.]+) ([\d.]+) ([\d.]+) re W n`)
	width := func(mode pdf.BleedMode) (x, w float64) {
		var buf bytes.Buffer
		o := opt
		o.BleedMM, o.BleedMode = 3.175, mode
		if _, err := Render(p, RoleInterior, &buf, o); err != nil {
			t.Fatal(err)
		}
		doc := pdftest.Parse(t, buf.Bytes())
		m := clip.FindStringSubmatch(doc.Content(t, doc.Pages()[0]))
		fmt.Sscan(m[1], &x)
		fmt.Sscan(m[3], &w)
		mb := pdftest.Box(doc.Pages()[0].Dict, "MediaBox")
		if math.Abs(mb[2]-(297+2*3.175)*pdf.MMToPt) > 0.01 {
			t.Errorf("bleed override ignored: media %v", mb[2])
		}
		return
	}
	x3, w3 := width(pdf.ThreeEdge)
	x4, w4 := width(pdf.FourEdge)
	if math.Abs((x3-x4)-3.175*pdf.MMToPt) > 0.01 || math.Abs((w4-w3)-3.175*pdf.MMToPt) > 0.01 {
		t.Errorf("four-edge should extend the binding edge: x %v->%v w %v->%v", x3, x4, w3, w4)
	}
}

func TestItemBorderIsDrawn(t *testing.T) {
	data := fixtureJPEG(t, 3, 360, 240, 1, time.Now())
	p, opt := memProject(t, "a4-landscape", 2, data)
	p.Pages[0].Items[0].BorderMM, p.Pages[0].Items[0].BorderColor = 2, "#ff0000"
	count := func(page int) int {
		var buf bytes.Buffer
		if _, err := Render(p, RoleInterior, &buf, opt); err != nil {
			t.Fatal(err)
		}
		doc := pdftest.Parse(t, buf.Bytes())
		return strings.Count(doc.Content(t, doc.Pages()[page]), "1 0 0 rg")
	}
	if n := count(0); n != 4 {
		t.Errorf("border rectangles on bordered page: %d want 4", n)
	}
	if n := count(1); n != 0 {
		t.Errorf("unbordered page has %d red fills", n)
	}
	// Absurd widths are ignored instead of covering the photo.
	p.Pages[0].Items[0].BorderMM = 60
	if n := count(0); n != 0 {
		t.Errorf("oversized border drawn: %d", n)
	}
}
