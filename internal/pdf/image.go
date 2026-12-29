package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"math"

	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/shaoyanji/fotopress/internal/imgutil"
	"github.com/shaoyanji/fotopress/internal/ingest"
)

// ImageSource identifies an image to place. W and H are the display pixel
// size (after EXIF orientation); they are used to decide on downsampling
// before the file is read. Load is called at most once per embedded variant.
type ImageSource struct {
	Key  string
	W, H int
	Load func() ([]byte, error)
}

// Crop is a window into the displayed image in normalised coordinates.
type Crop struct{ X, Y, W, H float64 }

// FullCrop shows the entire image.
var FullCrop = Crop{0, 0, 1, 1}

type imageObj struct {
	res         string
	ref         int
	orientation int // 1 for re-encoded images
	passthrough bool
}

// OrientationMatrix returns the PDF cm matrix [a b c d e f] that maps an
// image's unit square (stored pixel layout, first row at the top) onto the
// rectangle (x0, y0, w, h) in PDF user space (origin bottom-left) such that
// the image appears rotated/mirrored as EXIF orientation o (1-8) requires.
// w and h are the dimensions of the displayed (oriented) image.
func OrientationMatrix(o int, x0, y0, w, h float64) [6]float64 {
	// (u, v) = display position (v down) as a linear function of the stored
	// position (s, r), r down: u = m00*s + m01*r + m02, v = m10*s + m11*r + m12.
	var m [2][3]float64
	switch o {
	case 2:
		m = [2][3]float64{{-1, 0, 1}, {0, 1, 0}}
	case 3:
		m = [2][3]float64{{-1, 0, 1}, {0, -1, 1}}
	case 4:
		m = [2][3]float64{{1, 0, 0}, {0, -1, 1}}
	case 5:
		m = [2][3]float64{{0, 1, 0}, {1, 0, 0}}
	case 6:
		m = [2][3]float64{{0, -1, 1}, {1, 0, 0}}
	case 7:
		m = [2][3]float64{{0, -1, 1}, {-1, 0, 1}}
	case 8:
		m = [2][3]float64{{0, 1, 0}, {-1, 0, 1}}
	default:
		m = [2][3]float64{{1, 0, 0}, {0, 1, 0}}
	}
	// PDF image space: s right, t up with t = 1 - r.
	// u = m00*s - m01*t + (m01+m02); v = m10*s - m11*t + (m11+m12)
	// X = x0 + w*u; Y = y0 + h*(1 - v)
	return [6]float64{
		w * m[0][0],                  // a
		-h * m[1][0],                 // b
		-w * m[0][1],                 // c
		h * m[1][1],                  // d
		x0 + w*(m[0][1]+m[0][2]),     // e
		y0 + h - h*(m[1][1]+m[1][2]), // f
	}
}

// jpegInfo describes the header of a JPEG stream.
type jpegInfo struct {
	W, H       int // stored size
	Components int
	Precision  int
	SOF        byte
	Adobe      bool
	Transform  int // Adobe transform flag, -1 if absent
}

func scanJPEG(data []byte) (jpegInfo, error) {
	ji := jpegInfo{Transform: -1}
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return ji, errors.New("not a JPEG")
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return ji, errors.New("corrupt JPEG marker")
		}
		m := data[i+1]
		if m == 0xFF {
			i++
			continue
		}
		if m == 0xD8 || m == 0x01 || (m >= 0xD0 && m <= 0xD7) {
			i += 2
			continue
		}
		l := int(data[i+2])<<8 | int(data[i+3])
		if l < 2 || i+2+l > len(data) {
			return ji, errors.New("truncated JPEG segment")
		}
		seg := data[i+4 : i+2+l]
		switch {
		case m == 0xEE && len(seg) >= 12 && string(seg[:5]) == "Adobe":
			ji.Adobe, ji.Transform = true, int(seg[11])
		case m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC:
			if len(seg) < 6 {
				return ji, errors.New("short SOF")
			}
			ji.SOF, ji.Precision = m, int(seg[0])
			ji.H, ji.W = int(seg[1])<<8|int(seg[2]), int(seg[3])<<8|int(seg[4])
			ji.Components = int(seg[5])
			return ji, nil
		case m == 0xDA:
			return ji, errors.New("no SOF before SOS")
		}
		i += 2 + l
	}
	return ji, errors.New("no SOF marker")
}

// passthroughOK reports whether the JPEG can be embedded byte-for-byte.
func (ji jpegInfo) passthroughOK() bool {
	switch ji.SOF {
	case 0xC0, 0xC1, 0xC2: // baseline, extended sequential, progressive (Huffman)
	default:
		return false
	}
	if ji.Precision != 8 || ji.W <= 0 || ji.H <= 0 {
		return false
	}
	switch ji.Components {
	case 1:
		return true
	case 3:
		return true
	}
	return false // CMYK/YCCK need conversion for an RGB output intent
}

// image embeds (or reuses) an image variant. targetW/targetH of 0 mean
// "keep the original resolution".
func (d *Doc) image(src ImageSource, targetW, targetH int) (*imageObj, error) {
	key := fmt.Sprintf("%s|%dx%d", src.Key, targetW, targetH)
	if o, ok := d.images[key]; ok {
		return o, nil
	}
	if src.Load == nil {
		return nil, errors.New("pdf: image source has no loader")
	}
	data, err := src.Load()
	if err != nil {
		return nil, err
	}
	d.nImg++
	obj := &imageObj{res: fmt.Sprintf("Im%d", d.nImg), ref: d.alloc(), orientation: 1}

	if ji, err := scanJPEG(data); err == nil && targetW == 0 && ji.passthroughOK() {
		o := 1
		if ex, err := ingest.ParseEXIF(bytes.NewReader(data)); err == nil {
			o = ex.Orientation
		}
		cs, dp := "/DeviceRGB", ""
		if ji.Components == 1 {
			cs = "/DeviceGray"
		}
		if ji.Components == 3 && ji.Adobe && ji.Transform == 0 {
			dp = " /DecodeParms << /ColorTransform 0 >>"
		}
		dict := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode%s",
			ji.W, ji.H, cs, dp)
		if err := d.stream(obj.ref, dict, data, false); err != nil {
			return nil, err
		}
		obj.orientation, obj.passthrough = o, true
		d.images[key] = obj
		return obj, nil
	}

	// Fallback: decode, orient, optionally downsample, re-encode.
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("pdf: decode image %s: %w", src.Key, err)
	}
	if format == "jpeg" {
		if ex, err := ingest.ParseEXIF(bytes.NewReader(data)); err == nil {
			img = imgutil.ApplyOrientation(img, ex.Orientation)
		}
	}
	data = nil
	b := img.Bounds()
	if targetW > 0 && targetW < b.Dx() {
		th := targetH
		if th <= 0 {
			th = int(math.Round(float64(b.Dy()) * float64(targetW) / float64(b.Dx())))
		}
		img = imgutil.ResizeTo(img, targetW, max(1, th))
		b = img.Bounds()
	}
	if err := d.writeRaster(obj.ref, img, format == "jpeg"); err != nil {
		return nil, err
	}
	d.images[key] = obj
	return obj, nil
}

// writeRaster embeds a decoded image. JPEG-origin images are re-encoded as
// JPEG (q92); everything else is stored losslessly with Flate, with an
// /SMask when any pixel is not fully opaque.
func (d *Doc) writeRaster(ref int, img image.Image, asJPEG bool) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if asJPEG {
		flat := imgutil.FlattenOnWhite(img)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: 92}); err != nil {
			return err
		}
		dict := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode", w, h)
		return d.stream(ref, dict, buf.Bytes(), false)
	}
	rgb := make([]byte, 0, w*h*3)
	var alpha []byte
	hasAlpha := false
	nrgba, isNRGBA := img.(*image.NRGBA)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var c color.NRGBA
			if isNRGBA {
				c = nrgba.NRGBAAt(x, y)
			} else {
				c = color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			}
			rgb = append(rgb, c.R, c.G, c.B)
			if c.A != 255 {
				if !hasAlpha {
					hasAlpha = true
					alpha = bytes.Repeat([]byte{255}, (len(rgb)/3)-1)
				}
			}
			if hasAlpha {
				alpha = append(alpha, c.A)
			}
		}
	}
	dict := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8", w, h)
	if hasAlpha {
		mref := d.alloc()
		if err := d.stream(mref, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", w, h), alpha, true); err != nil {
			return err
		}
		dict += fmt.Sprintf(" /SMask %d 0 R", mref)
	}
	return d.stream(ref, dict, rgb, true)
}

// Image places src so that the crop window fills the frame (x, y, w, h) mm.
// The part of the image outside the frame is clipped. alpha 0 means opaque.
// If the effective resolution exceeds Doc.MaxDPI the image is resampled to
// Doc.TargetDPI; otherwise JPEGs are embedded unchanged.
func (p *Page) Image(src ImageSource, x, y, w, h float64, crop Crop, alpha float64) error {
	if crop.W <= 0 || crop.H <= 0 {
		return fmt.Errorf("pdf: empty crop for %s", src.Key)
	}
	d := p.doc
	if p.spec.BleedMode == FourEdge && !p.inCell {
		x, y, w, h, crop = p.extendFlushEdges(x, y, w, h, crop)
	}
	iw, ih := w/crop.W, h/crop.H // full displayed image size on the page, mm
	ix, iy := x-crop.X*iw, y-crop.Y*ih

	var tw, th int
	if src.W > 0 && src.H > 0 {
		dpi := float64(src.W) / (iw * p.scale / 25.4)
		if dpi > d.MaxDPI && d.TargetDPI > 0 {
			tw = max(1, int(math.Round(iw*p.scale/25.4*d.TargetDPI)))
			th = max(1, int(math.Round(float64(src.H)*float64(tw)/float64(src.W))))
		}
	}
	obj, err := d.image(src, tw, th)
	if err != nil {
		return err
	}
	p.images[obj.res] = obj.ref
	// Rectangle of the displayed image in PDF space (bottom-left origin).
	x0, y0 := p.px(ix), p.py(iy+ih)
	m := OrientationMatrix(obj.orientation, x0, y0, iw*MMToPt, ih*MMToPt)
	p.op("q")
	p.alpha(alpha)
	p.op("%s %s %s %s re W n", fmtNum(p.px(x)), fmtNum(p.py(y+h)), fmtNum(w*MMToPt), fmtNum(h*MMToPt))
	p.op("%s %s %s %s %s %s cm /%s Do", fmtNum(m[0]), fmtNum(m[1]), fmtNum(m[2]), fmtNum(m[3]), fmtNum(m[4]), fmtNum(m[5]), obj.res)
	p.op("Q")
	return nil
}

// extendFlushEdges grows a frame whose edge lies exactly on a trim edge out
// to the bleed edge, widening the crop window to match (clamped to the image,
// so at most a few millimetres of bleed are stretched).
func (p *Page) extendFlushEdges(x, y, w, h float64, c Crop) (float64, float64, float64, float64, Crop) {
	const eps = 0.01
	b := p.spec.Bleed
	if b <= 0 {
		return x, y, w, h, c
	}
	// grow extends one axis: start/length are the frame, cs/cl the crop window.
	grow := func(start, length, total, cs, cl float64) (float64, float64, float64, float64) {
		if math.Abs(start) <= eps { // flush with the leading edge
			ncl := cl * (length + b) / length
			right := cs + cl
			ncs := math.Max(0, right-ncl)
			cs, cl = ncs, right-ncs
			start, length = start-b, length+b
		}
		if math.Abs(start+length-total) <= eps { // flush with the trailing edge
			ncl := cl * (length + b) / length
			right := math.Min(1, cs+ncl)
			cl = right - cs
			length += b
		}
		return start, length, cs, cl
	}
	nx, nw, ncx, ncw := grow(x, w, p.curW, c.X, c.W)
	ny, nh, ncy, nch := grow(y, h, p.curH, c.Y, c.H)
	return nx, ny, nw, nh, Crop{X: ncx, Y: ncy, W: ncw, H: nch}
}
