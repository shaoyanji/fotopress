package imgutil

import (
	"image"
	"image/color"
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
