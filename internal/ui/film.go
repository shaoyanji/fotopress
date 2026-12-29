//go:build gui

package ui

import (
	"fmt"
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/project"
)

type filmState struct {
	insert, del, clear widget.Clickable
}

func (a *App) layoutFilmstrip(gtx layout.Context, rect image.Rectangle) {
	ed := a.Ed
	fill(gtx, rect, colPanel)
	head := image.Rect(rect.Min.X, rect.Min.Y, rect.Max.X, rect.Min.Y+gtx.Dp(28))
	p := ed.Project()
	info := fmt.Sprintf("%d pages", len(p.Pages))
	if p.Type == project.Photobook {
		info += fmt.Sprintf("  ·  spine %.2f mm  ·  %s %d g/m²", ed.Spine(), p.Binding, p.PaperGSM)
	}
	a.label(gtx, image.Rect(head.Min.X+gtx.Dp(10), head.Min.Y+gtx.Dp(5), head.Max.X, head.Max.Y), info, 12*gtx.Metric.PxPerSp, fontBold, colText, text.Start, 1)
	bw, bh := gtx.Dp(104), gtx.Dp(22)
	bx := head.Max.X - gtx.Dp(10) - bw
	if p.Type == project.Photobook {
		if a.button(gtx, image.Rect(bx, head.Min.Y+3, bx+bw, head.Min.Y+3+bh), &a.top.film.clear, "Clear page", false) {
			if pg, _, ok := ed.Selected(); ok {
				a.fail(ed.ClearPage(pg))
			} else if sp := ed.Spreads(); ed.SpreadIndex() < len(sp) {
				for _, pg := range sp[ed.SpreadIndex()].Pages {
					a.fail(ed.ClearPage(pg))
				}
			}
		}
		bx -= bw + 4
		if a.button(gtx, image.Rect(bx, head.Min.Y+3, bx+bw, head.Min.Y+3+bh), &a.top.film.del, "Delete spread", false) {
			a.fail(ed.DeleteSpread(ed.SpreadIndex()))
		}
		bx -= bw + 4
		if a.button(gtx, image.Rect(bx, head.Min.Y+3, bx+bw, head.Min.Y+3+bh), &a.top.film.insert, "Insert spread", false) {
			a.fail(ed.InsertSpread(ed.SpreadIndex()))
		}
	}

	strip := image.Rect(rect.Min.X, head.Max.Y, rect.Max.X, rect.Max.Y)
	a.addRegion(region{r: strip, kind: regFilmStrip})
	spreads := ed.Spreads()
	size, b := ed.PageSize(), ed.BleedMM()
	ch := strip.Dy() - gtx.Dp(26)
	scale := float64(ch) / (size.H + 2*b)
	gap := gtx.Dp(10)
	total := gap
	cells := make([]int, len(spreads))
	for i, sp := range spreads {
		w := int(float64(len(sp.Pages)) * size.W * scale)
		if p.Type == project.Photobook {
			w = int(2 * size.W * scale) // every book spread has the same footprint
		}
		cells[i] = w
		total += w + gap
	}
	a.filmScroll = clampInt(a.filmScroll, 0, maxInt(0, total-strip.Dx()))
	x := strip.Min.X + gap - a.filmScroll
	for i, sp := range spreads {
		w := cells[i]
		if x+w < strip.Min.X {
			x += w + gap
			continue
		}
		if x > strip.Max.X {
			break
		}
		cell := image.Rect(x, strip.Min.Y+gtx.Dp(4), x+w, strip.Min.Y+gtx.Dp(4)+ch)
		vis := cell.Intersect(strip)
		g := canvasGeom{spread: i, scale: scale, ox: float64(cell.Min.X), oy: float64(cell.Min.Y) + b*scale}
		g.rect = cell
		drawClipped(gtx, strip, func() {
			fill(gtx, cell, colPanelAlt)
			for _, o := range ed.SpreadLayout(i) {
				pr := g.rectMM(o.X, 0, size.W, size.H)
				fill(gtx, pr, parseHex(ed.PageBackground(o.Page), colPaper))
				drawClipped(gtx, pr.Intersect(strip), func() {
					for _, it := range ed.Items(o.Page) {
						a.drawMini(gtx, g, o.X, it)
					}
				})
			}
			if i == ed.SpreadIndex() {
				strokeRect(gtx, cell.Inset(-2), 2, colAccent)
			}
			label := fmt.Sprint(sp.Pages[0] + 1)
			if len(sp.Pages) == 2 {
				label = fmt.Sprintf("%d–%d", sp.Pages[0]+1, sp.Pages[1]+1)
			}
			a.label(gtx, image.Rect(cell.Min.X, cell.Max.Y+2, cell.Max.X, cell.Max.Y+gtx.Dp(18)), label, 11*gtx.Metric.PxPerSp, fontRegular, colMuted, text.Middle, 1)
			if a.act == actFilm && a.dragMoved && i == a.filmFrom {
				fill(gtx, cell, color.NRGBA{0, 0, 0, 0x60})
			}
		})
		a.addRegion(region{r: vis, kind: regFilm, idx: i})
		x += w + gap
	}
}

func (a *App) drawMini(gtx layout.Context, g canvasGeom, originX float64, it project.Item) {
	r := g.rectMM(originX+it.X, it.Y, it.W, it.H)
	switch it.Kind {
	case project.ItemPhoto:
		if th, ok := a.Ed.Thumb(it.Photo); ok {
			ref, _ := a.Ed.Project().PhotoBySHA(it.Photo)
			c := it.ResolveCrop(ref.Width, ref.Height)
			drawCrop(gtx, a.imageOp("t:"+it.Photo, th), th.Bounds().Size(), r, project.Crop{X: c.X, Y: c.Y, W: c.W, H: c.H})
		} else {
			fill(gtx, r, colPlaceholder)
		}
	case project.ItemRect:
		fill(gtx, r, withAlpha(parseHex(it.Color, color.NRGBA{A: 255}), it.Opacity))
	case project.ItemText:
		h := maxInt(1, r.Dy()/4)
		fill(gtx, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+h), color.NRGBA{0x60, 0x60, 0x60, 0xa0})
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
