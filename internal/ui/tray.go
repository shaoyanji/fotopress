//go:build gui

package ui

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/editor"
)

type trayState struct {
	folder  *field
	query   *field
	add     widget.Clickable
	filters [4]widget.Clickable
	cancel  widget.Clickable
	lastQ   string
}

func (a *App) initTray() {
	a.tray.folder = newField(true)
	a.tray.query = newField(true)
}

func (a *App) layoutTray(gtx layout.Context, rect image.Rectangle) {
	ed := a.Ed
	fill(gtx, rect, colPanel)
	a.addRegion(region{r: rect, kind: regTray})
	pad, rowH := gtx.Dp(8), gtx.Dp(26)
	y := rect.Min.Y + pad
	row := func(h int) image.Rectangle {
		r := image.Rect(rect.Min.X+pad, y, rect.Max.X-pad, y+h)
		y += h + gtx.Dp(5)
		return r
	}

	// folder + Add
	fr := row(rowH)
	addW := gtx.Dp(54)
	if p, ok := a.tray.folder.poll(gtx, a.tray.folder.ed.Text()); ok && strings.TrimSpace(p) != "" {
		a.fail(ed.AutoBuild(splitPaths(p)))
	}
	a.drawField(gtx, image.Rect(fr.Min.X, fr.Min.Y, fr.Max.X-addW-4, fr.Max.Y), a.tray.folder, "photo folder path")
	if a.button(gtx, image.Rect(fr.Max.X-addW, fr.Min.Y, fr.Max.X, fr.Max.Y), &a.tray.add, "Add", false) {
		if p := strings.TrimSpace(a.tray.folder.ed.Text()); p != "" {
			a.fail(ed.AutoBuild(splitPaths(p)))
		} else {
			a.setStatus("enter a folder path first")
		}
	}
	// build progress
	if st := ed.Build(); st.Phase == editor.PhaseRunning {
		pr := row(gtx.Dp(16))
		fill(gtx, pr, colPanelAlt)
		frac := 0.0
		if st.Total > 0 {
			frac = float64(st.Done) / float64(st.Total)
		}
		fill(gtx, image.Rect(pr.Min.X, pr.Min.Y, pr.Min.X+int(float64(pr.Dx())*frac), pr.Max.Y), colAccent)
		a.label(gtx, pr, fmt.Sprintf("reading photos %d / %d", st.Done, st.Total), 11*gtx.Metric.PxPerSp, fontRegular, colText, text.Middle, 1)
		cr := row(rowH)
		if a.button(gtx, cr, &a.tray.cancel, "Cancel", false) {
			ed.CancelBuild()
		}
	} else if st.Phase == editor.PhaseFailed && st.Err != nil {
		a.label(gtx, row(rowH), "ingest: "+st.Err.Error(), 11*gtx.Metric.PxPerSp, fontRegular, colBad, text.Start, 2)
	}

	// filters
	fr = row(rowH)
	labels := [4]string{"All", "Unused", "Best", "Dupes"}
	bw := fr.Dx() / 4
	for i := 0; i < 4; i++ {
		r := image.Rect(fr.Min.X+i*bw, fr.Min.Y, fr.Min.X+(i+1)*bw-3, fr.Max.Y)
		if a.button(gtx, r, &a.tray.filters[i], labels[i], int(ed.Filter()) == i) {
			ed.SetFilter(editor.Filter(i))
			a.trayScroll = 0
		}
	}
	qr := row(rowH)
	if q, ok := a.tray.query.poll(gtx, ed.Query()); ok || a.tray.query.ed.Text() != a.tray.lastQ {
		if !ok {
			q = a.tray.query.ed.Text()
		}
		a.tray.lastQ = q
		ed.SetQuery(q)
	}
	a.drawField(gtx, qr, a.tray.query, "filter: name or date (2026-06)")

	// grid
	gridTop := y
	grid := image.Rect(rect.Min.X, gridTop, rect.Max.X, rect.Max.Y)
	assets := ed.Assets()
	cols := 2
	cell := (grid.Dx() - pad*(cols+1)) / cols
	capH := gtx.Dp(18)
	cellH := cell*3/4 + capH
	rows := (len(assets) + cols - 1) / cols
	total := rows*(cellH+pad) + pad
	maxScroll := total - grid.Dy()
	if maxScroll < 0 {
		maxScroll = 0
	}
	a.trayScroll = clampInt(a.trayScroll, 0, maxScroll)
	if len(assets) == 0 {
		a.label(gtx, grid.Inset(pad), "No photos here yet.", 12*gtx.Metric.PxPerSp, fontItalic, colMuted, text.Start, 2)
	}
	first := a.trayScroll / (cellH + pad)
	for i := first * cols; i < len(assets); i++ {
		r, c := i/cols, i%cols
		top := grid.Min.Y + pad + r*(cellH+pad) - a.trayScroll
		if top > grid.Max.Y {
			break
		}
		cr := image.Rect(grid.Min.X+pad+c*(cell+pad), top, grid.Min.X+pad+c*(cell+pad)+cell, top+cellH)
		if cr.Max.Y < grid.Min.Y {
			continue
		}
		a.drawAssetCell(gtx, cr, assets[i], cell, capH, grid)
	}
}

func splitPaths(s string) []string {
	var out []string
	for _, p := range strings.Split(s, string(rune(';'))) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) drawAssetCell(gtx layout.Context, cr image.Rectangle, as editor.Asset, cell, capH int, clipArea image.Rectangle) {
	vis := cr.Intersect(clipArea)
	if vis.Empty() {
		return
	}
	img := image.Rect(cr.Min.X, cr.Min.Y, cr.Max.X, cr.Max.Y-capH)
	fill(gtx, vis, colPanelAlt)
	if th, ok := a.Ed.Thumb(as.Ref.SHA256); ok {
		drawClipped(gtx, vis, func() { drawCover(gtx, a.imageOp("t:"+as.Ref.SHA256, th), th.Bounds().Size(), img) })
	} else if err := a.Ed.ImageError(as.Ref.SHA256); err != nil {
		a.label(gtx, img.Inset(4), "unreadable", 10*gtx.Metric.PxPerSp, fontItalic, colBad, text.Middle, 1)
	}
	if as.Used {
		fill(gtx, image.Rect(cr.Min.X+3, cr.Min.Y+3, cr.Min.X+3+gtx.Dp(8), cr.Min.Y+3+gtx.Dp(8)), colGood)
	}
	if as.Alternatives > 0 {
		b := image.Rect(cr.Max.X-gtx.Dp(34), cr.Min.Y+3, cr.Max.X-3, cr.Min.Y+3+gtx.Dp(16))
		fill(gtx, b, colAmber)
		a.label(gtx, b, fmt.Sprintf("×%d", as.Alternatives+1), 10*gtx.Metric.PxPerSp, fontBold, color.NRGBA{0, 0, 0, 255}, text.Middle, 1)
		// one-click swap: hidden duplicates become the shown shot, primaries cycle
		use := image.Rect(cr.Max.X-gtx.Dp(34), cr.Min.Y+3+gtx.Dp(18), cr.Max.X-3, cr.Min.Y+3+gtx.Dp(34))
		fill(gtx, use, colAccent)
		a.label(gtx, use, "use", 10*gtx.Metric.PxPerSp, fontBold, color.NRGBA{0, 0, 0, 255}, text.Middle, 1)
		a.addRegion(region{r: use.Intersect(vis), kind: regAssetUse, sha: as.Ref.SHA256})
	}
	if as.Best {
		a.label(gtx, image.Rect(cr.Min.X+gtx.Dp(14), cr.Min.Y+1, cr.Min.X+gtx.Dp(30), cr.Min.Y+gtx.Dp(16)), "★", 12*gtx.Metric.PxPerSp, fontBold, colAmber, text.Start, 1)
	}
	capR := image.Rect(cr.Min.X, cr.Max.Y-capH, cr.Max.X, cr.Max.Y)
	a.label(gtx, capR, fmt.Sprintf(" s%.0f  %s", as.Ref.Score, as.Name), 10*gtx.Metric.PxPerSp, fontRegular, colMuted, text.Start, 1)
	if a.pendingAsset == as.Ref.SHA256 {
		strokeRect(gtx, cr, 2, colAccent)
	}
	a.addRegion(region{r: vis, kind: regAsset, sha: as.Ref.SHA256})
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
