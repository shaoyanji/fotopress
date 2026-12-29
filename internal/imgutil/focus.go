package imgutil

import (
	"image"
	"image/color"
	"math"
)

// Focus estimates the visual focal point of img. It combines Sobel edge
// energy, a skin-tone mask, local contrast and an upper-third bias, then
// returns the weighted centroid as an offset from the image centre in the
// range [-0.5, 0.5] on both axes ((0, 0) is the centre). The input is
// downscaled internally, so any size is fine.
func Focus(img image.Image) (dx, dy float64) {
	small := Resize(img, 64)
	flat := FlattenOnWhite(small)
	b := flat.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 3 || h < 3 {
		return 0, 0
	}
	luma := make([]float64, w*h)
	skin := make([]float64, w*h)
	var mean float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := flat.RGBAAt(x, y)
			yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
			luma[y*w+x] = float64(yy)
			mean += float64(yy)
			if cb >= 77 && cb <= 127 && cr >= 133 && cr <= 173 && yy > 40 {
				skin[y*w+x] = 1
			}
		}
	}
	mean /= float64(w * h)
	var sx, sy, sw float64
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			l := func(xx, yy int) float64 { return luma[yy*w+xx] }
			gx := l(x+1, y-1) + 2*l(x+1, y) + l(x+1, y+1) - l(x-1, y-1) - 2*l(x-1, y) - l(x-1, y+1)
			gy := l(x-1, y+1) + 2*l(x, y+1) + l(x+1, y+1) - l(x-1, y-1) - 2*l(x, y-1) - l(x+1, y-1)
			edge := math.Hypot(gx, gy)
			contrast := math.Abs(luma[y*w+x] - mean)
			wt := edge + 0.5*contrast + 120*skin[y*w+x]
			v := (float64(y) + 0.5) / float64(h)
			bias := 1 + 0.5*math.Exp(-(v-1.0/3)*(v-1.0/3)/(2*0.15*0.15))
			wt = wt * wt * bias
			sx += wt * (float64(x) + 0.5) / float64(w)
			sy += wt * v
			sw += wt
		}
	}
	if sw == 0 {
		return 0, 0
	}
	return clampf(sx/sw-0.5, -0.5, 0.5), clampf(sy/sw-0.5, -0.5, 0.5)
}

func clampf(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}
