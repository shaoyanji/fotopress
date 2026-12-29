//go:build gui

package ui

import (
	"fmt"
	"image"
	"sort"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/project"
)

type topState struct {
	book, cal, undo, redo, auto, format, badge, printBtn, orderBtn, save widget.Clickable
	vTrim, vBleed, vGutter, vPunch, vGrid, vSnap, eyedrop, preview       widget.Clickable
	film                                                                 filmState
	formatOpen, issuesOpen                                               bool
	formatItems                                                          []widget.Clickable
	issueItems                                                           []widget.Clickable
}

func (a *App) initWidgets() {
	a.initTray()
	a.initInspector()
	a.initModals()
	keys := formatKeys()
	a.top.formatItems = make([]widget.Clickable, len(keys))
}

func formatKeys() []string {
	k := make([]string, 0, len(project.Formats))
	for name := range project.Formats {
		k = append(k, name)
	}
	sort.Strings(k)
	return k
}

func (a *App) layoutTopBar(gtx layout.Context, bar image.Rectangle) {
	ed := a.Ed
	p := ed.Project()
	fill(gtx, bar, colPanel)
	pad := gtx.Dp(8)
	h := bar.Dy() - 2*pad
	x := bar.Min.X + pad
	next := func(dp int) image.Rectangle {
		w := gtx.Dp(unitDp(dp))
		r := image.Rect(x, bar.Min.Y+pad, x+w, bar.Min.Y+pad+h)
		x += w + gtx.Dp(5)
		return r
	}
	if a.button(gtx, next(86), &a.top.book, "Photobook", p.Type == project.Photobook) {
		a.fail(ed.SetType(project.Photobook))
	}
	if a.button(gtx, next(80), &a.top.cal, "Calendar", p.Type == project.Calendar) {
		a.fail(ed.SetType(project.Calendar))
	}
	fr := next(124)
	if a.button(gtx, fr, &a.top.format, p.Format+" ▾", false) {
		a.top.formatOpen = !a.top.formatOpen
		a.top.issuesOpen = false
	}
	if a.top.formatOpen {
		a.overlays = append(a.overlays, func(gtx layout.Context) { a.formatDropdown(gtx, fr) })
	}
	x += gtx.Dp(8)
	if a.button(gtx, next(54), &a.top.undo, "Undo", false) {
		_, err := ed.Undo()
		a.fail(err)
	}
	if a.button(gtx, next(54), &a.top.redo, "Redo", false) {
		_, err := ed.Redo()
		a.fail(err)
	}
	x += gtx.Dp(8)
	if a.button(gtx, next(96), &a.top.auto, "Auto-Build", false) {
		a.autoBuild()
	}
	// preflight badge
	rep := ed.Preflight()
	br := next(170)
	col, state := colGood, "ok"
	if rep.Warnings > 0 {
		col = colAmber
	}
	if rep.Errors > 0 {
		col, state = colBad, "errors"
	}
	_ = state
	if a.badge(gtx, br, &a.top.badge, fmt.Sprintf("Preflight: %d Errors / %d Warnings", rep.Errors, rep.Warnings), col) {
		a.top.issuesOpen = !a.top.issuesOpen
		a.top.formatOpen = false
	}
	if a.top.issuesOpen {
		a.overlays = append(a.overlays, func(gtx layout.Context) { a.issuesPopup(gtx, br, rep) })
	}

	// right side, from the right edge
	rx := bar.Max.X - pad
	prev := func(dp int) image.Rectangle {
		w := gtx.Dp(unitDp(dp))
		r := image.Rect(rx-w, bar.Min.Y+pad, rx, bar.Min.Y+pad+h)
		rx -= w + gtx.Dp(5)
		return r
	}
	if a.button(gtx, prev(150), &a.top.orderBtn, "Order Cheapest API", false) {
		a.modal = modalOrder
		a.om.opened(a)
	}
	if a.button(gtx, prev(130), &a.top.printBtn, "Local Print / PDF", false) {
		a.modal = modalPrint
		a.pm.opened(a)
	}
	if a.button(gtx, prev(54), &a.top.save, "Save", false) {
		if ed.Path() == "" {
			a.setStatus("no file name: start with a project path")
		} else {
			a.fail(ed.Save(""))
			a.setStatus("saved %s", ed.Path())
		}
	}
}

func (a *App) autoBuild() {
	ed := a.Ed
	if p := strings.TrimSpace(a.tray.folder.ed.Text()); p != "" {
		a.fail(ed.AutoBuild(splitPaths(p)))
		return
	}
	if len(ed.Project().Photos) == 0 {
		a.setStatus("add a photo folder in the tray first")
		return
	}
	a.fail(ed.AutoBuild(nil))
}

func (a *App) badge(gtx layout.Context, r image.Rectangle, c *widget.Clickable, label string, col colorNRGBA) bool {
	clicked := c.Clicked(gtx)
	at(gtx, r, func(g layout.Context) layout.Dimensions {
		return c.Layout(g, func(g layout.Context) layout.Dimensions {
			fill(g, image.Rectangle{Max: g.Constraints.Max}, col)
			a.label(g, image.Rect(0, 0, g.Constraints.Max.X, g.Constraints.Max.Y).Inset(4), label, 12*g.Metric.PxPerSp, fontBold, colorBlack, text.Middle, 1)
			return layout.Dimensions{Size: g.Constraints.Max}
		})
	})
	return clicked
}

func (a *App) formatDropdown(gtx layout.Context, anchor image.Rectangle) {
	keys := formatKeys()
	rh := gtx.Dp(28)
	box := image.Rect(anchor.Min.X, anchor.Max.Y+2, anchor.Max.X+gtx.Dp(30), anchor.Max.Y+2+rh*len(keys))
	fill(gtx, box.Inset(-2), colText)
	fill(gtx, box, colPanel)
	for i, k := range keys {
		r := image.Rect(box.Min.X, box.Min.Y+i*rh, box.Max.X, box.Min.Y+(i+1)*rh)
		sz := project.Formats[k]
		if a.button(gtx, r, &a.top.formatItems[i], fmt.Sprintf("%s  %.0f×%.0f", k, sz.W, sz.H), k == a.Ed.Project().Format) {
			a.top.formatOpen = false
			a.fail(a.Ed.SetFormat(k))
		}
	}
}

func (a *App) issuesPopup(gtx layout.Context, anchor image.Rectangle, rep project.Report) {
	rh := gtx.Dp(26)
	n := len(rep.Issues)
	if n == 0 {
		n = 1
	}
	if n > 14 {
		n = 14
	}
	box := image.Rect(anchor.Min.X, anchor.Max.Y+2, anchor.Min.X+gtx.Dp(520), anchor.Max.Y+2+rh*n)
	fill(gtx, box.Inset(-2), colText)
	fill(gtx, box, colPanel)
	if len(rep.Issues) == 0 {
		a.label(gtx, box.Inset(6), "No problems found.", 12*gtx.Metric.PxPerSp, fontRegular, colGood, text.Start, 1)
		return
	}
	if len(a.top.issueItems) < n {
		a.top.issueItems = make([]widget.Clickable, n)
	}
	for i := 0; i < n; i++ {
		is := rep.Issues[i]
		r := image.Rect(box.Min.X, box.Min.Y+i*rh, box.Max.X, box.Min.Y+(i+1)*rh)
		where := "project"
		if is.Page >= 0 {
			where = fmt.Sprintf("p.%d", is.Page+1)
		}
		if a.button(gtx, r, &a.top.issueItems[i], fmt.Sprintf("%s  %s: %s", strings.ToUpper(is.Severity.String()[:1]), where, is.Message), false) && is.Page >= 0 {
			a.top.issuesOpen = false
			a.fail(a.Ed.SetSpread(a.Ed.SpreadOf(is.Page)))
			if is.Item >= 0 {
				a.fail(a.Ed.Select(is.Page, is.Item))
			}
		}
	}
}

func (a *App) layoutStatus(gtx layout.Context, r image.Rectangle) {
	fill(gtx, r, colBG)
	msg := a.status
	if time.Since(a.statusAt) > 8*time.Second {
		msg = ""
	}
	if a.Ed.Busy() || a.Ed.ThumbsPending() > 0 {
		msg = strings.TrimSpace(msg + "   ⏳ working…")
	}
	a.label(gtx, r.Inset(2), "  "+msg, 11*gtx.Metric.PxPerSp, fontRegular, colMuted, text.Start, 1)
	_ = editor.PhaseIdle
}
