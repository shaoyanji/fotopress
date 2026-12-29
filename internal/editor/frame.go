package editor

import (
	"errors"
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/project"
)

const (
	// MaxZoom is the largest magnification of a photo inside its frame.
	MaxZoom = 8.0
	// MinCropFraction is the smallest explicit crop window (fraction of the image).
	MinCropFraction = 0.02
)

func clampCrop(c project.Crop) project.Crop {
	c.W = clamp(c.W, MinCropFraction, 1)
	c.H = clamp(c.H, MinCropFraction, 1)
	c.X = clamp(c.X, 0, 1-c.W)
	c.Y = clamp(c.Y, 0, 1-c.H)
	return c
}

// focusFor inverts CoverCrop's position formula X = (1-w) * (0.5 + focus).
func focusFor(pos, w float64) float64 {
	if 1-w < 1e-9 {
		return 0
	}
	return clamp(pos/(1-w)-0.5, -0.5, 0.5)
}

// panItem moves the image inside the frame by (dx, dy) mm (positive moves the
// image right/down). The crop window stays inside the image.
func panItem(it project.Item, ref project.PhotoRef, dx, dy float64) project.Item {
	if it.W <= 0 || it.H <= 0 {
		return it
	}
	c := it.ResolveCrop(ref.Width, ref.Height)
	c.X = clamp(c.X-dx/it.W*c.W, 0, 1-c.W)
	c.Y = clamp(c.Y-dy/it.H*c.H, 0, 1-c.H)
	if it.Crop != nil {
		it.Crop = &c
		return it
	}
	cw := project.CoverCrop(ref.Width, ref.Height, it.W, it.H, it.Zoom, 0, 0)
	it.FocusX, it.FocusY = focusFor(c.X, cw.W), focusFor(c.Y, cw.H)
	return it
}

// zoomItem magnifies by factor around the page point (x, y), keeping the
// image detail under that point fixed where possible.
func zoomItem(it project.Item, ref project.PhotoRef, x, y, factor float64) project.Item {
	if it.W <= 0 || it.H <= 0 || factor <= 0 {
		return it
	}
	old := it.ResolveCrop(ref.Width, ref.Height)
	u := clamp((x-it.X)/it.W, 0, 1)
	v := clamp((y-it.Y)/it.H, 0, 1)
	sx, sy := old.X+u*old.W, old.Y+v*old.H // image point under the cursor

	var nw, nh float64
	if it.Crop != nil {
		nw, nh = old.W/factor, old.H/factor
		// keep the crop's aspect, never larger than the image or tiny
		nw, nh = clamp(nw, MinCropFraction, 1), clamp(nh, MinCropFraction, 1)
	} else {
		z := it.Zoom
		if z < 1 {
			z = 1
		}
		z = clamp(z*factor, 1, MaxZoom)
		it.Zoom = z
		c := project.CoverCrop(ref.Width, ref.Height, it.W, it.H, z, 0, 0)
		nw, nh = c.W, c.H
	}
	nc := project.Crop{X: sx - u*nw, Y: sy - v*nh, W: nw, H: nh}
	nc.X, nc.Y = clamp(nc.X, 0, 1-nw), clamp(nc.Y, 0, 1-nh)
	if it.Crop != nil {
		it.Crop = &nc
		return it
	}
	it.FocusX, it.FocusY = focusFor(nc.X, nw), focusFor(nc.Y, nh)
	return it
}

// ZoomAt zooms the photo in a frame with the mouse wheel. Consecutive zooms
// of the same frame merge into one undo step.
func (e *Editor) ZoomAt(page, item int, x, y, factor float64) error {
	it, ok := e.Item(page, item)
	if !ok || it.Kind != project.ItemPhoto {
		return errors.New("editor: not a photo frame")
	}
	ref, ok := e.photoRef(it.Photo)
	if !ok {
		return errors.New("editor: photo not in project")
	}
	nxt := zoomItem(it, ref, x, y, factor)
	return e.editKeyed("Zoom photo", fmt.Sprintf("zoom:%d:%d", page, item), func(p *project.Project) error {
		p.Pages[page].Items[item] = nxt
		return nil
	})
}

// PanBy pans the photo inside its frame by (dx, dy) mm as one undo step.
func (e *Editor) PanBy(page, item int, dx, dy float64) error {
	it, ok := e.Item(page, item)
	if !ok || it.Kind != project.ItemPhoto {
		return errors.New("editor: not a photo frame")
	}
	ref, ok := e.photoRef(it.Photo)
	if !ok {
		return errors.New("editor: photo not in project")
	}
	nxt := panItem(it, ref, dx, dy)
	return e.edit("Pan photo", func(p *project.Project) error { p.Pages[page].Items[item] = nxt; return nil })
}

// ResetCrop restores the automatic crop (centred on the photo's focal point).
func (e *Editor) ResetCrop(page, item int) error {
	it, ok := e.Item(page, item)
	if !ok || it.Kind != project.ItemPhoto {
		return errors.New("editor: not a photo frame")
	}
	ref, _ := e.photoRef(it.Photo)
	return e.edit("Reset crop", func(p *project.Project) error {
		x := &p.Pages[page].Items[item]
		x.Crop, x.Zoom, x.FocusX, x.FocusY = nil, 1, ref.FocusX, ref.FocusY
		return nil
	})
}

// FrameDPI returns the effective print resolution of a photo frame and its
// preflight class (0 good, project.Warning, project.Error).
func (e *Editor) FrameDPI(page, item int) (float64, project.Severity, bool) {
	it, ok := e.Item(page, item)
	if !ok || it.Kind != project.ItemPhoto {
		return 0, 0, false
	}
	ref, ok := e.photoRef(it.Photo)
	if !ok {
		return 0, 0, false
	}
	dpi := project.CropDPI(ref.Width, ref.Height, it.ResolveCrop(ref.Width, ref.Height), it.W, it.H)
	return dpi, project.DPISeverity(dpi), true
}

// ---- generic item updates with validation ----

// Validate clamps an item's editable fields to sane values.
func validate(it project.Item) project.Item {
	it.W, it.H = math.Max(it.W, 1), math.Max(it.H, 1)
	if it.Opacity < 0 {
		it.Opacity = 0
	}
	if it.Opacity > 1 {
		it.Opacity = 1
	}
	if it.Kind == project.ItemText {
		if it.SizePt != 0 {
			it.SizePt = clamp(it.SizePt, 4, 200)
		}
		switch it.Align {
		case "", "left", "center", "right":
		default:
			it.Align = ""
		}
		it.Tracking = clamp(it.Tracking, -5, 50)
	}
	it.BorderMM = clamp(it.BorderMM, 0, math.Min(it.W, it.H)/2)
	if it.Zoom != 0 {
		it.Zoom = clamp(it.Zoom, 1, MaxZoom)
	}
	return it
}

// UpdateItem applies fn to an item as one undo step; the result is validated.
func (e *Editor) UpdateItem(page, item int, name string, fn func(*project.Item)) error {
	if err := e.validItem(page, item); err != nil {
		return err
	}
	return e.edit(name, func(p *project.Project) error {
		it := p.Pages[page].Items[item]
		fn(&it)
		p.Pages[page].Items[item] = validate(it)
		return nil
	})
}

// SetFrame sets a frame's position and size numerically (mm).
func (e *Editor) SetFrame(page, item int, x, y, w, h float64) error {
	if w < 1 || h < 1 {
		return errors.New("editor: a frame must be at least 1 mm wide and high")
	}
	if math.IsNaN(x+y+w+h) || math.IsInf(x+y+w+h, 0) {
		return errors.New("editor: invalid frame numbers")
	}
	return e.UpdateItem(page, item, "Set frame", func(it *project.Item) { it.X, it.Y, it.W, it.H = x, y, w, h })
}

// SetOpacity sets 0..1.
func (e *Editor) SetOpacity(page, item int, v float64) error {
	return e.UpdateItem(page, item, "Set opacity", func(it *project.Item) { it.Opacity = v })
}

// SetBorder sets a frame border; colour "" keeps the current one.
func (e *Editor) SetBorder(page, item int, mm float64, color string) error {
	return e.UpdateItem(page, item, "Set border", func(it *project.Item) {
		it.BorderMM = mm
		if color != "" {
			it.BorderColor = color
		}
	})
}

// ---- text layers ----

// TextStyle is the editable look of a text layer.
type TextStyle struct {
	Text     string
	SizePt   float64
	Tracking float64
	Align    string
	Opacity  float64
	Shadow   bool
	Color    string
	Font     string
}

// AddText adds a text layer at (x, y) mm on a page and selects it.
func (e *Editor) AddText(page int, x, y float64) (int, error) {
	if err := e.validPage(page); err != nil {
		return -1, err
	}
	idx := -1
	err := e.edit("Add text", func(p *project.Project) error {
		p.Pages[page].Items = append(p.Pages[page].Items, project.Item{Kind: project.ItemText, X: x, Y: y, W: 60, H: 10,
			Text: "Text", Font: "sans", SizePt: 18, Color: "#222222"})
		idx = len(p.Pages[page].Items) - 1
		return nil
	})
	if err == nil {
		e.sel = Selection{page, idx}
	}
	return idx, err
}

// SetText restyles a text layer.
func (e *Editor) SetText(page, item int, s TextStyle) error {
	it, ok := e.Item(page, item)
	if !ok || it.Kind != project.ItemText {
		return errors.New("editor: not a text layer")
	}
	if strings.ContainsRune(s.Text, 0) {
		return errors.New("editor: text contains a NUL character")
	}
	switch s.Font {
	case "", "sans", "sans-bold", "sans-italic", "sans-bolditalic":
	default:
		return fmt.Errorf("editor: unknown font %q", s.Font)
	}
	return e.UpdateItem(page, item, "Edit text", func(it *project.Item) {
		it.Text, it.SizePt, it.Tracking, it.Align, it.Opacity, it.Shadow = s.Text, s.SizePt, s.Tracking, s.Align, s.Opacity, s.Shadow
		if s.Color != "" {
			it.Color = s.Color
		}
		if s.Font != "" {
			it.Font = s.Font
		}
	})
}

// ---- drag & drop of photos ----

// DropSwap implements dragging a photo frame onto another: the two frames
// exchange their photos (crop is reset to each photo's focal point). The
// target is the photo frame under (x, y) on dstPage. Dropping onto empty
// space does nothing.
func (e *Editor) DropSwap(srcPage, srcItem, dstPage int, x, y float64) error {
	src, ok := e.Item(srcPage, srcItem)
	if !ok || src.Kind != project.ItemPhoto {
		return errors.New("editor: the dragged item is not a photo frame")
	}
	skip := -1
	if dstPage == srcPage {
		skip = srcItem
	}
	dst := e.HitPhoto(dstPage, x, y, skip)
	if dst < 0 {
		return nil
	}
	if dstPage == srcPage && dst == srcItem {
		return nil
	}
	return e.edit("Swap photos", func(p *project.Project) error {
		a := &p.Pages[srcPage].Items[srcItem]
		b := &p.Pages[dstPage].Items[dst]
		a.Photo, b.Photo = b.Photo, a.Photo
		for _, it := range []*project.Item{a, b} {
			if it.Crop != nil {
				continue // spread halves keep their window
			}
			ref, _ := p.PhotoBySHA(it.Photo)
			it.Zoom = 1
			if ref != nil {
				it.FocusX, it.FocusY = ref.FocusX, ref.FocusY
			}
		}
		return nil
	})
}

// DropAsset places a tray photo into the frame under (x, y). On a page with
// no photo frames it creates one filling the usable area.
func (e *Editor) DropAsset(sha string, page int, x, y float64) error {
	if _, ok := e.photoRef(sha); !ok {
		return errors.New("editor: unknown photo")
	}
	if err := e.validPage(page); err != nil {
		return err
	}
	dst := e.HitPhoto(page, x, y, -1)
	if dst < 0 {
		for _, it := range e.Items(page) {
			if it.Kind == project.ItemPhoto {
				return errors.New("editor: drop the photo onto a frame")
			}
		}
		return e.edit("Add photo", func(p *project.Project) error {
			ref, _ := p.PhotoBySHA(sha)
			a := layout.Rect{X: 10, Y: 10, W: e.PageSize().W - 20, H: e.PageSize().H - 20}
			if p.Type == project.Photobook {
				a = e.bookOptions().PageArea(page)
			}
			p.Pages[page].Items = append([]project.Item{{Kind: project.ItemPhoto, Photo: sha, X: a.X, Y: a.Y, W: a.W, H: a.H, Zoom: 1, FocusX: ref.FocusX, FocusY: ref.FocusY}}, p.Pages[page].Items...)
			return nil
		})
	}
	return e.edit("Place photo", func(p *project.Project) error {
		it := &p.Pages[page].Items[dst]
		ref, _ := p.PhotoBySHA(sha)
		it.Photo, it.Zoom, it.FocusX, it.FocusY = sha, 1, ref.FocusX, ref.FocusY
		if it.Crop != nil { // a spread half cannot be refilled with an unrelated photo
			it.Crop = nil
		}
		return nil
	})
}

// ---- colours and the eyedropper ----

// ColorTarget says what an eyedropper pick colours.
type ColorTarget int

const (
	TargetPageBackground ColorTarget = iota
	TargetItemColor                  // text colour / rect fill of the selection
	TargetItemBorder
)

// Sample is a colour read from the canvas.
type Sample struct {
	Hex    string // "#rrggbb"
	Source string // "photo", "rect" or "background"
}

// SetEyedropper switches the eyedropper tool (hotkey I).
func (e *Editor) SetEyedropper(on bool) { e.eyedrop = on }

// Eyedropper reports whether the tool is active.
func (e *Editor) Eyedropper() bool { return e.eyedrop }

// SampleAt reads the colour under page point (x, y): the pixel of the photo
// proxy that is drawn there, else the colour of a rect, else the page
// background. It needs the photo's proxy to be cached; if it is not yet,
// loading starts and ok is false.
func (e *Editor) SampleAt(page int, x, y float64) (Sample, bool) {
	if e.validPage(page) != nil {
		return Sample{}, false
	}
	items := e.Items(page)
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if x < it.X || y < it.Y || x > it.X+it.W || y > it.Y+it.H {
			continue
		}
		switch it.Kind {
		case project.ItemPhoto:
			img, ok := e.Proxy(it.Photo)
			if !ok {
				return Sample{}, false
			}
			ref, _ := e.photoRef(it.Photo)
			c := it.ResolveCrop(ref.Width, ref.Height)
			u, v := (x-it.X)/it.W, (y-it.Y)/it.H
			b := img.Bounds()
			px := clampInt(int((c.X+u*c.W)*float64(b.Dx())), 0, b.Dx()-1) + b.Min.X
			py := clampInt(int((c.Y+v*c.H)*float64(b.Dy())), 0, b.Dy()-1) + b.Min.Y
			return Sample{Hex: hexOf(img, px, py), Source: "photo"}, true
		case project.ItemRect:
			if it.Opacity == 0 || it.Opacity == 1 {
				return Sample{Hex: normHex(it.Color), Source: "rect"}, true
			}
		}
	}
	return Sample{Hex: normHex(e.Project().Pages[page].Background), Source: "background"}, true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normHex(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return "#ffffff"
	}
	return "#" + strings.ToLower(s)
}

func hexOf(img image.Image, x, y int) string {
	r, g, b, a := img.At(x, y).RGBA()
	if a == 0 {
		return "#ffffff"
	}
	// un-premultiply
	r, g, b = r*0xffff/a, g*0xffff/a, b*0xffff/a
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

// PickColor samples the colour at (x, y) and applies it to target. The
// eyedropper tool is switched off afterwards.
func (e *Editor) PickColor(page int, x, y float64, target ColorTarget) (Sample, error) {
	s, ok := e.SampleAt(page, x, y)
	if !ok {
		return Sample{}, errors.New("editor: the photo is still loading")
	}
	e.eyedrop = false
	return s, e.ApplyColor(page, target, s.Hex)
}

// ApplyColor sets a colour on the page background or the selected item.
func (e *Editor) ApplyColor(page int, target ColorTarget, hex string) error {
	hex = normHex(hex)
	switch target {
	case TargetPageBackground:
		if err := e.validPage(page); err != nil {
			return err
		}
		return e.edit("Page background", func(p *project.Project) error { p.Pages[page].Background = hex; return nil })
	case TargetItemColor, TargetItemBorder:
		pg, it, ok := e.Selected()
		if !ok {
			return errors.New("editor: select a frame first")
		}
		return e.UpdateItem(pg, it, "Set colour", func(x *project.Item) {
			if target == TargetItemBorder {
				x.BorderColor = hex
				if x.BorderMM == 0 {
					x.BorderMM = 1
				}
			} else {
				x.Color = hex
			}
		})
	}
	return errors.New("editor: unknown colour target")
}
