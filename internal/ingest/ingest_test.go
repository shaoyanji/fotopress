package ingest

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// pattern draws a deterministic structured picture: gradient + random rects.
func pattern(seed int64, w, h int) *image.NRGBA {
	r := rand.New(rand.NewSource(seed))
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(40 + (x*100/w+y*60/h)%120)
			m.SetNRGBA(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	for i := 0; i < 14; i++ {
		rw, rh := 8+r.Intn(w/3), 8+r.Intn(h/3)
		x0, y0 := r.Intn(w-rw), r.Intn(h-rh)
		c := uint8(r.Intn(256))
		draw.Draw(m, image.Rect(x0, y0, x0+rw, y0+rh), &image.Uniform{color.NRGBA{c, c, c, 255}}, image.Point{}, draw.Src)
	}
	return m
}

func blur(src *image.NRGBA, rad int) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var s, n int
			for dy := -rad; dy <= rad; dy++ {
				for dx := -rad; dx <= rad; dx++ {
					xx, yy := x+dx, y+dy
					if xx >= b.Min.X && xx < b.Max.X && yy >= b.Min.Y && yy < b.Max.Y {
						s += int(src.NRGBAAt(xx, yy).R)
						n++
					}
				}
			}
			v := uint8(s / n)
			dst.SetNRGBA(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	return dst
}

// exifSpec describes the EXIF to embed.
type exifSpec struct {
	big         bool
	orientation uint16
	taken       string
	make, model string
	gps         bool
}

func buildExif(s exifSpec) []byte {
	var bo binary.ByteOrder = binary.LittleEndian
	hdr := "II"
	if s.big {
		bo, hdr = binary.BigEndian, "MM"
	}
	var buf bytes.Buffer
	buf.WriteString(hdr)
	w16 := func(v uint16) { b := make([]byte, 2); bo.PutUint16(b, v); buf.Write(b) }
	w32 := func(v uint32) { b := make([]byte, 4); bo.PutUint32(b, v); buf.Write(b) }
	w16(42)
	w32(8)

	type ent struct {
		tag, typ uint16
		count    uint32
		val      uint32 // inline value or offset (patched later)
		data     []byte // out-of-line data, if any
	}
	mk := func(tag uint16, str string) ent {
		d := append([]byte(str), 0)
		return ent{tag: tag, typ: 2, count: uint32(len(d)), data: d}
	}
	short := func(tag, v uint16) ent {
		var val uint32
		if s.big {
			val = uint32(v) << 16
		} else {
			val = uint32(v)
		}
		return ent{tag: tag, typ: 3, count: 1, val: val}
	}
	long := func(tag uint16) ent { return ent{tag: tag, typ: 4, count: 1} }

	ifd0 := []ent{mk(0x010F, s.make), mk(0x0110, s.model), short(0x0112, s.orientation), long(0x8769)}
	if s.gps {
		ifd0 = append(ifd0, long(0x8825))
	}
	exifIFD := []ent{mk(0x9003, s.taken)}
	rat := func(vals ...uint32) []byte {
		b := make([]byte, 0, len(vals)*4)
		for _, v := range vals {
			t := make([]byte, 4)
			bo.PutUint32(t, v)
			b = append(b, t...)
		}
		return b
	}
	gpsIFD := []ent{
		mk(1, "N"),
		{tag: 2, typ: 5, count: 3, data: rat(48, 1, 8, 1, 3000, 100)}, // 48° 8' 30"
		mk(3, "W"),
		{tag: 4, typ: 5, count: 3, data: rat(11, 1, 34, 1, 0, 1)},
	}
	// Layout: ifd0 at 8, then exif IFD, gps IFD, then data blob.
	size := func(e []ent) int { return 2 + len(e)*12 + 4 }
	exifOff := 8 + size(ifd0)
	gpsOff := exifOff + size(exifIFD)
	dataOff := gpsOff
	if s.gps {
		dataOff += size(gpsIFD)
	}
	var blob bytes.Buffer
	place := func(e []ent) {
		for i := range e {
			if e[i].data != nil && len(e[i].data) > 4 {
				e[i].val = uint32(dataOff + blob.Len())
				blob.Write(e[i].data)
			} else if e[i].data != nil {
				var four [4]byte
				copy(four[:], e[i].data)
				e[i].val = bo.Uint32(four[:])
			}
		}
	}
	for i := range ifd0 {
		switch ifd0[i].tag {
		case 0x8769:
			ifd0[i].val = uint32(exifOff)
		case 0x8825:
			ifd0[i].val = uint32(gpsOff)
		}
	}
	place(ifd0)
	place(exifIFD)
	place(gpsIFD)
	write := func(e []ent) {
		w16(uint16(len(e)))
		for _, x := range e {
			w16(x.tag)
			w16(x.typ)
			w32(x.count)
			w32(x.val)
		}
		w32(0)
	}
	write(ifd0)
	write(exifIFD)
	if s.gps {
		write(gpsIFD)
	}
	buf.Write(blob.Bytes())
	return buf.Bytes()
}

func jpegWithExif(t testing.TB, img image.Image, s *exifSpec) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return b.Bytes()
	}
	ex := append([]byte("Exif\x00\x00"), buildExif(*s)...)
	seg := []byte{0xFF, 0xE1, byte((len(ex) + 2) >> 8), byte(len(ex) + 2)}
	seg = append(seg, ex...)
	raw := b.Bytes()
	out := append([]byte{}, raw[:2]...)
	out = append(out, seg...)
	return append(out, raw[2:]...)
}

func TestParseEXIFBothByteOrders(t *testing.T) {
	for _, big := range []bool{false, true} {
		spec := exifSpec{big: big, orientation: 6, taken: "2026:07:14 09:30:15", make: "ACME", model: "Cam 9", gps: true}
		data := jpegWithExif(t, pattern(1, 64, 48), &spec)
		ex, err := ParseEXIF(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("big=%v: %v", big, err)
		}
		if ex.Orientation != 6 || ex.Make != "ACME" || ex.Model != "Cam 9" {
			t.Errorf("big=%v: %+v", big, ex)
		}
		want := time.Date(2026, 7, 14, 9, 30, 15, 0, time.UTC)
		if !ex.Taken.Equal(want) {
			t.Errorf("big=%v: taken=%v", big, ex.Taken)
		}
		if !ex.HasGPS || math.Abs(ex.Lat-48.1416667) > 1e-4 || math.Abs(ex.Lon+11.5666667) > 1e-4 {
			t.Errorf("big=%v: gps=%v %v %v", big, ex.HasGPS, ex.Lat, ex.Lon)
		}
	}
}

func TestParseEXIFAbsentAndGarbage(t *testing.T) {
	data := jpegWithExif(t, pattern(1, 32, 32), nil)
	if ex, err := ParseEXIF(bytes.NewReader(data)); err == nil || ex.Orientation != 1 {
		t.Errorf("want error and default orientation, got %+v %v", ex, err)
	}
	for _, in := range [][]byte{nil, {0xFF}, {0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x04, 'E'}, []byte("not a jpeg")} {
		if _, err := ParseEXIF(bytes.NewReader(in)); err == nil {
			t.Errorf("expected error for %v", in)
		}
	}
	// Truncated TIFF must not panic.
	good := jpegWithExif(t, pattern(1, 32, 32), &exifSpec{orientation: 3, taken: "2026:01:01 00:00:00", make: "A", model: "B"})
	for cut := 4; cut < 120 && cut < len(good); cut += 3 {
		_, _ = ParseEXIF(bytes.NewReader(good[:cut]))
	}
}

func TestHashAndQuality(t *testing.T) {
	a := pattern(7, 200, 150)
	if d := Hamming(DHash(a), DHash(a)); d != 0 {
		t.Errorf("self distance %d", d)
	}
	if d := Hamming(DHash(a), DHash(blur(a, 1))); d > BurstHashDistance {
		t.Errorf("blurred copy distance %d > %d", d, BurstHashDistance)
	}
	if d := Hamming(DHash(a), DHash(pattern(99, 200, 150))); d <= BurstNearHashDistance {
		t.Errorf("different image distance %d too small", d)
	}
	if s, b := Sharpness(a), Sharpness(blur(a, 2)); s <= b*2 {
		t.Errorf("sharp=%v blurred=%v", s, b)
	}
	white := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	draw.Draw(white, white.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	if p := ExposurePenalty(white); p < 0.99 {
		t.Errorf("white penalty %v", p)
	}
	if p := ExposurePenalty(a); p > 0.2 {
		t.Errorf("normal penalty %v", p)
	}
	if Quality(100, 0.9) >= Quality(100, 0) || Quality(400, 0) <= Quality(100, 0) {
		t.Error("quality ordering wrong")
	}
	if Sharpness(image.NewNRGBA(image.Rect(0, 0, 2, 2))) != 0 {
		t.Error("tiny image sharpness")
	}
}

func write(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestIngestFileOrientationAndEXIF(t *testing.T) {
	dir := t.TempDir()
	spec := exifSpec{orientation: 6, taken: "2027-01-01", make: "M", model: "N"}
	spec.taken = "2027:03:05 12:00:00"
	p := write(t, dir, "a.jpg", jpegWithExif(t, pattern(3, 120, 80), &spec))
	var proxyW int
	ph, err := IngestFile(p, func(_ *Photo, im image.Image) { proxyW = im.Bounds().Dx() })
	if err != nil {
		t.Fatal(err)
	}
	if ph.Width != 80 || ph.Height != 120 {
		t.Errorf("oriented size %dx%d want 80x120", ph.Width, ph.Height)
	}
	if proxyW != 80 {
		t.Errorf("proxy width %d", proxyW)
	}
	if !ph.TakenEXIF || ph.Taken.Year() != 2027 || ph.Taken.Month() != 3 {
		t.Errorf("taken %v exif=%v", ph.Taken, ph.TakenEXIF)
	}
	if len(ph.SHA256) != 64 || ph.Make != "M" {
		t.Errorf("%+v", ph)
	}
}

func TestIngestFileMtimeFallbackAndAlphaPNG(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "plain.jpg", jpegWithExif(t, pattern(3, 60, 40), nil))
	mt := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	ph, err := IngestFile(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ph.TakenEXIF || !ph.Taken.Equal(mt) {
		t.Errorf("fallback taken=%v exif=%v", ph.Taken, ph.TakenEXIF)
	}

	m := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 20; x++ {
			m.SetNRGBA(x, y, color.NRGBA{200, 10, 10, 255})
		}
	}
	var pb bytes.Buffer
	if err := png.Encode(&pb, m); err != nil {
		t.Fatal(err)
	}
	pp := write(t, dir, "sticker.png", pb.Bytes())
	ph, err = IngestFile(pp, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ph.HasAlpha {
		t.Error("alpha PNG not detected")
	}
}

func TestScanFolderParallel(t *testing.T) {
	dir := t.TempDir()
	const n = 24
	for i := 0; i < n; i++ {
		spec := exifSpec{orientation: 1, taken: time.Date(2026, 1, 1, 0, 0, n-i, 0, time.UTC).Format("2006:01:02 15:04:05"), make: "m", model: "m"}
		write(t, dir, filepath.Join("sub", "p"+string(rune('a'+i))+".jpg"), jpegWithExif(t, pattern(int64(i), 80, 60), &spec))
	}
	write(t, dir, "notes.txt", []byte("x"))
	write(t, dir, "broken.jpg", []byte("garbage"))

	var errs, proxies atomic.Int32
	opt := Options{Workers: 4, OnError: func(string, error) { errs.Add(1) },
		OnImage: func(*Photo, image.Image) { proxies.Add(1) }}

	// Non-recursive: sub dir is skipped, only broken.jpg is seen.
	ph, err := Scan(context.Background(), []string{dir}, opt)
	if err != nil || len(ph) != 0 || errs.Load() != 1 {
		t.Fatalf("non-recursive: n=%d err=%v errs=%d", len(ph), err, errs.Load())
	}
	errs.Store(0)
	opt.Recursive = true
	ph, err = Scan(context.Background(), []string{dir}, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(ph) != n || errs.Load() != 1 || proxies.Load() != n {
		t.Fatalf("photos=%d errs=%d proxies=%d", len(ph), errs.Load(), proxies.Load())
	}
	for i := 1; i < len(ph); i++ {
		if ph[i].Taken.Before(ph[i-1].Taken) {
			t.Fatal("not sorted by capture time")
		}
	}
}

func TestScanCancelled(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 5; i++ {
		write(t, dir, "p"+string(rune('a'+i))+".jpg", jpegWithExif(t, pattern(int64(i), 40, 30), nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, []string{dir}, Options{}); err == nil {
		t.Error("expected context error")
	}
	if _, err := Scan(context.Background(), []string{filepath.Join(dir, "missing")}, Options{}); err == nil {
		t.Error("expected error for missing path")
	}
}

func TestClusterBursts(t *testing.T) {
	base := pattern(5, 200, 150)
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	mk := func(name string, img *image.NRGBA, at time.Time) *Photo {
		small := img
		return &Photo{Path: name, Taken: at, DHash: DHash(small), Sharpness: Sharpness(small),
			Exposure: ExposurePenalty(small), Score: Quality(Sharpness(small), ExposurePenalty(small))}
	}
	soft := mk("soft.jpg", blur(base, 1), t0.Add(time.Second))
	sharp := mk("sharp.jpg", base, t0)
	other := mk("other.jpg", pattern(77, 200, 150), t0.Add(time.Hour))
	bursts := ClusterBursts([]*Photo{soft, other, sharp})
	if len(bursts) != 2 {
		t.Fatalf("bursts=%d", len(bursts))
	}
	if bursts[0].Primary.Path != "sharp.jpg" || len(bursts[0].Members) != 2 || bursts[0].Members[1].Path != "soft.jpg" {
		t.Errorf("first burst %+v", bursts[0])
	}
	if bursts[1].Primary.Path != "other.jpg" {
		t.Errorf("second burst %+v", bursts[1])
	}
	total := 0
	for _, b := range bursts {
		total += len(b.Members)
	}
	if total != 3 {
		t.Errorf("members=%d", total)
	}
}

func TestSimilarRules(t *testing.T) {
	t0 := time.Now()
	a := &Photo{DHash: 0, Taken: t0}
	// distance 12: only similar when within the time window
	b := &Photo{DHash: 0xFFF, Taken: t0.Add(3 * time.Second)}
	c := &Photo{DHash: 0xFFF, Taken: t0.Add(10 * time.Second)}
	d := &Photo{DHash: 0xFF, Taken: t0.Add(time.Hour)}     // distance 8, always similar
	e := &Photo{DHash: 0xFFFF, Taken: t0.Add(time.Second)} // distance 16, never
	if !Similar(a, b) || Similar(a, c) || !Similar(a, d) || Similar(a, e) {
		t.Error("similarity rules violated")
	}
}

func TestCollectDedupAndExt(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "A.JPG", []byte("x"))
	write(t, dir, "b.gif", []byte("x"))
	got, err := Collect([]string{dir, p}, false)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
}

func BenchmarkIngestFile(b *testing.B) {
	dir := b.TempDir()
	p := filepath.Join(dir, "a.jpg")
	_ = os.WriteFile(p, jpegWithExif(b, pattern(1, 1200, 900), nil), 0o644)
	for i := 0; i < b.N; i++ {
		if _, err := IngestFile(p, nil); err != nil {
			b.Fatal(err)
		}
	}
}
