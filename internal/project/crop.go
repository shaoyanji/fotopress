package project

import "math"

// ResolveCrop returns the source window shown by a photo frame for an image
// of imgW x imgH pixels (orientation-corrected). An explicit Item.Crop wins;
// otherwise the window is the cover-fit window reduced by Zoom and positioned
// by FocusX/FocusY.
func (it Item) ResolveCrop(imgW, imgH int) Crop {
	if it.Crop != nil {
		return *it.Crop
	}
	return CoverCrop(imgW, imgH, it.W, it.H, it.Zoom, it.FocusX, it.FocusY)
}

// CoverCrop computes the normalised window of an imgW x imgH image that fills
// a frameW x frameH frame (cover fit) after magnification by zoom (<1 is
// treated as 1). focusX/focusY are offsets from the centre in -0.5..0.5: the
// window is slid toward that side as far as the image allows.
func CoverCrop(imgW, imgH int, frameW, frameH, zoom, focusX, focusY float64) Crop {
	if imgW <= 0 || imgH <= 0 || frameW <= 0 || frameH <= 0 {
		return Crop{0, 0, 1, 1}
	}
	if zoom < 1 {
		zoom = 1
	}
	frameAspect := frameW / frameH
	imgAspect := float64(imgW) / float64(imgH)
	var cw, ch float64
	if imgAspect > frameAspect {
		ch = 1 / zoom
		cw = ch * frameAspect / imgAspect
	} else {
		cw = 1 / zoom
		ch = cw * imgAspect / frameAspect
	}
	fx := math.Max(0, math.Min(1, 0.5+focusX))
	fy := math.Max(0, math.Min(1, 0.5+focusY))
	return Crop{X: (1 - cw) * fx, Y: (1 - ch) * fy, W: cw, H: ch}
}

// CropDPI returns the effective print resolution of a crop window rendered
// into a frame of frameW x frameH mm (the lower of the two axes).
func CropDPI(imgW, imgH int, c Crop, frameW, frameH float64) float64 {
	if imgW <= 0 || imgH <= 0 || frameW <= 0 || frameH <= 0 || c.W <= 0 || c.H <= 0 {
		return math.Inf(1)
	}
	dx := 25.4 * float64(imgW) * c.W / frameW
	dy := 25.4 * float64(imgH) * c.H / frameH
	return math.Min(dx, dy)
}
