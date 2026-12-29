package pdf

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/shaoyanji/fotopress/internal/imgutil"
	"github.com/shaoyanji/fotopress/internal/pdf/pdftest"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func newDoc(t *testing.T) (*Doc, *bytes.Buffer) {
	var buf bytes.Buffer
	d, err := NewDoc(&buf, Info{Title: "Größe: März"})
	if err != nil {
		t.Fatal(err)
	}
	return d, &buf
}

func finish(t *testing.T, d *Doc, buf *bytes.Buffer) *pdftest.Doc {
	t.Helper()
	size, sum, err := d.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(buf.Len()) {
		t.Errorf("size=%d buffer=%d", size, buf.Len())
	}
	m := md5.Sum(buf.Bytes())
	if sum != hex.EncodeToString(m[:]) {
		t.Errorf("md5 %s != %x", sum, m)
	}
	return pdftest.Parse(t, buf.Bytes())
}

// ---- tests ----

func TestBoxesExactInPoints(t *testing.T) {
	d, buf := newDoc(t)
	pg, err := d.NewPage(PageSpec{TrimW: 210, TrimH: 297, Bleed: 3})
	if err != nil {
		t.Fatal(err)
	}
	pg.FillRect(-3, -3, 216, 303, RGB{1, 0, 0}, 0)
	p := finish(t, d, buf)
	pages := p.Pages()
	if len(pages) != 1 {
		t.Fatalf("pages=%d", len(pages))
	}
	mb, bb, tb := pdftest.Box(pages[0].Dict, "MediaBox"), pdftest.Box(pages[0].Dict, "BleedBox"), pdftest.Box(pages[0].Dict, "TrimBox")
	k := 72 / 25.4
	wantMedia := [4]float64{0, 0, 216 * k, 303 * k}
	wantTrim := [4]float64{3 * k, 3 * k, 213 * k, 300 * k}
	for i := 0; i < 4; i++ {
		if !near(mb[i], wantMedia[i], 0.0001) || !near(bb[i], wantMedia[i], 0.0001) || !near(tb[i], wantTrim[i], 0.0001) {
			t.Fatalf("boxes media=%v bleed=%v trim=%v", mb, bb, tb)
		}
	}
	// Trim box is exactly A4 in points (595.2756 x 841.8898).
	if !near(tb[2]-tb[0], 595.2756, 0.001) || !near(tb[3]-tb[1], 841.8898, 0.001) {
		t.Errorf("trim size %v x %v", tb[2]-tb[0], tb[3]-tb[1])
	}
	if !strings.Contains(p.Trailer, "/ID [<") {
		t.Error("no ID")
	}
}

func TestMarksGrowMediaBox(t *testing.T) {
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 148, TrimH: 210, Bleed: 3, Marks: Marks{Crop: true, FoldXMM: []float64{74}, PunchYMM: 15}})
	pg.FillRect(0, 0, 10, 10, Black, 0)
	p := finish(t, d, buf)
	pgObj := p.Pages()[0]
	mb, bb, tb := pdftest.Box(pgObj.Dict, "MediaBox"), pdftest.Box(pgObj.Dict, "BleedBox"), pdftest.Box(pgObj.Dict, "TrimBox")
	k := 72 / 25.4
	if !near(mb[2], (148+6+20)*k, 0.001) || !near(bb[0], 10*k, 0.001) || !near(tb[0], 13*k, 0.001) || !near(tb[3]-tb[1], 210*k, 0.001) {
		t.Errorf("media=%v bleed=%v trim=%v", mb, bb, tb)
	}
	content := string(p.Ref(pgObj.Dict, "/Contents").Inflate(t))
	// 4 corners x 2 + 2 fold + 2 punch = 12 stroked lines.
	if n := strings.Count(content, " S Q"); n != 12 {
		t.Errorf("mark lines=%d want 12", n)
	}
}

func TestOutputIntentAndICC(t *testing.T) {
	d, buf := newDoc(t)
	_, _ = d.NewPage(PageSpec{TrimW: 100, TrimH: 100})
	p := finish(t, d, buf)
	cat := p.Objs[1].Dict
	if !strings.Contains(cat, "/OutputIntents") || !strings.Contains(cat, "sRGB IEC61966-2.1") {
		t.Errorf("catalog: %s", cat)
	}
	icc := p.Ref(cat, "/DestOutputProfile")
	if icc == nil || !strings.Contains(icc.Dict, "/N 3") {
		t.Fatal("no ICC stream")
	}
	prof := icc.Inflate(t)
	if err := checkICC(prof); err != nil {
		t.Error(err)
	}
	if !strings.Contains(p.Trailer, "/Info ") {
		t.Error("missing Info")
	}
	// Title with umlauts is UTF-16BE hex.
	infoObj := p.Ref(p.Trailer, "/Info")
	if !strings.Contains(infoObj.Dict, "<FEFF00470072") {
		t.Errorf("info: %s", infoObj.Dict)
	}
}

func checkICC(b []byte) error {
	if len(b) < 132 {
		return fmt.Errorf("profile too short")
	}
	if int(binary.BigEndian.Uint32(b)) != len(b) {
		return fmt.Errorf("size field %d != %d", binary.BigEndian.Uint32(b), len(b))
	}
	if string(b[36:40]) != "acsp" || string(b[16:20]) != "RGB " || string(b[20:24]) != "XYZ " || string(b[12:16]) != "mntr" {
		return fmt.Errorf("bad header signatures")
	}
	n := int(binary.BigEndian.Uint32(b[128:]))
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		e := b[132+12*i:]
		sig := string(e[:4])
		off, sz := int(binary.BigEndian.Uint32(e[4:])), int(binary.BigEndian.Uint32(e[8:]))
		if off%4 != 0 || off < 132+12*n || off+sz > len(b) {
			return fmt.Errorf("tag %s offset %d size %d out of range", sig, off, sz)
		}
		seen[sig] = true
	}
	for _, s := range []string{"desc", "cprt", "wtpt", "rXYZ", "gXYZ", "bXYZ", "rTRC", "gTRC", "bTRC"} {
		if !seen[s] {
			return fmt.Errorf("missing tag %s", s)
		}
	}
	// Primaries must sum to D50 white.
	sum := 0.0
	for _, s := range []string{"rXYZ", "gXYZ", "bXYZ"} {
		for i := 0; i < n; i++ {
			e := b[132+12*i:]
			if string(e[:4]) == s {
				off := int(binary.BigEndian.Uint32(e[4:]))
				sum += float64(int32(binary.BigEndian.Uint32(b[off+12:]))) / 65536 // Y
			}
		}
	}
	if !near(sum, 1.0, 0.001) {
		return fmt.Errorf("luminances sum %v", sum)
	}
	return nil
}

func jpegBytes(t testing.TB, w, h int, c color.Color) []byte {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if (x/8+y/8)%2 == 0 {
				m.Set(x, y, c)
			} else {
				m.Set(x, y, color.NRGBA{20, 20, 20, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation inserts an EXIF APP1 segment holding only Orientation.
func withOrientation(jpg []byte, o uint16) []byte {
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, byte(o >> 8), byte(o), 0, 0, 0, 0, 0, 0}
	ex := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, byte((len(ex) + 2) >> 8), byte(len(ex) + 2)}
	seg = append(seg, ex...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

func src(key string, w, h int, data []byte) ImageSource {
	return ImageSource{Key: key, W: w, H: h, Load: func() ([]byte, error) { return data, nil }}
}

func TestJPEGPassthroughIsByteExact(t *testing.T) {
	raw := jpegBytes(t, 400, 300, color.NRGBA{200, 50, 50, 255})
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 100, TrimH: 75, Bleed: 3})
	if err := pg.Image(src("a", 400, 300, raw), -3, -3, 106, 81, FullCrop, 0); err != nil {
		t.Fatal(err)
	}
	// Same image again: embedded once.
	pg2, _ := d.NewPage(PageSpec{TrimW: 100, TrimH: 75, Bleed: 3})
	_ = pg2.Image(src("a", 400, 300, raw), 0, 0, 50, 37.5, FullCrop, 0.5)
	p := finish(t, d, buf)
	if !bytes.Contains(buf.Bytes(), raw) {
		t.Error("JPEG bytes were modified (not byte-exact)")
	}
	if n := bytes.Count(buf.Bytes(), []byte("/DCTDecode")); n != 1 {
		t.Errorf("image embedded %d times", n)
	}
	content := string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	if !strings.Contains(content, "re W n") || !strings.Contains(content, "/Im1 Do") {
		t.Errorf("content: %s", content)
	}
	if !strings.Contains(string(p.Ref(p.Pages()[1].Dict, "/Contents").Inflate(t)), "/GS0_5 gs") {
		t.Error("alpha gs missing")
	}
}

// Property test: the matrix must place every stored pixel where
// imgutil.ApplyOrientation puts it.
func TestOrientationMatrixMatchesApplyOrientation(t *testing.T) {
	const sw, sh = 5, 3
	src := image.NewNRGBA(image.Rect(0, 0, sw, sh))
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			src.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 7, 255})
		}
	}
	for o := 1; o <= 8; o++ {
		disp := imgutil.ApplyOrientation(src, o)
		dw, dh := disp.Bounds().Dx(), disp.Bounds().Dy()
		// Place the displayed image on a page of dw x dh "pixel units" at (0,0).
		m := OrientationMatrix(o, 0, 0, float64(dw), float64(dh))
		for y := 0; y < sh; y++ {
			for x := 0; x < sw; x++ {
				s, tt := (float64(x)+0.5)/sw, 1-(float64(y)+0.5)/sh // PDF image space
				X := m[0]*s + m[2]*tt + m[4]
				Y := m[1]*s + m[3]*tt + m[5]
				col, row := int(math.Floor(X)), int(math.Floor(float64(dh)-Y))
				if col < 0 || col >= dw || row < 0 || row >= dh {
					t.Fatalf("o=%d pixel (%d,%d) lands outside: %v,%v", o, x, y, X, Y)
				}
				got := disp.At(col, row).(color.NRGBA)
				if got.R != uint8(x) || got.G != uint8(y) {
					t.Errorf("o=%d stored (%d,%d) landed on display (%d,%d) holding (%d,%d)", o, x, y, col, row, got.R, got.G)
				}
			}
		}
	}
}

func TestEXIFOrientationIsHonouredOnPassthrough(t *testing.T) {
	raw := withOrientation(jpegBytes(t, 40, 20, color.NRGBA{10, 200, 10, 255}), 6)
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 100, TrimH: 100})
	// Display is 20x40 px (portrait) in a 20x40 mm frame at (10,10).
	if err := pg.Image(src("rot", 20, 40, raw), 10, 10, 20, 40, FullCrop, 0); err != nil {
		t.Fatal(err)
	}
	p := finish(t, d, buf)
	if !bytes.Contains(buf.Bytes(), raw) {
		t.Error("expected untouched JPEG with EXIF")
	}
	content := string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	k := MMToPt
	// Orientation 6: a=0, b=-H, c=W, d=0 in PDF points.
	want := fmt.Sprintf("0 %s %s 0 ", fmtNum(-40*k), fmtNum(20*k))
	if !strings.Contains(content, want) {
		t.Errorf("expected rotation matrix %q in\n%s", want, content)
	}
	// Image dict keeps stored (unrotated) size 40x20.
	img := p.Objs[len(p.Objs)] // not reliable; search instead
	_ = img
	found := false
	for _, o := range p.Objs {
		if strings.Contains(o.Dict, "/Subtype /Image") && strings.Contains(o.Dict, "/Width 40 /Height 20") {
			found = true
		}
	}
	if !found {
		t.Error("stored dimensions altered")
	}
}

func TestPNGAlphaSMask(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for x := 0; x < 4; x++ {
		m.SetNRGBA(x, 0, color.NRGBA{255, 0, 0, uint8(x * 85)})
		m.SetNRGBA(x, 1, color.NRGBA{0, 0, 255, 255})
	}
	var pb bytes.Buffer
	_ = png.Encode(&pb, m)
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 50, TrimH: 50})
	if err := pg.Image(src("p", 4, 2, pb.Bytes()), 5, 5, 40, 20, FullCrop, 0); err != nil {
		t.Fatal(err)
	}
	// Opaque PNG must not get an SMask.
	op := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	draw := func() { op.Pix = bytes.Repeat([]byte{9, 9, 9, 255}, 4) }
	draw()
	var ob bytes.Buffer
	_ = png.Encode(&ob, op)
	_ = pg.Image(src("o", 2, 2, ob.Bytes()), 5, 30, 10, 10, FullCrop, 0)
	p := finish(t, d, buf)
	var withMask, without int
	for _, o := range p.Objs {
		if !strings.Contains(o.Dict, "/Subtype /Image") || !strings.Contains(o.Dict, "/DeviceRGB") {
			continue
		}
		if strings.Contains(o.Dict, "/SMask") {
			withMask++
			mask := p.Ref(o.Dict, "/SMask")
			a := mask.Inflate(t)
			want := []byte{0, 85, 170, 255, 255, 255, 255, 255}
			if !bytes.Equal(a, want) {
				t.Errorf("alpha=%v want %v", a, want)
			}
			rgb := o.Inflate(t)
			if len(rgb) != 24 || rgb[0] != 255 || rgb[1] != 0 {
				t.Errorf("rgb=%v", rgb)
			}
		} else {
			without++
		}
	}
	if withMask != 1 || without != 1 {
		t.Errorf("withMask=%d without=%d", withMask, without)
	}
}

func TestDownsampleAboveMaxDPI(t *testing.T) {
	raw := jpegBytes(t, 2400, 1600, color.NRGBA{30, 90, 200, 255})
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 50.8, TrimH: 50.8}) // 2 inches wide
	// 2400 px over 2 in = 1200 DPI > 450 => resample to 300 DPI = 600 px for 2in.
	if err := pg.Image(src("big", 2400, 1600, withOrientation(raw, 1)), 0, 0, 50.8, 33.8667, FullCrop, 0); err != nil {
		t.Fatal(err)
	}
	p := finish(t, d, buf)
	if bytes.Contains(buf.Bytes(), raw[100:600]) {
		t.Error("original JPEG should not be embedded after downsampling")
	}
	ok := false
	for _, o := range p.Objs {
		if strings.Contains(o.Dict, "/Width 600 /Height 400") && strings.Contains(o.Dict, "/DCTDecode") {
			ok = true
		}
	}
	if !ok {
		t.Error("expected 600x400 re-encoded JPEG")
	}
	// At exactly 300 DPI nothing is resampled.
	raw2 := jpegBytes(t, 600, 400, color.NRGBA{30, 90, 200, 255})
	d2, buf2 := newDoc(t)
	pg2, _ := d2.NewPage(PageSpec{TrimW: 50.8, TrimH: 50.8})
	_ = pg2.Image(src("ok", 600, 400, raw2), 0, 0, 50.8, 33.8667, FullCrop, 0)
	finish(t, d2, buf2)
	if !bytes.Contains(buf2.Bytes(), raw2) {
		t.Error("300 DPI image must be untouched")
	}
}

func TestDownsampleAppliesOrientation(t *testing.T) {
	// 1200x600 stored with orientation 6 => displayed 600x1200. Frame 25.4 mm wide => 600 DPI.
	raw := withOrientation(jpegBytes(t, 1200, 600, color.NRGBA{200, 200, 0, 255}), 6)
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 40, TrimH: 60})
	if err := pg.Image(src("r", 600, 1200, raw), 0, 0, 25.4, 50.8, FullCrop, 0); err != nil {
		t.Fatal(err)
	}
	p := finish(t, d, buf)
	found := false
	for _, o := range p.Objs {
		if strings.Contains(o.Dict, "/Width 300 /Height 600") {
			found = true
		}
	}
	if !found {
		t.Error("re-encoded image should be oriented (portrait 300x600)")
	}
	content := string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	// Matrix must be the identity orientation (no rotation terms).
	if !regexp.MustCompile(`cm /Im1 Do`).MatchString(content) || strings.Contains(content, " 0 -") && false {
		t.Error("unexpected content")
	}
	if !regexp.MustCompile(`\n[\d.]+ 0 0 [\d.]+ [\d.]+ [\d.]+ cm /Im1 Do`).MatchString(content) {
		t.Errorf("expected axis-aligned matrix after baking in orientation:\n%s", content)
	}
}

func TestJPEGScanAndFallbackDecision(t *testing.T) {
	raw := jpegBytes(t, 33, 17, color.NRGBA{1, 2, 3, 255})
	ji, err := scanJPEG(raw)
	if err != nil || ji.W != 33 || ji.H != 17 || ji.Components != 3 || ji.SOF != 0xC0 || !ji.passthroughOK() {
		t.Fatalf("%+v %v", ji, err)
	}
	for _, bad := range []jpegInfo{
		{W: 1, H: 1, Components: 4, Precision: 8, SOF: 0xC0},  // CMYK
		{W: 1, H: 1, Components: 3, Precision: 12, SOF: 0xC1}, // 12-bit
		{W: 1, H: 1, Components: 3, Precision: 8, SOF: 0xC9},  // arithmetic
		{W: 1, H: 1, Components: 3, Precision: 8, SOF: 0xC3},  // lossless
	} {
		if bad.passthroughOK() {
			t.Errorf("%+v should not pass through", bad)
		}
	}
	for _, in := range [][]byte{nil, {1, 2, 3, 4}, raw[:20]} {
		if _, err := scanJPEG(in); err == nil {
			t.Errorf("expected error for %d bytes", len(in))
		}
	}
	// Progressive (0xC2) is accepted for passthrough.
	if !(jpegInfo{W: 1, H: 1, Components: 3, Precision: 8, SOF: 0xC2}).passthroughOK() {
		t.Error("progressive should pass through")
	}
}

func TestCropClipsAndPositions(t *testing.T) {
	raw := jpegBytes(t, 100, 100, color.NRGBA{1, 2, 3, 255})
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 100, TrimH: 100})
	// Show the right half of the image in a 50x100 frame at (10, 20).
	if err := pg.Image(src("c", 100, 100, raw), 10, 20, 50, 100, Crop{0.5, 0, 0.5, 1}, 0); err != nil {
		t.Fatal(err)
	}
	if err := pg.Image(src("c", 100, 100, raw), 0, 0, 10, 10, Crop{0, 0, 0, 1}, 0); err == nil {
		t.Error("empty crop must fail")
	}
	p := finish(t, d, buf)
	content := string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	k := MMToPt
	// Full image is 100 mm wide, left edge at x = 10 - 0.5*100 = -40 mm.
	want := fmt.Sprintf("%s 0 0 %s %s ", fmtNum(100*k), fmtNum(100*k), fmtNum(-40*k))
	if !strings.Contains(content, want) {
		t.Errorf("want %q in\n%s", want, content)
	}
}

func TestGermanTextEncoding(t *testing.T) {
	phrases := []string{
		"März 2027", "Mariä Himmelfahrt", "Buß- und Bettag", "Ä Ö Ü ä ö ü ß €",
		"Tag der Deutschen Einheit", "Größe: 10 € – schön", "Heilige Drei Könige",
	}
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 210, TrimH: 297})
	for i, s := range phrases {
		pg.Text(StdFace("sans"), 12, 20, 20+float64(i)*10, s, TextOpts{Color: Black})
	}
	pg.Text(StdFace("sans-bold"), 12, 20, 200, "Fett: Ü", TextOpts{Align: "center", Rotate: 90, Shadow: true, Opacity: 0.8, Tracking: 0.5})
	p := finish(t, d, buf)
	got := p.PageText(t, p.Pages()[0])
	if len(got) < len(phrases) {
		t.Fatalf("decoded %d strings: %q", len(got), got)
	}
	for i, s := range phrases {
		if got[i] != s {
			t.Errorf("text %d: got %q want %q", i, got[i], s)
		}
	}
	if len(d.Warnings()) != 0 {
		t.Errorf("unexpected warnings: %v", d.Warnings())
	}
	// No glyph may map to .notdef (GID 0) for German characters.
	for _, r := range "ÄÖÜäöüß€–" {
		if _, ok := StdFace("sans").GlyphID(r); !ok {
			t.Errorf("Go Regular has no glyph for %q", r)
		}
		if _, ok := StdFace("sans-bold").GlyphID(r); !ok {
			t.Errorf("Go Bold has no glyph for %q", r)
		}
	}
	// Font program embedded and referenced.
	var haveFile bool
	for _, o := range p.Objs {
		if strings.Contains(o.Dict, "/FontFile2") && strings.Contains(o.Dict, "/FontDescriptor") {
			haveFile = true
		}
	}
	if !haveFile {
		t.Error("no embedded font file")
	}
	content := string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	if !strings.Contains(content, "/GS0_8 gs") || !strings.Contains(content, "0.5 Tc") {
		t.Errorf("opacity/tracking missing:\n%s", content)
	}
}

func TestMissingGlyphWarnsAndSubstitutes(t *testing.T) {
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 100, TrimH: 100})
	pg.Text(StdFace("sans"), 10, 10, 10, "A日B", TextOpts{})
	p := finish(t, d, buf)
	if len(d.Warnings()) != 1 || !strings.Contains(d.Warnings()[0], "U+65E5") {
		t.Errorf("warnings=%v", d.Warnings())
	}
	if got := p.PageText(t, p.Pages()[0]); len(got) != 1 || got[0] != "A?B" {
		t.Errorf("got %q", got)
	}
}

func TestTextWidth(t *testing.T) {
	f := StdFace("sans")
	w1 := f.Width("Hello", 10, 0)
	w2 := f.Width("Hello", 20, 0)
	if w1 <= 10 || w1 > 40 || !near(w2, 2*w1, 0.001) {
		t.Errorf("widths %v %v", w1, w2)
	}
	if !near(f.Width("Hello", 10, 1)-w1, 4, 0.0001) {
		t.Error("tracking should add (n-1)*tracking")
	}
	if f.Width("", 10, 0) != 0 || StdFace("nonexistent") != StdFace("sans") {
		t.Error("empty / fallback")
	}
	if StdFace("sans-bold").Width("Hello", 10, 0) <= w1 {
		t.Error("bold should be wider")
	}
}

func TestFinishErrors(t *testing.T) {
	d, _ := newDoc(t)
	if _, _, err := d.Finish(); err == nil {
		t.Error("empty document must fail")
	}
	d2, _ := newDoc(t)
	_, _ = d2.NewPage(PageSpec{TrimW: 10, TrimH: 10})
	_, _, _ = d2.Finish()
	if _, _, err := d2.Finish(); err == nil {
		t.Error("double finish must fail")
	}
	if _, err := d2.NewPage(PageSpec{TrimW: 10, TrimH: 10}); err == nil {
		t.Error("page after finish must fail")
	}
	d3, _ := newDoc(t)
	if _, err := d3.NewPage(PageSpec{TrimW: 0, TrimH: 10}); err == nil {
		t.Error("zero size must fail")
	}
}

func TestColorsAndNumbers(t *testing.T) {
	if c := ParseColor("#ff8000", Black); !near(c.R, 1, 1e-9) || !near(c.G, 128.0/255, 1e-9) || c.B != 0 {
		t.Errorf("%+v", c)
	}
	if ParseColor("", White) != White || ParseColor("#zzzzzz", White) != White || ParseColor("#fff", White) != White {
		t.Error("fallbacks")
	}
	for in, want := range map[float64]string{0: "0", 1.5: "1.5", -0.00001: "0", 2.00004: "2", 595.27559: "595.2756"} {
		if got := fmtNum(in); got != want {
			t.Errorf("fmtNum(%v)=%q want %q", in, got, want)
		}
	}
	if textString("a(b)") != `(a\(b\))` || !strings.HasPrefix(textString("ä"), "<FEFF00E4") {
		t.Error("textString")
	}
}

func TestFourEdgeBleedExtendsFlushEdges(t *testing.T) {
	raw := jpegBytes(t, 400, 300, color.NRGBA{9, 9, 9, 255})
	render := func(mode BleedMode) string {
		d, buf := newDoc(t)
		pg, _ := d.NewPage(PageSpec{TrimW: 100, TrimH: 75, Bleed: 3.175, BleedMode: mode})
		// Frame flush with the left (binding) edge, bleeding past the others.
		if err := pg.Image(src("a", 400, 300, raw), 0, -3.175, 103.175, 81.35, FullCrop, 0); err != nil {
			t.Fatal(err)
		}
		p := finish(t, d, buf)
		return string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	}
	three, four := render(ThreeEdge), render(FourEdge)
	k := MMToPt
	// Clip rectangle x: trim offset (3.175) + frame x.
	if !strings.Contains(three, fmtNum(3.175*k)+" ") || !strings.Contains(four, fmtNum(0)+" ") {
		t.Logf("three:\n%s\nfour:\n%s", three, four)
	}
	re := regexp.MustCompile(`([\d.]+) ([\d.]+) ([\d.]+) ([\d.]+) re W n`)
	m3, m4 := re.FindStringSubmatch(three), re.FindStringSubmatch(four)
	if m3 == nil || m4 == nil {
		t.Fatal("no clip rect")
	}
	x3, _ := strconv.ParseFloat(m3[1], 64)
	x4, _ := strconv.ParseFloat(m4[1], 64)
	w3, _ := strconv.ParseFloat(m3[3], 64)
	w4, _ := strconv.ParseFloat(m4[3], 64)
	if !near(x3-x4, 3.175*k, 0.01) || !near(w4-w3, 3.175*k, 0.01) {
		t.Errorf("four-edge should start 3.175 mm further left and be that much wider: x %v->%v w %v->%v", x3, x4, w3, w4)
	}
}

func TestCellScalesAndClips(t *testing.T) {
	raw := jpegBytes(t, 400, 300, color.NRGBA{9, 9, 9, 255})
	d, buf := newDoc(t)
	pg, _ := d.NewPage(PageSpec{TrimW: 297, TrimH: 210})
	pg.Cell(0, 0, 148.5, 210, 0.5, func() {
		pg.FillRect(0, 0, 297, 420, Black, 0) // local page is 297 x 420
		_ = pg.Image(src("a", 400, 300, raw), 10, 10, 100, 75, FullCrop, 0)
	})
	pg.FillRect(200, 10, 5, 5, White, 0) // restored coordinate system
	p := finish(t, d, buf)
	c := string(p.Ref(p.Pages()[0].Dict, "/Contents").Inflate(t))
	if !strings.Contains(c, "0.5 0 0 0.5 0 0 cm") {
		t.Errorf("missing cell transform:\n%s", c)
	}
	// Local page is 420 mm tall: its top edge is y = 420 mm = 1190.55 pt.
	if !strings.Contains(c, "0 1190.5512 841.8898 1190.5512 re f") && !strings.Contains(c, " 841.8898 1190.5512 re f") {
		t.Errorf("local fill not positioned in cell space:\n%s", c)
	}
	if strings.Count(c, "\nq\n")+strings.Count(c, "q\n") < 2 || strings.Count(c, "Q") < 2 {
		t.Error("q/Q not balanced")
	}
}

func TestNoOutputIntent(t *testing.T) {
	d, buf := newDoc(t)
	d.NoOutputIntent = true
	_, _ = d.NewPage(PageSpec{TrimW: 50, TrimH: 50})
	p := finish(t, d, buf)
	if strings.Contains(p.Objs[1].Dict, "OutputIntent") || bytes.Contains(buf.Bytes(), []byte("DestOutputProfile")) {
		t.Error("output intent must be omitted")
	}
	if len(p.Objs) > 0 {
		for _, o := range p.Objs {
			if strings.Contains(o.Dict, "/N 3") {
				t.Error("ICC stream must be omitted")
			}
		}
	}
}

func TestICCProfileStructure(t *testing.T) {
	prof := SRGBProfile()
	if err := checkICC(prof); err != nil {
		t.Fatal(err)
	}
	if len(prof)%4 != 0 {
		t.Errorf("profile length %d not 4-byte aligned", len(prof))
	}
	// Every tag offset and size must be consistent and the table must not overlap the header.
	n := int(binary.BigEndian.Uint32(prof[128:]))
	end := 0
	for i := 0; i < n; i++ {
		e := prof[132+12*i:]
		off, sz := int(binary.BigEndian.Uint32(e[4:])), int(binary.BigEndian.Uint32(e[8:]))
		if off%4 != 0 {
			t.Errorf("tag %s offset %d unaligned", e[:4], off)
		}
		if off+sz > end {
			end = off + sz
		}
	}
	if (end+3)/4*4 != len(prof) {
		t.Errorf("tags end at %d (padded %d) but profile is %d bytes", end, (end+3)/4*4, len(prof))
	}
	// TRC curve is monotonic and ends at 65535.
	for i := 0; i < n; i++ {
		e := prof[132+12*i:]
		if string(e[:4]) != "rTRC" {
			continue
		}
		off := int(binary.BigEndian.Uint32(e[4:]))
		cnt := int(binary.BigEndian.Uint32(prof[off+8:]))
		prev := -1
		for k := 0; k < cnt; k++ {
			v := int(binary.BigEndian.Uint16(prof[off+12+2*k:]))
			if v < prev {
				t.Fatal("TRC not monotonic")
			}
			prev = v
		}
		if prev != 65535 || binary.BigEndian.Uint16(prof[off+12:]) != 0 {
			t.Errorf("TRC endpoints wrong: last=%d", prev)
		}
	}
}
