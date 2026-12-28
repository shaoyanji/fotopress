package imgutil

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// 3x2 image where each pixel has a unique red value.
func testImg() *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	i := uint8(0)
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			m.SetNRGBA(x, y, color.NRGBA{R: i * 10, A: 255})
			i++
		}
	}
	return m
}

func TestApplyOrientation(t *testing.T) {
	src := testImg() // top-left=0, top-right(x=2,y=0)=20, bottom-left(0,1)=30
	tests := []struct {
		o      int
		w, h   int
		tl, tr uint8 // expected red at (0,0) and (w-1,0)
	}{
		{1, 3, 2, 0, 20},
		{2, 3, 2, 20, 0},
		{3, 3, 2, 50, 30},
		{4, 3, 2, 30, 50},
		{5, 2, 3, 0, 30},
		{6, 2, 3, 30, 0},
		{7, 2, 3, 50, 20},
		{8, 2, 3, 20, 50},
	}
	for _, tc := range tests {
		got := ApplyOrientation(src, tc.o)
		b := got.Bounds()
		if b.Dx() != tc.w || b.Dy() != tc.h {
			t.Errorf("o=%d size=%dx%d want %dx%d", tc.o, b.Dx(), b.Dy(), tc.w, tc.h)
			continue
		}
		r1, _, _, _ := got.At(0, 0).RGBA()
		r2, _, _, _ := got.At(tc.w-1, 0).RGBA()
		if uint8(r1>>8) != tc.tl || uint8(r2>>8) != tc.tr {
			t.Errorf("o=%d tl=%d tr=%d want %d %d", tc.o, r1>>8, r2>>8, tc.tl, tc.tr)
		}
	}
}

func TestFitWithinAndResize(t *testing.T) {
	if w, h := FitWithin(4000, 3000, 1600); w != 1600 || h != 1200 {
		t.Errorf("got %dx%d", w, h)
	}
	if w, h := FitWithin(3000, 4000, 1600); w != 1200 || h != 1600 {
		t.Errorf("got %dx%d", w, h)
	}
	if w, h := FitWithin(100, 50, 1600); w != 100 || h != 50 {
		t.Errorf("upscaled: %dx%d", w, h)
	}
	big := image.NewNRGBA(image.Rect(0, 0, 400, 200))
	if b := Resize(big, 100).Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Errorf("resize=%v", b)
	}
}

func TestHasAlphaAndFlatten(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	m.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 255})
	m.SetNRGBA(1, 0, color.NRGBA{0, 0, 0, 0})
	if !HasAlpha(m) {
		t.Error("expected alpha")
	}
	f := FlattenOnWhite(m)
	if c := f.RGBAAt(1, 0); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Errorf("transparent pixel not white: %v", c)
	}
	opaque := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	opaque.SetNRGBA(0, 0, color.NRGBA{A: 255})
	if HasAlpha(opaque) {
		t.Error("opaque flagged as alpha")
	}
}

func TestFocusFindsDetail(t *testing.T) {
	// Flat grey picture with a high-contrast skin-coloured blob on the right.
	m := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			m.SetNRGBA(x, y, color.NRGBA{120, 120, 120, 255})
		}
	}
	for y := 20; y < 50; y++ {
		for x := 140; x < 180; x++ {
			m.SetNRGBA(x, y, color.NRGBA{224, 172, 140, 255})
		}
	}
	dx, dy := Focus(m)
	if dx < 0.2 || dy > 0 {
		t.Errorf("focus offset (%.2f,%.2f); want right and upper", dx, dy)
	}
	flat := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	if dx, dy := Focus(flat); dx != 0 || dy != 0 {
		t.Errorf("flat image focus (%v,%v)", dx, dy)
	}
	if dx, dy := Focus(image.NewNRGBA(image.Rect(0, 0, 2, 2))); dx != 0 || dy != 0 {
		t.Error("tiny image")
	}
}

func TestResizeAveragesAndKeepsAlpha(t *testing.T) {
	// 4x4 checkerboard of black/white averages to mid grey at 2x2... at 1x1.
	m := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			v := uint8(0)
			if (x+y)%2 == 0 {
				v = 255
			}
			m.SetNRGBA(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	r := ResizeTo(m, 1, 1)
	if c := r.NRGBAAt(0, 0); c.R < 126 || c.R > 129 || c.A != 255 {
		t.Errorf("checkerboard avg %v", c)
	}
	// Non-integer ratio: uniform colour must stay uniform.
	u := image.NewNRGBA(image.Rect(0, 0, 10, 7))
	draw.Draw(u, u.Bounds(), &image.Uniform{color.NRGBA{10, 200, 90, 255}}, image.Point{}, draw.Src)
	r = ResizeTo(u, 3, 2)
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			if c := r.NRGBAAt(x, y); c != (color.NRGBA{10, 200, 90, 255}) {
				t.Errorf("(%d,%d)=%v", x, y, c)
			}
		}
	}
	// Half transparent red stays red with half alpha; transparent pixels do not bleed black.
	a := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	a.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 255})
	r = ResizeTo(a, 1, 1)
	if c := r.NRGBAAt(0, 0); c.R != 255 || c.G != 0 || c.A < 126 || c.A > 129 {
		t.Errorf("alpha avg %v", c)
	}
	// YCbCr source path.
	y := image.NewYCbCr(image.Rect(0, 0, 8, 8), image.YCbCrSubsampleRatio420)
	for i := range y.Y {
		y.Y[i] = 128
	}
	for i := range y.Cb {
		y.Cb[i], y.Cr[i] = 128, 128
	}
	if c := ResizeTo(y, 2, 2).NRGBAAt(1, 1); c.R < 126 || c.R > 130 || c.A != 255 {
		t.Errorf("ycbcr %v", c)
	}
	// Resize never upscales.
	if Resize(u, 100) != image.Image(u) {
		t.Error("small image must be returned unchanged")
	}
}
