//go:build gui

package ui

import (
	"fmt"
	"image"
	"strconv"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/project"
)

type inspState struct {
	scroll int
	btns   map[string]*widget.Clickable
	fields map[string]*field
}

func (a *App) initInspector() {
	a.insp.btns = map[string]*widget.Clickable{}
	a.insp.fields = map[string]*field{}
}

// clk returns the persistent Clickable for a key.
func (a *App) clk(key string) *widget.Clickable {
	c, ok := a.insp.btns[key]
	if !ok {
		c = new(widget.Clickable)
		a.insp.btns[key] = c
	}
	return c
}

// fld returns the persistent text field for a key.
func (a *App) fld(key string, single bool) *field {
	f, ok := a.insp.fields[key]
	if !ok {
		f = newField(single)
		a.insp.fields[key] = f
	}
	return f
}

func (a *App) allFields() []*field {
	out := []*field{a.tray.folder, a.tray.query}
	for _, f := range a.insp.fields {
		out = append(out, f)
	}
	return out
}

// flow is a vertical cursor inside a scrolling panel.
type flow struct {
	gtx    layout.Context
	rect   image.Rectangle
	y      int
	start  int
	gap    int
	height int
}

func (f *flow) row(h int) image.Rectangle {
	r := image.Rect(f.rect.Min.X+f.gap, f.y, f.rect.Max.X-f.gap, f.y+h)
	f.y += h + f.gap/2
	return r
}

func (f *flow) skip(h int) { f.y += h }

func split(r image.Rectangle, weights ...int) []image.Rectangle {
	total := 0
	for _, w := range weights {
		total += w
	}
	out := make([]image.Rectangle, len(weights))
	x := r.Min.X
	for i, w := range weights {
		nx := x + r.Dx()*w/total
		if i == len(weights)-1 {
			nx = r.Max.X
		}
		out[i] = image.Rect(x, r.Min.Y, nx-3, r.Max.Y)
		x = nx
	}
	return out
}

func trimNum(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func (a *App) layoutInspector(gtx layout.Context, rect image.Rectangle) {
	fill(gtx, rect, colPanel)
	a.addRegion(region{r: rect, kind: regInspector})
	defer clipTo(gtx, rect)()
	ed := a.Ed
	f := &flow{gtx: gtx, rect: rect, gap: gtx.Dp(8), start: rect.Min.Y - a.insp.scroll}
	f.y = f.start + f.gap
	rh := gtx.Dp(24)

	pg := a.inspectorPage()
	a.heading(gtx, f.row(gtx.Dp(14)), fmt.Sprintf("Page %d layout", pg+1))
	cols := split(f.row(rh), 1, 1, 1, 1, 1, 1, 2)
	for i := 0; i < 7; i++ {
		label := fmt.Sprint(i + 1)
		tpl := editor.Template(i + 1)
		if i == 6 {
			label = "Full"
		}
		if a.button(gtx, cols[i], a.clk("tpl"+label), label, false) {
			a.fail(ed.ApplyTemplate(pg, tpl))
		}
	}
	// page background + eyedropper
	row := split(f.row(rh), 2, 3, 3)
	a.text(gtx, row[0], "Background", 12, colMuted)
	bgField := a.fld("pagebg", true)
	if v, ok := bgField.poll(gtx, ed.PageBackground(pg)); ok {
		a.fail(ed.ApplyColor(pg, editor.TargetPageBackground, v))
	}
	a.drawField(gtx, row[1], bgField, "#ffffff")
	if a.button(gtx, row[2], a.clk("pick-bg"), "Eyedropper", ed.Eyedropper() && a.pickTarget == editor.TargetPageBackground) {
		a.pickTarget = editor.TargetPageBackground
		ed.SetEyedropper(!ed.Eyedropper())
	}

	if sp, si, ok := ed.Selected(); ok {
		it, _ := ed.Item(sp, si)
		f.skip(gtx.Dp(6))
		switch it.Kind {
		case project.ItemPhoto:
			a.photoInspector(gtx, f, sp, si, it)
		case project.ItemText:
			a.textInspector(gtx, f, sp, si, it)
		case project.ItemRect:
			a.rectInspector(gtx, f, sp, si, it)
		}
	}
	f.skip(gtx.Dp(8))
	if ed.Project().Type == project.Calendar {
		a.calendarInspector(gtx, f)
	} else {
		a.bookInspector(gtx, f)
	}
	content := f.y - f.start
	max := content - rect.Dy() + gtx.Dp(20)
	if max < 0 {
		max = 0
	}
	a.insp.scroll = clampInt(a.insp.scroll, 0, max)
}

// inspectorPage is the page the page-level controls act on.
func (a *App) inspectorPage() int {
	if p, _, ok := a.Ed.Selected(); ok {
		return p
	}
	sp := a.Ed.Spreads()
	if i := a.Ed.SpreadIndex(); i < len(sp) {
		return sp[i].Pages[0]
	}
	return 0
}

// numRow draws "label [field]" and commits parsed numbers.
func (a *App) numRow(gtx layout.Context, r image.Rectangle, key, label string, model float64, commit func(float64)) {
	cols := split(r, 2, 3)
	a.text(gtx, cols[0], label, 12, colMuted)
	fl := a.fld(key, true)
	if s, ok := fl.poll(gtx, trimNum(model)); ok {
		if v, ok := parseF(s); ok {
			commit(v)
		} else {
			a.setStatus("%q is not a number", s)
		}
	}
	a.drawField(gtx, cols[1], fl, "")
}

func (a *App) textRow(gtx layout.Context, r image.Rectangle, key, label, model string, commit func(string)) {
	cols := split(r, 2, 3)
	a.text(gtx, cols[0], label, 12, colMuted)
	fl := a.fld(key, true)
	if s, ok := fl.poll(gtx, model); ok {
		commit(s)
	}
	a.drawField(gtx, cols[1], fl, "")
}

func (a *App) photoInspector(gtx layout.Context, f *flow, pg, idx int, it project.Item) {
	ed := a.Ed
	rh := gtx.Dp(24)
	a.heading(gtx, f.row(gtx.Dp(14)), "Photo frame")
	if dpi, sev, ok := ed.FrameDPI(pg, idx); ok {
		col, msg := colGood, "good for print (≥ 250 DPI)"
		switch sev {
		case project.Warning:
			col, msg = colAmber, "marginal (180–249 DPI)"
		case project.Error:
			col, msg = colBad, "too low (< 180 DPI)"
		}
		r := f.row(rh)
		fill(gtx, r, col)
		a.label(gtx, r.Inset(4), fmt.Sprintf("%.0f DPI  %s", dpi, msg), 12*gtx.Metric.PxPerSp, fontBold, colorBlack, text.Start, 1)
	}
	set := func(x, y, w, h float64) { a.fail(ed.SetFrame(pg, idx, x, y, w, h)) }
	a.numRow(gtx, f.row(rh), "fx", "X mm", it.X, func(v float64) { set(v, it.Y, it.W, it.H) })
	a.numRow(gtx, f.row(rh), "fy", "Y mm", it.Y, func(v float64) { set(it.X, v, it.W, it.H) })
	a.numRow(gtx, f.row(rh), "fw", "Width mm", it.W, func(v float64) { set(it.X, it.Y, v, it.H) })
	a.numRow(gtx, f.row(rh), "fh", "Height mm", it.H, func(v float64) { set(it.X, it.Y, it.W, v) })
	op := it.Opacity
	if op == 0 {
		op = 1
	}
	a.numRow(gtx, f.row(rh), "fop", "Opacity", op, func(v float64) { a.fail(ed.SetOpacity(pg, idx, v)) })
	a.numRow(gtx, f.row(rh), "fbw", "Border mm", it.BorderMM, func(v float64) { a.fail(ed.SetBorder(pg, idx, v, "")) })
	a.borderColorRow(gtx, f.row(rh), pg, idx, it.BorderColor)
	a.numRow(gtx, f.row(rh), "fzoom", "Zoom", maxF(it.Zoom, 1), func(v float64) {
		a.fail(ed.UpdateItem(pg, idx, "Set zoom", func(x *project.Item) { x.Zoom = v }))
	})
	two := split(f.row(rh), 1, 1)
	if a.button(gtx, two[0], a.clk("cropreset"), "Reset crop", false) {
		a.fail(ed.ResetCrop(pg, idx))
	}
	if a.button(gtx, two[1], a.clk("delitem"), "Remove frame", false) {
		a.fail(ed.DeleteSelected())
	}
	a.text(gtx, f.row(gtx.Dp(16)), "Wheel: zoom · Shift+drag: pan photo", 11, colMuted)
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func (a *App) borderColorRow(gtx layout.Context, r image.Rectangle, pg, idx int, model string) {
	cols := split(r, 2, 2, 2)
	a.text(gtx, cols[0], "Border colour", 12, colMuted)
	fl := a.fld("fbc", true)
	if s, ok := fl.poll(gtx, model); ok {
		a.fail(a.Ed.SetBorder(pg, idx, a.Ed.Project().Pages[pg].Items[idx].BorderMM, normalizeHex(s)))
	}
	a.drawField(gtx, cols[1], fl, "#ffffff")
	if a.button(gtx, cols[2], a.clk("pick-border"), "Eyedropper", a.Ed.Eyedropper() && a.pickTarget == editor.TargetItemBorder) {
		a.pickTarget = editor.TargetItemBorder
		a.Ed.SetEyedropper(!a.Ed.Eyedropper())
	}
}

func normalizeHex(s string) string {
	s = strings.TrimSpace(s)
	if s != "" && !strings.HasPrefix(s, "#") {
		s = "#" + s
	}
	return s
}

func (a *App) rectInspector(gtx layout.Context, f *flow, pg, idx int, it project.Item) {
	rh := gtx.Dp(24)
	a.heading(gtx, f.row(gtx.Dp(14)), "Shape")
	cols := split(f.row(rh), 2, 2, 2)
	a.text(gtx, cols[0], "Colour", 12, colMuted)
	fl := a.fld("rectcolor", true)
	if s, ok := fl.poll(gtx, it.Color); ok {
		a.fail(a.Ed.ApplyColor(pg, editor.TargetItemColor, s))
	}
	a.drawField(gtx, cols[1], fl, "#rrggbb")
	if a.button(gtx, cols[2], a.clk("pick-rect"), "Eyedropper", a.Ed.Eyedropper() && a.pickTarget == editor.TargetItemColor) {
		a.pickTarget = editor.TargetItemColor
		a.Ed.SetEyedropper(!a.Ed.Eyedropper())
	}
	if a.button(gtx, f.row(rh), a.clk("delrect"), "Remove shape", false) {
		a.fail(a.Ed.DeleteSelected())
	}
}

func (a *App) textInspector(gtx layout.Context, f *flow, pg, idx int, it project.Item) {
	ed := a.Ed
	rh := gtx.Dp(24)
	a.heading(gtx, f.row(gtx.Dp(14)), "Text layer")
	// content: multi-line editor, committed when it loses focus
	tf := a.fld("textbody", false)
	tf.ed.SingleLine = false
	tf.ed.Submit = false
	body := f.row(gtx.Dp(72))
	if v, ok := tf.poll(gtx, it.Text); ok {
		s := editor.TextStyle{Text: v, SizePt: it.SizePt, Tracking: it.Tracking, Align: it.Align, Opacity: it.Opacity, Shadow: it.Shadow, Color: it.Color, Font: it.Font}
		a.fail(ed.SetText(pg, idx, s))
	}
	a.drawField(gtx, body, tf, "text (click outside to apply)")
	style := func() editor.TextStyle {
		return editor.TextStyle{Text: it.Text, SizePt: it.SizePt, Tracking: it.Tracking, Align: it.Align, Opacity: it.Opacity, Shadow: it.Shadow, Color: it.Color, Font: it.Font}
	}
	a.numRow(gtx, f.row(rh), "tsize", "Size pt", it.SizePt, func(v float64) { s := style(); s.SizePt = v; a.fail(ed.SetText(pg, idx, s)) })
	a.numRow(gtx, f.row(rh), "ttrack", "Tracking", it.Tracking, func(v float64) { s := style(); s.Tracking = v; a.fail(ed.SetText(pg, idx, s)) })
	op := it.Opacity
	if op == 0 {
		op = 1
	}
	a.numRow(gtx, f.row(rh), "top", "Opacity", op, func(v float64) { s := style(); s.Opacity = v; a.fail(ed.SetText(pg, idx, s)) })
	al := split(f.row(rh), 1, 1, 1)
	for i, name := range []string{"left", "center", "right"} {
		if a.button(gtx, al[i], a.clk("al"+name), strings.Title(name), it.Align == name || (name == "left" && it.Align == "")) {
			s := style()
			s.Align = name
			a.fail(ed.SetText(pg, idx, s))
		}
	}
	tg := split(f.row(rh), 1, 1)
	if a.button(gtx, tg[0], a.clk("tshadow"), "Drop shadow", it.Shadow) {
		s := style()
		s.Shadow = !it.Shadow
		a.fail(ed.SetText(pg, idx, s))
	}
	if a.button(gtx, tg[1], a.clk("tbold"), "Bold", strings.Contains(it.Font, "bold")) {
		s := style()
		bold, italic := !strings.Contains(it.Font, "bold"), strings.Contains(it.Font, "italic")
		switch {
		case bold && italic:
			s.Font = "sans-bolditalic"
		case bold:
			s.Font = "sans-bold"
		case italic:
			s.Font = "sans-italic"
		default:
			s.Font = "sans"
		}
		a.fail(ed.SetText(pg, idx, s))
	}
	cols := split(f.row(rh), 2, 2, 2)
	a.text(gtx, cols[0], "Colour", 12, colMuted)
	cf := a.fld("tcolor", true)
	if s, ok := cf.poll(gtx, it.Color); ok {
		a.fail(ed.ApplyColor(pg, editor.TargetItemColor, s))
	}
	a.drawField(gtx, cols[1], cf, "#rrggbb")
	if a.button(gtx, cols[2], a.clk("pick-text"), "Eyedropper", ed.Eyedropper() && a.pickTarget == editor.TargetItemColor) {
		a.pickTarget = editor.TargetItemColor
		ed.SetEyedropper(!ed.Eyedropper())
	}
	set := func(x, y, w, h float64) { a.fail(ed.SetFrame(pg, idx, x, y, w, h)) }
	a.numRow(gtx, f.row(rh), "tx", "X mm", it.X, func(v float64) { set(v, it.Y, it.W, it.H) })
	a.numRow(gtx, f.row(rh), "ty", "Y mm", it.Y, func(v float64) { set(it.X, v, it.W, it.H) })
	a.numRow(gtx, f.row(rh), "tw", "Width mm", it.W, func(v float64) { set(it.X, it.Y, v, it.H) })
	if a.button(gtx, f.row(rh), a.clk("deltext"), "Remove text", false) {
		a.fail(ed.DeleteSelected())
	}
}

func (a *App) bookInspector(gtx layout.Context, f *flow) {
	ed := a.Ed
	p := ed.Project()
	rh := gtx.Dp(24)
	a.heading(gtx, f.row(gtx.Dp(14)), "Book")
	b := split(f.row(rh), 1, 1, 1)
	for i, bind := range []project.Binding{project.Softcover, project.Hardcover, project.Layflat} {
		if a.button(gtx, b[i], a.clk("bind"+string(bind)), strings.Title(string(bind)), p.Binding == bind) {
			a.fail(ed.SetBinding(bind))
		}
	}
	a.numRow(gtx, f.row(rh), "gsm", "Paper g/m²", float64(p.PaperGSM), func(v float64) { a.fail(ed.SetPaperGSM(int(v))) })
	a.text(gtx, f.row(rh), fmt.Sprintf("Spine ≈ %.2f mm · %d pages", ed.Spine(), len(p.Pages)), 12, colText)
	cv := project.Cover{}
	if p.Cover != nil {
		cv = *p.Cover
	}
	apply := func(c project.Cover) { a.fail(ed.SetCover(c)) }
	a.textRow(gtx, f.row(rh), "ctitle", "Title", cv.Title, func(s string) { c := cv; c.Title = s; apply(c) })
	a.textRow(gtx, f.row(rh), "csub", "Subtitle", cv.Subtitle, func(s string) { c := cv; c.Subtitle = s; apply(c) })
	a.textRow(gtx, f.row(rh), "cspine", "Spine text", cv.SpineText, func(s string) { c := cv; c.SpineText = s; apply(c) })
	a.textRow(gtx, f.row(rh), "cback", "Back text", cv.BackText, func(s string) { c := cv; c.BackText = s; apply(c) })
	if a.button(gtx, f.row(rh), a.clk("coverphoto"), "Use selected photo as cover", false) {
		if pg, idx, ok := ed.Selected(); ok {
			if it, ok := ed.Item(pg, idx); ok && it.Kind == project.ItemPhoto {
				c := cv
				c.Photo = it.Photo
				apply(c)
				return
			}
		}
		a.setStatus("select a photo frame first")
	}
}

func (a *App) calendarInspector(gtx layout.Context, f *flow) {
	ed := a.Ed
	p := ed.Project()
	cs := project.CalendarSettings{StartYear: 2027, StartMonth: 1, WeekStart: 1}
	if p.Calendar != nil {
		cs = *p.Calendar
	}
	rh := gtx.Dp(24)
	a.heading(gtx, f.row(gtx.Dp(14)), "Calendar")
	apply := func(c project.CalendarSettings) { a.fail(ed.SetCalendar(c, true)) }
	a.numRow(gtx, f.row(rh), "cmonth", "Start month", float64(cs.StartMonth), func(v float64) { c := cs; c.StartMonth = int(v); apply(c) })
	a.numRow(gtx, f.row(rh), "cyear", "Start year", float64(cs.StartYear), func(v float64) { c := cs; c.StartYear = int(v); apply(c) })
	a.textRow(gtx, f.row(rh), "cregion", "Bundesland", cs.Region, func(s string) { c := cs; c.Region = strings.ToUpper(strings.TrimSpace(s)); apply(c) })
	a.text(gtx, f.row(gtx.Dp(14)), "e.g. DE, DE-BW, DE-BY, DE-BE, DE-NW …", 11, colMuted)
	tg := split(f.row(rh), 1, 1)
	if a.button(gtx, tg[0], a.clk("ckw"), "Week numbers", cs.ISOWeeks) {
		c := cs
		c.ISOWeeks = !cs.ISOWeeks
		apply(c)
	}
	if a.button(gtx, tg[1], a.clk("cweek"), map[bool]string{true: "Sunday first", false: "Monday first"}[cs.WeekStart == 0], false) {
		c := cs
		if cs.WeekStart == 0 {
			c.WeekStart = 1
		} else {
			c.WeekStart = 0
		}
		apply(c)
	}
	a.numRow(gtx, f.row(rh), "cpunch", "Wire-O zone mm", cs.PunchMM, func(v float64) { c := cs; c.PunchMM = v; apply(c) })

	a.heading(gtx, f.row(gtx.Dp(14)), "Personal dates")
	for i, ev := range cs.Events {
		r := split(f.row(rh), 5, 1)
		when := fmt.Sprintf("%02d-%02d", int(ev.Month), ev.Day)
		if ev.Year != 0 {
			when = fmt.Sprintf("%d-%s", ev.Year, when)
		}
		a.text(gtx, r[0], when+"  "+ev.Label, 12, colText)
		if a.button(gtx, r[1], a.clk(fmt.Sprint("evdel", i)), "×", false) {
			a.fail(ed.RemoveEvent(i))
			break
		}
	}
	ev := a.fld("evnew", true)
	er := split(f.row(rh), 4, 1)
	a.drawField(gtx, er[0], ev, "MM-DD=Label  (05-14=Anna)")
	submit := false
	if _, ok := ev.poll(gtx, ""); ok {
		submit = true
	}
	if a.button(gtx, er[1], a.clk("evadd"), "Add", false) || submit {
		if e, err := parseEventSpec(ev.ed.Text()); err != nil {
			a.fail(err)
		} else if err := ed.AddEvent(e); err != nil {
			a.fail(err)
		} else {
			ev.ed.SetText("")
		}
	}
	ics := a.fld("icspath", true)
	ir := split(f.row(rh), 4, 1)
	a.drawField(gtx, ir[0], ics, ".ics file path")
	icsSubmit := false
	if _, ok := ics.poll(gtx, ""); ok {
		icsSubmit = true
	}
	if a.button(gtx, ir[1], a.clk("icsimport"), "Import", false) || icsSubmit {
		if n, err := ed.ImportICS(strings.TrimSpace(ics.ed.Text())); err != nil {
			a.fail(err)
		} else {
			a.setStatus("imported %d dates", n)
		}
	}
}

func parseEventSpec(s string) (calendar.Event, error) {
	s = strings.TrimSpace(s)
	eq := strings.Index(s, "=")
	if eq < 0 {
		return calendar.Event{}, fmt.Errorf("write the date like 05-14=Anna")
	}
	var y, m, d int
	date, label := strings.TrimSpace(s[:eq]), strings.TrimSpace(s[eq+1:])
	if n, _ := fmt.Sscanf(date, "%d-%d-%d", &y, &m, &d); n != 3 {
		y = 0
		if n, _ := fmt.Sscanf(date, "%d-%d", &m, &d); n != 2 {
			return calendar.Event{}, fmt.Errorf("write the date like 05-14=Anna")
		}
	}
	return calendar.Event{Year: y, Month: time.Month(m), Day: d, Label: label}, nil
}
