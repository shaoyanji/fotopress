//go:build gui

package ui

import (
	"image"
	"image/color"
	"math"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

// canvasGeom maps spread millimetres to window pixels.
type canvasGeom struct {
	rect   image.Rectangle
	spread int
	scale  float64 // px per mm
	ox, oy float64 // window position of spread coordinate (0, 0)
}

func (g canvasGeom) pt(x, y float64) image.Point {
	return image.Pt(int(math.Round(g.ox+x*g.scale)), int(math.Round(g.oy+y*g.scale)))
}

func (g canvasGeom) rectMM(x, y, w, h float64) image.Rectangle {
	return image.Rectangle{Min: g.pt(x, y), Max: g.pt(x+w, y+h)}
}

func (g canvasGeom) toMM(p image.Point) (x, y float64) {
	if g.scale == 0 {
		return 0, 0
	}
	return (float64(p.X) - g.ox) / g.scale, (float64(p.Y) - g.oy) / g.scale
}

// fitSpread computes the geometry that centres a spread in rect.
func (a *App) fitSpread(rect image.Rectangle, spread int, pad int) canvasGeom {
	ed := a.Ed
	b := ed.BleedMM()
	w, h := ed.SpreadWidth()+2*b, ed.PageSize().H+2*b
	availW, availH := float64(rect.Dx()-2*pad), float64(rect.Dy()-2*pad)
	s := math.Min(availW/w, availH/h)
	if s <= 0 || math.IsInf(s, 0) {
		s = 1
	}
	return canvasGeom{rect: rect, spread: spread, scale: s,
		ox: float64(rect.Min.X) + (float64(rect.Dx())-ed.SpreadWidth()*s)/2,
		oy: float64(rect.Min.Y) + (float64(rect.Dy())-ed.PageSize().H*s)/2}
}

func (a *App) layoutCanvas(gtx layout.Context, rect image.Rectangle) {
	ed := a.Ed
	fill(gtx, rect, colCanvas)
	a.addRegion(region{r: rect, kind: regCanvas})
	bar := image.Rect(rect.Min.X, rect.Min.Y, rect.Max.X, rect.Min.Y+gtx.Dp(34))
	a.layoutCanvasBar(gtx, bar)
	body := image.Rect(rect.Min.X, bar.Max.Y, rect.Max.X, rect.Max.Y)
	if len(ed.Spreads()) == 0 {
		a.label(gtx, body.Inset(gtx.Dp(20)), "Add a photo folder in the tray and press Auto-Build.", 16*gtx.Metric.PxPerSp, fontRegular, colMuted, text.Middle, 3)
		return
	}
	a.cv = a.fitSpread(body, ed.SpreadIndex(), gtx.Dp(24))
	a.drawSpread(gtx, a.cv, true)
	if a.act == actAsset && a.dragMoved {
		a.drawDragGhost(gtx)
	}
}

func (a *App) layoutCanvasBar(gtx layout.Context, bar image.Rectangle) {
	fill(gtx, bar, colPanel)
	ed := a.Ed
	x := bar.Min.X + gtx.Dp(6)
	w, h, gap := gtx.Dp(62), bar.Dy()-gtx.Dp(8), gtx.Dp(4)
	next := func(width int) image.Rectangle {
		r := image.Rect(x, bar.Min.Y+gtx.Dp(4), x+width, bar.Min.Y+gtx.Dp(4)+h)
		x += width + gap
		return r
	}
	toggle := func(c *widget.Clickable, label string, v *bool) {
		if a.button(gtx, next(w), c, label, *v) {
			*v = !*v
		}
	}
	toggle(&a.top.vTrim, "Trim", &ed.View.Trim)
	toggle(&a.top.vBleed, "Bleed", &ed.View.Bleed)
	toggle(&a.top.vGutter, "Gutter", &ed.View.Gutter)
	toggle(&a.top.vPunch, "Wire-O", &ed.View.Punch)
	toggle(&a.top.vGrid, "Grid", &ed.View.Grid)
	toggle(&a.top.vSnap, "Snap", &ed.Snap.Enabled)
	if a.button(gtx, next(gtx.Dp(92)), &a.top.eyedrop, "Eyedropper (I)", ed.Eyedropper()) {
		ed.SetEyedropper(!ed.Eyedropper())
	}
	if a.button(gtx, next(gtx.Dp(86)), &a.top.preview, "Preview (F11)", false) {
		ed.TogglePreview()
	}
	// spread navigation on the right
	if a.pendingAsset != "" {
		a.text(gtx, image.Rect(x+gtx.Dp(8), bar.Min.Y, bar.Max.X, bar.Max.Y), "Placing a photo: click a frame", 12, colAccent)
	}
}

// drawSpread paints the pages of a spread. interactive adds the editing
// overlays (selection, guides, handles, safe zones).
func (a *App) drawSpread(gtx layout.Context, g canvasGeom, interactive bool) {
	ed := a.Ed
	size, bleed := ed.PageSize(), ed.BleedMM()
	for _, o := range ed.SpreadLayout(g.spread) {
		paper := g.rectMM(o.X, 0, size.W, size.H)
		bleedR := g.rectMM(o.X-bleed, -bleed, size.W+2*bleed, size.H+2*bleed)
		// shadow + bleed area
		fill(gtx, bleedR.Add(image.Pt(3, 3)), color.NRGBA{0, 0, 0, 0x50})
		bg := parseHex(ed.PageBackground(o.Page), colPaper)
		fill(gtx, bleedR, bg)
		func() {
			defer clip.Rect(bleedR).Push(gtx.Ops).Pop()
			for i, it := range ed.Items(o.Page) {
				a.drawItem(gtx, g, o.X, it)
				_ = i
			}
		}()
		if !interactive {
			continue
		}
		a.drawOverlays(gtx, g, o, paper, bleedR)
	}
	if !interactive {
		return
	}
	a.drawSelection(gtx, g)
	a.drawGuides(gtx, g)
}

func (a *App) drawOverlays(gtx layout.Context, g canvasGeom, o editor.PageOrigin, paper, bleedR image.Rectangle) {
	ed := a.Ed
	size := ed.PageSize()
	p := ed.Project()
	if ed.View.Grid && ed.Snap.GridMM > 0 {
		for x := ed.Snap.GridMM; x < size.W; x += ed.Snap.GridMM {
			px := float32(g.pt(o.X+x, 0).X)
			line(gtx, f32.Pt(px, float32(paper.Min.Y)), f32.Pt(px, float32(paper.Max.Y)), 1, colGrid)
		}
		for y := ed.Snap.GridMM; y < size.H; y += ed.Snap.GridMM {
			py := float32(g.pt(0, y).Y)
			line(gtx, f32.Pt(float32(paper.Min.X), py), f32.Pt(float32(paper.Max.X), py), 1, colGrid)
		}
	}
	if ed.View.Bleed {
		strokeRect(gtx, bleedR, 1, colBleedLine)
	}
	if ed.View.Trim {
		strokeRect(gtx, paper, 1, colTrimLine)
		strokeRect(gtx, g.rectMM(o.X+project.DefaultSafeMM, project.DefaultSafeMM, size.W-2*project.DefaultSafeMM, size.H-2*project.DefaultSafeMM), 1, colSafeLine)
	}
	if ed.View.Gutter && p.Type == project.Photobook && p.Binding != project.Layflat {
		// Gutter safe zone next to the binding.
		left := o.Page%2 == 0 // right-hand page: binding on its left
		gw := project.DefaultGutterSafeMM
		x := o.X
		if !left {
			x = o.X + size.W - gw
		}
		fill(gtx, g.rectMM(x, 0, gw, size.H), colGutter)
	}
	if ed.View.Punch && p.Type == project.Calendar && p.Calendar != nil && p.Calendar.PunchMM > 0 {
		r := g.rectMM(o.X, 0, size.W, p.Calendar.PunchMM)
		fill(gtx, r, colPunch)
		line(gtx, f32.Pt(float32(r.Min.X), float32(r.Max.Y)), f32.Pt(float32(r.Max.X), float32(r.Max.Y)), 1, color.NRGBA{0xd0, 0x30, 0xc0, 0xd0})
	}
}

// drawItem paints one item of a page whose left edge is at spread x = originX.
func (a *App) drawItem(gtx layout.Context, g canvasGeom, originX float64, it project.Item) {
	r := g.rectMM(originX+it.X, it.Y, it.W, it.H)
	switch it.Kind {
	case project.ItemRect:
		fill(gtx, r, withAlpha(parseHex(it.Color, color.NRGBA{A: 255}), it.Opacity))
		a.drawBorder(gtx, g, r, it)
	case project.ItemPhoto:
		ref, ok := a.Ed.Project().PhotoBySHA(it.Photo)
		if !ok {
			fill(gtx, r, colPlaceholder)
			return
		}
		img, ready := a.Ed.Proxy(it.Photo)
		if !ready {
			// show the thumbnail while the big proxy loads
			if th, ok := a.Ed.Thumb(it.Photo); ok {
				img, ready = th, true
			}
		}
		if !ready {
			fill(gtx, r, colPlaceholder)
			a.label(gtx, r.Inset(4), "loading…", 11*gtx.Metric.PxPerSp, fontItalic, colMuted, text.Middle, 1)
			return
		}
		key := "p:" + it.Photo
		if _, ok := a.Ed.Proxy(it.Photo); !ok {
			key = "t:" + it.Photo
		}
		im := a.imageOp(key, img)
		c := it.ResolveCrop(ref.Width, ref.Height)
		drawCrop(gtx, im, img.Bounds().Size(), r, project.Crop{X: c.X, Y: c.Y, W: c.W, H: c.H})
		if it.Opacity > 0 && it.Opacity < 1 {
			fill(gtx, r, withAlpha(colPaper, 1-it.Opacity))
		}
		a.drawBorder(gtx, g, r, it)
	case project.ItemText:
		a.drawTextItem(gtx, g, r, it)
	}
}

func (a *App) drawBorder(gtx layout.Context, g canvasGeom, r image.Rectangle, it project.Item) {
	if it.BorderMM <= 0 {
		return
	}
	bw := int(math.Max(1, math.Round(it.BorderMM*g.scale)))
	c := parseHex(it.BorderColor, colPaper)
	fill(gtx, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+bw), c)
	fill(gtx, image.Rect(r.Min.X, r.Max.Y-bw, r.Max.X, r.Max.Y), c)
	fill(gtx, image.Rect(r.Min.X, r.Min.Y+bw, r.Min.X+bw, r.Max.Y-bw), c)
	fill(gtx, image.Rect(r.Max.X-bw, r.Min.Y+bw, r.Max.X, r.Max.Y-bw), c)
}

func (a *App) drawTextItem(gtx layout.Context, g canvasGeom, r image.Rectangle, it project.Item) {
	size := it.SizePt
	if size <= 0 {
		size = 10
	}
	px := float32(size / pdf.MMToPt * g.scale)
	if px < 3 {
		return
	}
	col := withAlpha(parseHex(it.Color, color.NRGBA{0x22, 0x22, 0x22, 255}), it.Opacity)
	align := text.Start
	switch it.Align {
	case "center":
		align = text.Middle
	case "right":
		align = text.End
	}
	f := projectFont(it.Font)
	draw := func() {
		box := r
		if it.Rotate != 0 { // rotated text is centred in its box
			lineH := int(px * 1.2)
			box = image.Rect(r.Min.X, r.Min.Y+(r.Dy()-lineH)/2, r.Max.X, r.Min.Y+(r.Dy()-lineH)/2+lineH)
			align = text.Middle
		}
		if it.Shadow {
			a.label(gtx, box.Add(image.Pt(int(math.Max(1, 0.35*g.scale)), int(math.Max(1, 0.35*g.scale)))), it.Text, px, f, color.NRGBA{0, 0, 0, 0x60}, align, 0)
		}
		a.label(gtx, box, it.Text, px, f, col, align, 0)
	}
	if it.Rotate != 0 {
		c := f32.Pt(float32(r.Min.X+r.Max.X)/2, float32(r.Min.Y+r.Max.Y)/2)
		defer op.Affine(f32.Affine2D{}.Rotate(c, float32(-it.Rotate*math.Pi/180))).Push(gtx.Ops).Pop()
	}
	draw()
}

func (a *App) selectionRect(g canvasGeom) (image.Rectangle, bool) {
	ed := a.Ed
	page, idx, ok := ed.Selected()
	if !ok || a.cv.spread < 0 {
		return image.Rectangle{}, false
	}
	for _, o := range ed.SpreadLayout(g.spread) {
		if o.Page == page {
			it, ok := ed.Item(page, idx)
			if !ok {
				return image.Rectangle{}, false
			}
			return g.rectMM(o.X+it.X, it.Y, it.W, it.H), true
		}
	}
	return image.Rectangle{}, false
}

func (a *App) drawSelection(gtx layout.Context, g canvasGeom) {
	r, ok := a.selectionRect(g)
	if !ok {
		return
	}
	strokeRect(gtx, r, 2, colAccent)
	cx, cy := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2
	for _, p := range []image.Point{{r.Min.X, r.Min.Y}, {cx, r.Min.Y}, {r.Max.X, r.Min.Y}, {r.Max.X, cy}, {r.Max.X, r.Max.Y}, {cx, r.Max.Y}, {r.Min.X, r.Max.Y}, {r.Min.X, cy}} {
		fill(gtx, ptRect(p, 4), colPaper)
		strokeRect(gtx, ptRect(p, 4), 1.5, colAccent)
	}
	// DPI badge
	if dpi, sev, ok := a.Ed.FrameDPI(a.selPage(), a.selItem()); ok {
		col, label := colGood, "OK"
		switch sev {
		case project.Warning:
			col, label = colAmber, "low"
		case project.Error:
			col, label = colBad, "too low"
		}
		badge := image.Rect(r.Min.X, r.Min.Y-gtx.Dp(18), r.Min.X+gtx.Dp(110), r.Min.Y-2)
		fill(gtx, badge, col)
		a.label(gtx, badge.Inset(3), "  "+itoa(int(dpi))+" DPI "+label, 11*gtx.Metric.PxPerSp, fontBold, color.NRGBA{0, 0, 0, 255}, text.Start, 1)
	}
}

func (a *App) selPage() int { p, _, _ := a.Ed.Selected(); return p }
func (a *App) selItem() int { _, i, _ := a.Ed.Selected(); return i }

func (a *App) drawGuides(gtx layout.Context, g canvasGeom) {
	ed := a.Ed
	if _, ok := ed.Dragging(); !ok {
		return
	}
	for _, gd := range ed.Guides() {
		if gd.Vertical {
			x := float32(g.pt(a.dragOriginMM+gd.Pos, 0).X)
			line(gtx, f32.Pt(x, float32(g.rect.Min.Y)), f32.Pt(x, float32(g.rect.Max.Y)), 1, colGuide)
		} else {
			y := float32(g.pt(0, gd.Pos).Y)
			line(gtx, f32.Pt(float32(g.rect.Min.X), y), f32.Pt(float32(g.rect.Max.X), y), 1, colGuide)
		}
	}
}

func (a *App) drawDragGhost(gtx layout.Context) {
	if th, ok := a.Ed.Thumb(a.dragSHA); ok {
		r := image.Rect(a.dragPos.X-40, a.dragPos.Y-30, a.dragPos.X+40, a.dragPos.Y+30)
		drawCover(gtx, a.imageOp("t:"+a.dragSHA, th), th.Bounds().Size(), r)
		strokeRect(gtx, r, 2, colAccent)
	}
}

func itoa(n int) string { return fmtInt(n) }
