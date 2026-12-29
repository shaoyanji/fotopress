package ingest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
)

// EXIF holds the metadata ingest cares about.
type EXIF struct {
	Taken       time.Time // zero if absent
	Orientation int       // 1-8, 1 if absent
	Make, Model string
	HasGPS      bool
	Lat, Lon    float64
}

var errNoExif = errors.New("ingest: no EXIF data")

// ParseEXIF extracts EXIF metadata from a JPEG stream. It reads only the
// header segments, never the entropy-coded image data.
func ParseEXIF(r io.Reader) (EXIF, error) {
	ex := EXIF{Orientation: 1}
	var soi [2]byte
	if _, err := io.ReadFull(r, soi[:]); err != nil || soi != [2]byte{0xFF, 0xD8} {
		return ex, errNoExif
	}
	for {
		var h [4]byte
		if _, err := io.ReadFull(r, h[:2]); err != nil {
			return ex, errNoExif
		}
		if h[0] != 0xFF {
			return ex, errNoExif
		}
		marker := h[1]
		for marker == 0xFF { // fill bytes
			var b [1]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return ex, errNoExif
			}
			marker = b[0]
		}
		if marker == 0xDA || marker == 0xD9 { // SOS / EOI: header ends
			return ex, errNoExif
		}
		if marker >= 0xD0 && marker <= 0xD7 || marker == 0x01 {
			continue
		}
		if _, err := io.ReadFull(r, h[2:4]); err != nil {
			return ex, errNoExif
		}
		n := int(binary.BigEndian.Uint16(h[2:4])) - 2
		if n < 0 {
			return ex, errNoExif
		}
		seg := make([]byte, n)
		if _, err := io.ReadFull(r, seg); err != nil {
			return ex, errNoExif
		}
		if marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return parseTIFF(seg[6:])
		}
	}
}

func parseTIFF(t []byte) (EXIF, error) {
	ex := EXIF{Orientation: 1}
	if len(t) < 8 {
		return ex, errNoExif
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return ex, errNoExif
	}
	if bo.Uint16(t[2:4]) != 42 {
		return ex, errNoExif
	}
	p := &tiffParser{t: t, bo: bo}
	ifd0 := int(bo.Uint32(t[4:8]))
	var exifOff, gpsOff int
	var dt, dtDigitized, dtPlain string
	for _, e := range p.entries(ifd0) {
		switch e.tag {
		case 0x010F:
			ex.Make = p.str(e)
		case 0x0110:
			ex.Model = p.str(e)
		case 0x0112:
			if v := int(p.uintVal(e)); v >= 1 && v <= 8 {
				ex.Orientation = v
			}
		case 0x0132:
			dtPlain = p.str(e)
		case 0x8769:
			exifOff = int(p.uintVal(e))
		case 0x8825:
			gpsOff = int(p.uintVal(e))
		}
	}
	if exifOff > 0 {
		for _, e := range p.entries(exifOff) {
			switch e.tag {
			case 0x9003:
				dt = p.str(e)
			case 0x9004:
				dtDigitized = p.str(e)
			}
		}
	}
	for _, s := range []string{dt, dtDigitized, dtPlain} {
		if t, ok := parseExifTime(s); ok {
			ex.Taken = t
			break
		}
	}
	if gpsOff > 0 {
		var latRef, lonRef string
		var lat, lon []float64
		for _, e := range p.entries(gpsOff) {
			switch e.tag {
			case 1:
				latRef = p.str(e)
			case 2:
				lat = p.rationals(e)
			case 3:
				lonRef = p.str(e)
			case 4:
				lon = p.rationals(e)
			}
		}
		if len(lat) == 3 && len(lon) == 3 {
			ex.HasGPS = true
			ex.Lat = lat[0] + lat[1]/60 + lat[2]/3600
			ex.Lon = lon[0] + lon[1]/60 + lon[2]/3600
			if latRef == "S" {
				ex.Lat = -ex.Lat
			}
			if lonRef == "W" {
				ex.Lon = -ex.Lon
			}
		}
	}
	return ex, nil
}

// parseExifTime parses "2006:01:02 15:04:05" as local-naive time (UTC zone).
func parseExifTime(s string) (time.Time, bool) {
	s = strings.TrimRight(s, "\x00 ")
	if s == "" || strings.HasPrefix(s, "0000") {
		return time.Time{}, false
	}
	t, err := time.Parse("2006:01:02 15:04:05", s)
	return t, err == nil
}

type ifdEntry struct {
	tag   uint16
	typ   uint16
	count uint32
	raw   [4]byte // value/offset field
}

type tiffParser struct {
	t  []byte
	bo binary.ByteOrder
}

func (p *tiffParser) entries(off int) []ifdEntry {
	if off < 8 || off+2 > len(p.t) {
		return nil
	}
	n := int(p.bo.Uint16(p.t[off:]))
	var out []ifdEntry
	for i := 0; i < n; i++ {
		o := off + 2 + i*12
		if o+12 > len(p.t) {
			break
		}
		e := ifdEntry{tag: p.bo.Uint16(p.t[o:]), typ: p.bo.Uint16(p.t[o+2:]), count: p.bo.Uint32(p.t[o+4:])}
		copy(e.raw[:], p.t[o+8:o+12])
		out = append(out, e)
	}
	return out
}

var typeSize = map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 7: 1, 9: 4, 10: 8}

// data returns the value bytes of an entry.
func (p *tiffParser) data(e ifdEntry) []byte {
	sz, ok := typeSize[e.typ]
	if !ok {
		return nil
	}
	total := sz * int(e.count)
	if total < 0 || total > len(p.t) {
		return nil
	}
	if total <= 4 {
		return e.raw[:total]
	}
	off := int(p.bo.Uint32(e.raw[:]))
	if off < 0 || off+total > len(p.t) {
		return nil
	}
	return p.t[off : off+total]
}

func (p *tiffParser) str(e ifdEntry) string {
	return strings.TrimRight(string(p.data(e)), "\x00 ")
}

func (p *tiffParser) uintVal(e ifdEntry) uint32 {
	d := p.data(e)
	switch e.typ {
	case 3:
		if len(d) >= 2 {
			return uint32(p.bo.Uint16(d))
		}
	case 4:
		if len(d) >= 4 {
			return p.bo.Uint32(d)
		}
	case 1:
		if len(d) >= 1 {
			return uint32(d[0])
		}
	}
	return 0
}

func (p *tiffParser) rationals(e ifdEntry) []float64 {
	if e.typ != 5 {
		return nil
	}
	d := p.data(e)
	var out []float64
	for i := 0; i+8 <= len(d); i += 8 {
		num, den := p.bo.Uint32(d[i:]), p.bo.Uint32(d[i+4:])
		if den == 0 {
			out = append(out, 0)
			continue
		}
		out = append(out, float64(num)/float64(den))
	}
	return out
}
