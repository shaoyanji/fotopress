//go:build gui

package ui

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/project"
)

func fill(gtx layout.Context, r image.Rectangle, c color.NRGBA) {
	if r.Empty() {
		return
	}
	paint.FillShape(gtx.Ops, c, clip.Rect(r).Op())
}

func strokeRect(gtx layout.Context, r image.Rectangle, w float32, c color.NRGBA) {
	if r.Empty() {
		return
	}
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: clip.Rect(r).Path(), Width: w}.Op())
}

func line(gtx layout.Context, a, b f32.Point, w float32, c color.NRGBA) {
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(a)
	p.LineTo(b)
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: p.End(), Width: w}.Op())
}

// parseHex parses "#rrggbb"; anything else yields def.
func parseHex(s string, def color.NRGBA) color.NRGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return def
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return def
	}
	return color.NRGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
}

func withAlpha(c color.NRGBA, a float64) color.NRGBA {
	if a <= 0 || a >= 1 {
		return c
	}
	c.A = uint8(float64(c.A) * a)
	return c
}

// imageOp returns a cached paint.ImageOp. Editor images are immutable per key.
func (a *App) imageOp(key string, img image.Image) paint.ImageOp {
	if op, ok := a.imgOps[key]; ok {
		return op
	}
	if len(a.imgOps) > 1500 { // bounded: forget everything and rebuild lazily
		a.imgOps = map[string]paint.ImageOp{}
	}
	op := paint.NewImageOp(img)
	a.imgOps[key] = op
	return op
}

// drawCrop paints the crop window c of an image of size isz into frame.
func drawCrop(gtx layout.Context, im paint.ImageOp, isz image.Point, frame image.Rectangle, c project.Crop) {
	if frame.Empty() || c.W <= 0 || c.H <= 0 || isz.X == 0 || isz.Y == 0 {
		return
	}
	defer clip.Rect(frame).Push(gtx.Ops).Pop()
	sx := float32(frame.Dx()) / (float32(c.W) * float32(isz.X))
	sy := float32(frame.Dy()) / (float32(c.H) * float32(isz.Y))
	ox := float32(frame.Min.X) - float32(c.X)*float32(isz.X)*sx
	oy := float32(frame.Min.Y) - float32(c.Y)*float32(isz.Y)*sy
	aff := f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(sx, sy)).Offset(f32.Pt(ox, oy))
	defer op.Affine(aff).Push(gtx.Ops).Pop()
	im.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// drawCover paints the whole image covering frame (centre crop).
func drawCover(gtx layout.Context, im paint.ImageOp, isz image.Point, frame image.Rectangle) {
	if frame.Empty() || isz.X == 0 || isz.Y == 0 {
		return
	}
	c := project.CoverCrop(isz.X, isz.Y, float64(frame.Dx()), float64(frame.Dy()), 1, 0, 0)
	drawCrop(gtx, im, isz, frame, c)
}

// label draws text inside r. sizePx is the glyph size in pixels.
func (a *App) label(gtx layout.Context, r image.Rectangle, s string, sizePx float32, f font.Font, col color.NRGBA, align text.Alignment, maxLines int) {
	if s == "" || r.Empty() {
		return
	}
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: col}.Add(gtx.Ops)
	mat := m.Stop()
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Exact(r.Size())
	widget.Label{Alignment: align, MaxLines: maxLines}.Layout(g, a.Th.Shaper, f, unit.Sp(sizePx/gtx.Metric.PxPerSp), s, mat)
}

var (
	fontRegular = font.Font{Typeface: "Go"}
	fontBold    = font.Font{Typeface: "Go", Weight: font.Bold}
	fontItalic  = font.Font{Typeface: "Go", Style: font.Italic}
)

func projectFont(name string) font.Font {
	f := fontRegular
	if strings.Contains(name, "bold") {
		f.Weight = font.Bold
	}
	if strings.Contains(name, "italic") {
		f.Style = font.Italic
	}
	return f
}

// at lays w out in the absolute rectangle r.
func at(gtx layout.Context, r image.Rectangle, w layout.Widget) layout.Dimensions {
	if r.Empty() {
		return layout.Dimensions{}
	}
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Exact(r.Size())
	return w(g)
}

func ptRect(p image.Point, half int) image.Rectangle {
	return image.Rect(p.X-half, p.Y-half, p.X+half, p.Y+half)
}

// drawClipped runs draw with painting limited to r.
func drawClipped(gtx layout.Context, r image.Rectangle, draw func()) {
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	draw()
}

var colorBlack = color.NRGBA{A: 255}

type colorNRGBA = color.NRGBA

func unitDp(v int) unit.Dp { return unit.Dp(v) }

// clipTo limits painting and input to r until the returned func is called.
func clipTo(gtx layout.Context, r image.Rectangle) func() {
	st := clip.Rect(r).Push(gtx.Ops)
	return st.Pop
}
