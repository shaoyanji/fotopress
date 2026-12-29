// Package pdf is a small pure-Go PDF 1.7 writer for print production. It
// streams objects to an io.Writer as they are completed, embeds JPEGs without
// recompression where possible, supports PNG alpha via /SMask, embeds
// TrueType fonts as CIDFontType2 with a /ToUnicode map, and emits exact
// MediaBox/TrimBox/BleedBox values plus an sRGB output intent.
package pdf

import (
	"bytes"
	"compress/zlib"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
)

// MMToPt converts millimetres to PDF points.
const MMToPt = 72.0 / 25.4

// Info is the document information dictionary.
type Info struct {
	Title    string
	Author   string
	Producer string // default "fotopress"
}

// Doc is a PDF document being written. It is not safe for concurrent use.
type Doc struct {
	w       *countingWriter
	next    int
	offsets map[int]int64
	pages   []int
	page    *Page
	info    Info
	done    bool

	faces  map[*Face]*embeddedFont
	fonts  []*embeddedFont
	images map[string]*imageObj
	nImg   int

	// MaxDPI is the effective resolution above which images are resampled
	// down to TargetDPI instead of being embedded untouched.
	MaxDPI, TargetDPI float64

	// NoOutputIntent omits the sRGB output intent and its ICC profile, as a
	// fallback for printers that reject it.
	NoOutputIntent bool

	warnings []string
}

const (
	catalogObj = 1
	pagesObj   = 2
)

type countingWriter struct {
	w io.Writer
	n int64
	h hash.Hash
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	c.h.Write(p[:n])
	return n, err
}

// NewDoc starts a document and writes the PDF header to w.
func NewDoc(w io.Writer, info Info) (*Doc, error) {
	if info.Producer == "" {
		info.Producer = "fotopress"
	}
	d := &Doc{
		w:       &countingWriter{w: w, h: md5.New()},
		next:    3,
		offsets: map[int]int64{},
		info:    info,
		faces:   map[*Face]*embeddedFont{},
		images:  map[string]*imageObj{},
		MaxDPI:  450, TargetDPI: 300,
	}
	_, err := d.w.Write([]byte("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n"))
	return d, err
}

// Warnings returns non-fatal problems such as characters without a glyph.
func (d *Doc) Warnings() []string { return d.warnings }

func (d *Doc) warn(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	for _, w := range d.warnings {
		if w == msg {
			return
		}
	}
	d.warnings = append(d.warnings, msg)
}

func (d *Doc) alloc() int {
	n := d.next
	d.next++
	return n
}

func (d *Doc) writeRaw(b []byte) error {
	_, err := d.w.Write(b)
	return err
}

// object writes "n 0 obj <body> endobj".
func (d *Doc) object(n int, body string) error {
	d.offsets[n] = d.w.n
	_, err := fmt.Fprintf(d.w, "%d 0 obj\n%s\nendobj\n", n, body)
	return err
}

// stream writes a stream object. dict holds extra dictionary entries without
// the enclosing << >> and without /Length. If compress is true the data is
// Flate-compressed and /Filter /FlateDecode is added.
func (d *Doc) stream(n int, dict string, data []byte, compress bool) error {
	if compress {
		var b bytes.Buffer
		zw := zlib.NewWriter(&b)
		if _, err := zw.Write(data); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		data = b.Bytes()
		dict += " /Filter /FlateDecode"
	}
	d.offsets[n] = d.w.n
	if _, err := fmt.Fprintf(d.w, "%d 0 obj\n<< %s /Length %d >>\nstream\n", n, dict, len(data)); err != nil {
		return err
	}
	if _, err := d.w.Write(data); err != nil {
		return err
	}
	_, err := io.WriteString(d.w, "\nendstream\nendobj\n")
	return err
}

// Finish closes the open page, writes fonts, catalog, xref and trailer, and
// returns the number of bytes written and the MD5 of the whole file.
func (d *Doc) Finish() (size int64, md5hex string, err error) {
	if d.done {
		return 0, "", errors.New("pdf: document already finished")
	}
	d.done = true
	if d.page != nil {
		if err := d.page.Close(); err != nil {
			return 0, "", err
		}
	}
	if len(d.pages) == 0 {
		return 0, "", errors.New("pdf: document has no pages")
	}
	for _, f := range d.fonts {
		if err := f.write(d); err != nil {
			return 0, "", err
		}
	}
	iccRef := 0
	if !d.NoOutputIntent {
		iccRef = d.alloc()
		if err := d.stream(iccRef, "/N 3 /Alternate /DeviceRGB", SRGBProfile(), true); err != nil {
			return 0, "", err
		}
	}
	infoRef := d.alloc()
	info := "<< /Producer " + textString(d.info.Producer)
	if d.info.Title != "" {
		info += " /Title " + textString(d.info.Title)
	}
	if d.info.Author != "" {
		info += " /Author " + textString(d.info.Author)
	}
	info += " >>"
	if err := d.object(infoRef, info); err != nil {
		return 0, "", err
	}

	var kids strings.Builder
	for _, k := range d.pages {
		fmt.Fprintf(&kids, "%d 0 R ", k)
	}
	if err := d.object(pagesObj, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(d.pages), kids.String())); err != nil {
		return 0, "", err
	}
	cat := fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesObj)
	if !d.NoOutputIntent {
		cat = fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R /OutputIntents [ << /Type /OutputIntent /S /GTS_PDFX "+
			"/OutputConditionIdentifier (sRGB IEC61966-2.1) /Info (sRGB IEC61966-2.1) /DestOutputProfile %d 0 R >> ] >>", pagesObj, iccRef)
	}
	if err := d.object(catalogObj, cat); err != nil {
		return 0, "", err
	}

	// Cross-reference table: 20-byte entries.
	xrefPos := d.w.n
	var x bytes.Buffer
	fmt.Fprintf(&x, "xref\n0 %d\n0000000000 65535 f \n", d.next)
	for i := 1; i < d.next; i++ {
		off, ok := d.offsets[i]
		if !ok {
			return 0, "", fmt.Errorf("pdf: object %d was reserved but never written", i)
		}
		fmt.Fprintf(&x, "%010d 00000 n \n", off)
	}
	sum := hex.EncodeToString(d.w.h.Sum(nil))
	fmt.Fprintf(&x, "trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R /ID [<%s> <%s>] >>\nstartxref\n%d\n%%%%EOF\n",
		d.next, catalogObj, infoRef, sum, sum, xrefPos)
	if err := d.writeRaw(x.Bytes()); err != nil {
		return 0, "", err
	}
	// The MD5 reported is of the complete file including the trailer.
	return d.w.n, hashAll(d.w), nil
}

func hashAll(c *countingWriter) string { return hex.EncodeToString(c.h.Sum(nil)) }

// fmtNum formats a number with at most 4 decimals and no trailing zeros.
func fmtNum(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

// textString encodes s as a PDF text string: a literal for ASCII, otherwise
// UTF-16BE with BOM in hex.
func textString(s string) string {
	ascii := true
	for _, r := range s {
		if r < 0x20 || r > 0x7E {
			ascii = false
			break
		}
	}
	if ascii {
		r := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
		return "(" + r.Replace(s) + ")"
	}
	u := utf16.Encode([]rune(s))
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, c := range u {
		fmt.Fprintf(&b, "%04X", c)
	}
	b.WriteString(">")
	return b.String()
}
