package ingest

import (
	"image"
	"math"
	"math/bits"

	xdraw "golang.org/x/image/draw"

	"github.com/shaoyanji/fotopress/internal/imgutil"
)

// DHash computes a 64-bit difference hash: the image is reduced to a 9x8
// grayscale grid and each bit records whether a pixel is brighter than its
// right neighbour.
func DHash(img image.Image) uint64 {
	g := imgutil.Gray(img)
	small := image.NewGray(image.Rect(0, 0, 9, 8))
	xdraw.ApproxBiLinear.Scale(small, small.Bounds(), g, g.Bounds(), xdraw.Src, nil)
	var h uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			h <<= 1
			if small.GrayAt(x, y).Y > small.GrayAt(x+1, y).Y {
				h |= 1
			}
		}
	}
	return h
}

// Hamming returns the number of differing bits.
func Hamming(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// Sharpness returns the variance of the 4-neighbour Laplacian of the luma
// channel. Higher means sharper. Callers should pass a size-normalised image
// (see AnalysisSize) so scores are comparable.
func Sharpness(img image.Image) float64 {
	g := imgutil.Gray(img)
	b := g.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 3 || h < 3 {
		return 0
	}
	var sum, sumSq float64
	n := 0
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			c := int(g.Pix[y*g.Stride+x])
			l := int(g.Pix[(y-1)*g.Stride+x]) + int(g.Pix[(y+1)*g.Stride+x]) +
				int(g.Pix[y*g.Stride+x-1]) + int(g.Pix[y*g.Stride+x+1]) - 4*c
			f := float64(l)
			sum += f
			sumSq += f * f
			n++
		}
	}
	mean := sum / float64(n)
	return sumSq/float64(n) - mean*mean
}

// ExposurePenalty returns a value in [0,1]: the fraction of luma pixels that
// are clipped to near-black (<=4) or near-white (>=251).
func ExposurePenalty(img image.Image) float64 {
	g := imgutil.Gray(img)
	b := g.Bounds()
	if b.Empty() {
		return 0
	}
	clipped := 0
	for y := 0; y < b.Dy(); y++ {
		row := g.Pix[y*g.Stride : y*g.Stride+b.Dx()]
		for _, v := range row {
			if v <= 4 || v >= 251 {
				clipped++
			}
		}
	}
	return float64(clipped) / float64(b.Dx()*b.Dy())
}

// Quality combines sharpness and exposure into one comparable score.
// Sharpness is compressed with log1p-like scaling so one extremely noisy
// frame does not dominate, then reduced by the exposure penalty.
func Quality(sharp, penalty float64) float64 {
	s := sharp
	if s < 0 {
		s = 0
	}
	// sqrt compresses the range while preserving order.
	return math.Sqrt(s) * (1 - clamp(penalty, 0, 1)*0.8)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
