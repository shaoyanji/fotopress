// Package pdftest is a minimal PDF reader for tests: it validates the
// cross-reference table, exposes objects and streams, page boxes, and decodes
// page text through each font's /ToUnicode map like a viewer would.
package pdftest

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Obj is an indirect object.
type Obj struct {
	Num    int
	Dict   string // dictionary / body text (before any stream)
	Stream []byte // raw stream data, possibly compressed
}

// Doc is a parsed PDF.
type Doc struct {
	Raw     []byte
	Objs    map[int]*Obj
	Trailer string
}

var reLength = regexp.MustCompile(`/Length (\d+)`)

// Parse reads raw as a PDF written by this repository's writer and fails the
// test if the header, trailer, xref table or stream lengths are inconsistent.
func Parse(t testing.TB, raw []byte) *Doc {
	t.Helper()
	d := &Doc{Raw: raw, Objs: map[int]*Obj{}}
	if !bytes.HasPrefix(raw, []byte("%PDF-1.7\n")) || !bytes.HasSuffix(raw, []byte("%%EOF\n")) {
		t.Fatalf("bad header/trailer")
	}
	i := bytes.LastIndex(raw, []byte("startxref\n"))
	if i < 0 {
		t.Fatal("no startxref")
	}
	var xpos int64
	fmt.Sscanf(string(raw[i+len("startxref\n"):]), "%d", &xpos)
	if !bytes.HasPrefix(raw[xpos:], []byte("xref\n")) {
		t.Fatalf("startxref %d does not point at xref", xpos)
	}
	var first, n int
	rest := raw[xpos+5:]
	fmt.Sscanf(string(rest), "%d %d", &first, &n)
	rest = rest[bytes.IndexByte(rest, '\n')+1:]
	for k := 1; k < n; k++ {
		line := rest[k*20 : (k+1)*20]
		if line[19] != '\n' || line[17] != 'n' {
			t.Fatalf("xref entry %d malformed: %q", k, line)
		}
		off, _ := strconv.ParseInt(string(line[:10]), 10, 64)
		if !bytes.HasPrefix(raw[off:], []byte(fmt.Sprintf("%d 0 obj\n", k))) {
			t.Fatalf("xref entry %d offset %d does not point at its object", k, off)
		}
		body := raw[off:]
		body = body[bytes.IndexByte(body, '\n')+1:]
		o := &Obj{Num: k}
		end := bytes.Index(body, []byte("endobj"))
		if si := bytes.Index(body, []byte("\nstream\n")); si >= 0 && si < end {
			o.Dict = string(body[:si])
			m := reLength.FindStringSubmatch(o.Dict)
			l, _ := strconv.Atoi(m[1])
			start := si + len("\nstream\n")
			o.Stream = body[start : start+l]
			if !bytes.HasPrefix(body[start+l:], []byte("\nendstream\nendobj\n")) {
				t.Fatalf("object %d: stream length wrong", k)
			}
		} else {
			o.Dict = string(body[:end-1])
		}
		d.Objs[k] = o
	}
	d.Trailer = string(rest[n*20:])
	return d
}

// Inflate returns the decompressed stream of a Flate object.
func (o *Obj) Inflate(t testing.TB) []byte {
	t.Helper()
	zr, err := zlib.NewReader(bytes.NewReader(o.Stream))
	if err != nil {
		t.Fatalf("obj %d: %v", o.Num, err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("obj %d inflate: %v", o.Num, err)
	}
	return b
}

// Pages returns the page objects in document order (page tree /Kids order).
func (d *Doc) Pages() []*Obj {
	root := d.Objs[2]
	var out []*Obj
	for _, m := range regexp.MustCompile(`(\d+) 0 R`).FindAllStringSubmatch(root.Dict[strings.Index(root.Dict, "/Kids"):], -1) {
		n, _ := strconv.Atoi(m[1])
		out = append(out, d.Objs[n])
	}
	return out
}

// Ref resolves "<key> N 0 R" inside dict.
func (d *Doc) Ref(dict, key string) *Obj {
	m := regexp.MustCompile(key + ` (\d+) 0 R`).FindStringSubmatch(dict)
	if m == nil {
		return nil
	}
	n, _ := strconv.Atoi(m[1])
	return d.Objs[n]
}

// Box parses a page box such as "TrimBox" from a page dictionary.
func Box(dict, name string) [4]float64 {
	var b [4]float64
	m := regexp.MustCompile(`/` + name + ` \[([^\]]+)\]`).FindStringSubmatch(dict)
	if m == nil {
		return b
	}
	for i, f := range strings.Fields(m[1]) {
		b[i], _ = strconv.ParseFloat(f, 64)
	}
	return b
}

// Content returns the decompressed content stream of a page.
func (d *Doc) Content(t testing.TB, page *Obj) string {
	t.Helper()
	return string(d.Ref(page.Dict, "/Contents").Inflate(t))
}

// PageText decodes the text of a page the way a viewer would: hex glyph IDs
// in each Tj are mapped through the font's /ToUnicode CMap.
func (d *Doc) PageText(t testing.TB, page *Obj) []string {
	t.Helper()
	content := d.Content(t, page)
	maps := map[string]map[string]rune{}
	for _, fr := range regexp.MustCompile(`/(F\d+) (\d+) 0 R`).FindAllStringSubmatch(page.Dict, -1) {
		n, _ := strconv.Atoi(fr[2])
		uni := d.Ref(d.Objs[n].Dict, "/ToUnicode")
		if uni == nil {
			t.Fatalf("font %s lacks ToUnicode", fr[1])
		}
		cm := map[string]rune{}
		for _, m := range regexp.MustCompile(`<([0-9A-F]{4})> <([0-9A-F]{4})>`).FindAllStringSubmatch(string(uni.Inflate(t)), -1) {
			v, _ := strconv.ParseUint(m[2], 16, 32)
			cm[m[1]] = rune(v)
		}
		maps[fr[1]] = cm
	}
	var out []string
	for _, m := range regexp.MustCompile(`BT /(F\d+) [\d.]+ Tf [^\n]*? Tm <([0-9A-F]*)> Tj ET`).FindAllStringSubmatch(content, -1) {
		var sb strings.Builder
		h := m[2]
		for i := 0; i+4 <= len(h); i += 4 {
			r, ok := maps[m[1]][h[i:i+4]]
			if !ok {
				t.Fatalf("glyph %s not in ToUnicode of %s", h[i:i+4], m[1])
			}
			sb.WriteRune(r)
		}
		out = append(out, sb.String())
	}
	return out
}
