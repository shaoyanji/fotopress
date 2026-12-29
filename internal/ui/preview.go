//go:build gui

package ui

import (
	"fmt"
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
)

// layoutPreview draws the fullscreen spread view. Two-page softcover and
// hardcover spreads get a soft shadow over the centre gutter; layflat books
// and single pages do not.
func (a *App) layoutPreview(gtx layout.Context) {
	ed := a.Ed
	full := image.Rectangle{Max: a.size}
	fill(gtx, full, color.NRGBA{0x10, 0x10, 0x12, 0xff})
	pv := ed.Preview()
	g := a.fitSpread(full, pv.Spread, gtx.Dp(40))
	a.drawSpread(gtx, g, false)
	if ed.GutterShading() {
		size := ed.PageSize()
		cx := g.pt(size.W, 0).X
		w := int(size.W * g.scale * 0.035)
		top, bot := g.pt(0, 0).Y, g.pt(0, size.H).Y
		for side := 0; side < 2; side++ {
			var r image.Rectangle
			var a0, a1 color.NRGBA
			if side == 0 {
				r = image.Rect(cx-w, top, cx, bot)
				a0, a1 = color.NRGBA{0, 0, 0, 0}, color.NRGBA{0, 0, 0, 0x70}
			} else {
				r = image.Rect(cx, top, cx+w, bot)
				a0, a1 = color.NRGBA{0, 0, 0, 0x70}, color.NRGBA{0, 0, 0, 0}
			}
			paint.LinearGradientOp{Stop1: f32.Pt(float32(r.Min.X), 0), Stop2: f32.Pt(float32(r.Max.X), 0), Color1: a0, Color2: a1}.Add(gtx.Ops)
			cl := clip.Rect(r).Push(gtx.Ops)
			paint.PaintOp{}.Add(gtx.Ops)
			cl.Pop()
		}
		line(gtx, f32.Pt(float32(cx), float32(top)), f32.Pt(float32(cx), float32(bot)), 1, color.NRGBA{0, 0, 0, 0x50})
	}
	n := len(ed.Spreads())
	a.label(gtx, image.Rect(0, a.size.Y-gtx.Dp(28), a.size.X, a.size.Y), fmt.Sprintf("Spread %d / %d   ·   ← → navigate   ·   Esc / F11 / Space leave", pv.Spread+1, n),
		12*gtx.Metric.PxPerSp, fontRegular, colMuted, text.Middle, 1)
}
