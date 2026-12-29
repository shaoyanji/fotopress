package pdf

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Face is a parsed TrueType font. It is immutable after creation and safe to
// share between documents and goroutines.
type Face struct {
	Name string
	raw  []byte
	sf   *sfnt.Font
	upem int
}

// ParseFace parses TrueType (glyf) font data.
func ParseFace(name string, ttf []byte) (*Face, error) {
	sf, err := sfnt.Parse(ttf)
	if err != nil {
		return nil, fmt.Errorf("pdf: parse font %s: %w", name, err)
	}
	return &Face{Name: name, raw: ttf, sf: sf, upem: int(sf.UnitsPerEm())}, nil
}

var (
	stdMu    sync.Mutex
	stdFaces = map[string]*Face{}
	stdData  = map[string][]byte{
		"sans":            goregular.TTF,
		"sans-bold":       gobold.TTF,
		"sans-italic":     goitalic.TTF,
		"sans-bolditalic": gobolditalic.TTF,
	}
)

// StdFace returns a bundled font: "sans", "sans-bold", "sans-italic" or
// "sans-bolditalic" (Go fonts, BSD-licensed). Unknown names fall back to
// "sans".
func StdFace(name string) *Face {
	stdMu.Lock()
	defer stdMu.Unlock()
	if _, ok := stdData[name]; !ok {
		name = "sans"
	}
	if f, ok := stdFaces[name]; ok {
		return f
	}
	f, err := ParseFace(name, stdData[name])
	if err != nil {
		panic(err) // bundled data is known-good
	}
	stdFaces[name] = f
	return f
}

// GlyphID returns the glyph index of r and whether the font has it.
func (f *Face) GlyphID(r rune) (uint16, bool) {
	var b sfnt.Buffer
	g, err := f.sf.GlyphIndex(&b, r)
	return uint16(g), err == nil && g != 0
}

// advance returns the advance width of a glyph in 1/1000 em.
func (f *Face) advance(b *sfnt.Buffer, g sfnt.GlyphIndex) float64 {
	adv, err := f.sf.GlyphAdvance(b, g, fixed.I(f.upem), font.HintingNone)
	if err != nil {
		return 0
	}
	return float64(adv) / 64 * 1000 / float64(f.upem)
}

// Width returns the width of s in points at the given size, including extra
// letter spacing (tracking, pt) between characters.
func (f *Face) Width(s string, sizePt, tracking float64) float64 {
	var b sfnt.Buffer
	var w float64
	n := 0
	for _, r := range s {
		g, err := f.sf.GlyphIndex(&b, r)
		if err != nil || g == 0 {
			g, _ = f.sf.GlyphIndex(&b, '?')
		}
		w += f.advance(&b, g) * sizePt / 1000
		n++
	}
	if n > 1 {
		w += tracking * float64(n-1)
	}
	return w
}

// embeddedFont is a Face used in one document.
type embeddedFont struct {
	face *Face
	ref  int
	res  string // resource name, e.g. "F1"
	used map[uint16]rune
}

// font returns (registering if needed) the embedded font for a face.
func (d *Doc) font(f *Face) *embeddedFont {
	if e, ok := d.faces[f]; ok {
		return e
	}
	e := &embeddedFont{face: f, ref: d.alloc(), res: fmt.Sprintf("F%d", len(d.fonts)+1), used: map[uint16]rune{}}
	d.faces[f] = e
	d.fonts = append(d.fonts, e)
	return e
}

// encode converts text to a hex string of 2-byte glyph IDs, recording usage.
func (e *embeddedFont) encode(d *Doc, s string) string {
	var b strings.Builder
	var buf sfnt.Buffer
	b.WriteByte('<')
	for _, r := range s {
		g, err := e.face.sf.GlyphIndex(&buf, r)
		if err != nil || g == 0 {
			d.warn("font %s has no glyph for %q (U+%04X); substituted '?'", e.face.Name, r, r)
			r = '?'
			g, _ = e.face.sf.GlyphIndex(&buf, r)
		}
		e.used[uint16(g)] = r
		fmt.Fprintf(&b, "%04X", uint16(g))
	}
	b.WriteByte('>')
	return b.String()
}

func (e *embeddedFont) write(d *Doc) error {
	f := e.face
	var buf sfnt.Buffer
	scale := func(v fixed.Int26_6) int { return int(float64(v) / 64 * 1000 / float64(f.upem)) }
	m, err := f.sf.Metrics(&buf, fixed.I(f.upem), font.HintingNone)
	if err != nil {
		return err
	}
	bb, err := f.sf.Bounds(&buf, fixed.I(f.upem), font.HintingNone)
	if err != nil {
		return err
	}
	fileRef, descRef, cidRef, uniRef := d.alloc(), d.alloc(), d.alloc(), d.alloc()
	ps := "AAAAAA+Go-" + strings.ReplaceAll(f.Name, " ", "")

	if err := d.stream(fileRef, fmt.Sprintf("/Length1 %d", len(f.raw)), f.raw, true); err != nil {
		return err
	}
	flags := 32 // nonsymbolic
	if strings.Contains(f.Name, "italic") {
		flags |= 64
	}
	italic := 0
	if flags&64 != 0 {
		italic = -12
	}
	desc := fmt.Sprintf("<< /Type /FontDescriptor /FontName /%s /Flags %d /FontBBox [%d %d %d %d] /ItalicAngle %d "+
		"/Ascent %d /Descent %d /CapHeight %d /StemV 80 /FontFile2 %d 0 R >>",
		ps, flags, scale(bb.Min.X), scale(-bb.Max.Y), scale(bb.Max.X), scale(-bb.Min.Y), italic,
		scale(m.Ascent), -scale(m.Descent), scale(m.CapHeight), fileRef)
	if err := d.object(descRef, desc); err != nil {
		return err
	}

	// Widths for used glyphs only.
	gids := make([]int, 0, len(e.used))
	for g := range e.used {
		gids = append(gids, int(g))
	}
	sort.Ints(gids)
	var w strings.Builder
	for _, g := range gids {
		fmt.Fprintf(&w, "%d [%s] ", g, fmtNum(f.advance(&buf, sfnt.GlyphIndex(g))))
	}
	cid := fmt.Sprintf("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /%s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> "+
		"/FontDescriptor %d 0 R /DW 1000 /W [%s] /CIDToGIDMap /Identity >>", ps, descRef, w.String())
	if err := d.object(cidRef, cid); err != nil {
		return err
	}

	// ToUnicode CMap.
	var cm strings.Builder
	cm.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	for i := 0; i < len(gids); i += 100 {
		end := min(i+100, len(gids))
		fmt.Fprintf(&cm, "%d beginbfchar\n", end-i)
		for _, g := range gids[i:end] {
			r := e.used[uint16(g)]
			if r > 0xFFFF {
				r = 0xFFFD
			}
			fmt.Fprintf(&cm, "<%04X> <%04X>\n", g, r)
		}
		cm.WriteString("endbfchar\n")
	}
	cm.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	if err := d.stream(uniRef, "", []byte(cm.String()), true); err != nil {
		return err
	}
	return d.object(e.ref, fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont /%s /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>", ps, cidRef, uniRef))
}
