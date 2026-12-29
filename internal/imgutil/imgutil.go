// Package imgutil holds small image helpers shared by ingest and cache.
package imgutil

import (
	"image"
	"image/color"
	"image/draw"
	"math"
)

// ApplyOrientation returns img transformed according to an EXIF orientation
// value (1-8). Values outside 2-8 return img unchanged.
func ApplyOrientation(img image.Image, o int) image.Image {
	if o < 2 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2: // mirror horizontal
				nx, ny = w-1-x, y
			case 3: // rotate 180
				nx, ny = w-1-x, h-1-y
			case 4: // mirror vertical
				nx, ny = x, h-1-y
			case 5: // transpose
				nx, ny = y, x
			case 6: // rotate 90 CW
				nx, ny = h-1-y, x
			case 7: // transverse
				nx, ny = h-1-y, w-1-x
			case 8: // rotate 90 CCW
				nx, ny = y, w-1-x
			}
			dst.Set(nx, ny, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// FitWithin returns the dimensions of a w x h image scaled down (never up) so
// that its longer edge is at most maxDim.
func FitWithin(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		nh := h * maxDim / w
		if nh < 1 {
			nh = 1
		}
		return maxDim, nh
	}
	nw := w * maxDim / h
	if nw < 1 {
		nw = 1
	}
	return nw, maxDim
}

// Resize scales img down so its longer edge is at most maxDim using exact
// area averaging. It streams one source row at a time, so memory use is
// O(width) beyond the output image (the kernel resamplers in x/image allocate
// a float64 intermediate of dstW*srcH, which is ~150 MB for a 12 MP photo).
// Images already small enough are returned as-is.
func Resize(img image.Image, maxDim int) image.Image {
	b := img.Bounds()
	w, h := FitWithin(b.Dx(), b.Dy(), maxDim)
	if w == b.Dx() && h == b.Dy() {
		return img
	}
	return ResizeTo(img, w, h)
}

// ResizeTo area-averages img down to exactly w x h (both must not exceed the
// source size; larger targets are clamped).
func ResizeTo(img image.Image, w, h int) *image.NRGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w, h = min(w, sw), min(h, sh)
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	row := make([]float32, sw*4) // premultiplied RGBA of one source row
	acc := make([]float32, sw*4)
	ratioY := float64(sh) / float64(h)
	ratioX := float64(sw) / float64(w)
	for dy := 0; dy < h; dy++ {
		y0, y1 := float64(dy)*ratioY, float64(dy+1)*ratioY
		for i := range acc {
			acc[i] = 0
		}
		for sy := int(y0); float64(sy) < y1 && sy < sh; sy++ {
			wt := float32(math.Min(float64(sy+1), y1) - math.Max(float64(sy), y0))
			if wt <= 0 {
				continue
			}
			readRow(img, b.Min.X, b.Min.Y+sy, sw, row)
			for i, v := range row {
				acc[i] += v * wt
			}
		}
		for dx := 0; dx < w; dx++ {
			x0, x1 := float64(dx)*ratioX, float64(dx+1)*ratioX
			var r, g, bl, a, tw float32
			for sx := int(x0); float64(sx) < x1 && sx < sw; sx++ {
				wt := float32(math.Min(float64(sx+1), x1) - math.Max(float64(sx), x0))
				if wt <= 0 {
					continue
				}
				o := sx * 4
				r += acc[o] * wt
				g += acc[o+1] * wt
				bl += acc[o+2] * wt
				a += acc[o+3] * wt
				tw += wt
			}
			if tw == 0 || a <= 0 {
				continue // transparent black
			}
			// a is premultiplied alpha sum (0..255 scale * weights); un-premultiply.
			alpha := a / (tw * float32(ratioY))
			inv := 255 / a
			o := dst.PixOffset(dx, dy)
			dst.Pix[o] = clamp8(r * inv)
			dst.Pix[o+1] = clamp8(g * inv)
			dst.Pix[o+2] = clamp8(bl * inv)
			dst.Pix[o+3] = clamp8(alpha)
		}
	}
	return dst
}

func clamp8(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

// readRow fills dst with premultiplied RGBA (0..255 floats) of row y.
func readRow(img image.Image, x0, y, n int, dst []float32) {
	switch m := img.(type) {
	case *image.YCbCr:
		for x := 0; x < n; x++ {
			yi := m.YOffset(x0+x, y)
			ci := m.COffset(x0+x, y)
			r, g, b := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			o := x * 4
			dst[o], dst[o+1], dst[o+2], dst[o+3] = float32(r), float32(g), float32(b), 255
		}
	case *image.NRGBA:
		o := m.PixOffset(x0, y)
		for x := 0; x < n; x++ {
			p := m.Pix[o+x*4 : o+x*4+4]
			a := float32(p[3])
			f := a / 255
			d := dst[x*4 : x*4+4]
			d[0], d[1], d[2], d[3] = float32(p[0])*f, float32(p[1])*f, float32(p[2])*f, a
		}
	case *image.RGBA:
		o := m.PixOffset(x0, y)
		for x := 0; x < n; x++ {
			p := m.Pix[o+x*4 : o+x*4+4]
			d := dst[x*4 : x*4+4]
			d[0], d[1], d[2], d[3] = float32(p[0]), float32(p[1]), float32(p[2]), float32(p[3])
		}
	case *image.Gray:
		o := m.PixOffset(x0, y)
		for x := 0; x < n; x++ {
			v := float32(m.Pix[o+x])
			d := dst[x*4 : x*4+4]
			d[0], d[1], d[2], d[3] = v, v, v, 255
		}
	default:
		for x := 0; x < n; x++ {
			r, g, b, a := img.At(x0+x, y).RGBA() // premultiplied 16-bit
			d := dst[x*4 : x*4+4]
			d[0], d[1], d[2], d[3] = float32(r>>8), float32(g>>8), float32(b>>8), float32(a>>8)
		}
	}
}

// HasAlpha reports whether the image carries transparency that matters
// (contains at least one non-opaque pixel).
func HasAlpha(img image.Image) bool {
	if op, ok := img.(interface{ Opaque() bool }); ok {
		return !op.Opaque()
	}
	return false
}

// FlattenOnWhite composites img over white and returns an opaque RGBA image.
func FlattenOnWhite(img image.Image) *image.RGBA {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Over)
	return dst
}

// Gray converts img to an 8-bit luma image (alpha composited over white).
func Gray(img image.Image) *image.Gray {
	flat := FlattenOnWhite(img)
	g := image.NewGray(flat.Bounds())
	draw.Draw(g, g.Bounds(), flat, image.Point{}, draw.Src)
	return g
}
