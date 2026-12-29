//go:build gui

package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/font/gofont"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/project"
)

type modalKind int

const (
	modalNone modalKind = iota
	modalPrint
	modalOrder
)

type regionKind int

const (
	regCanvas regionKind = iota
	regAsset
	regAssetUse // "use this shot" button on a duplicate
	regFilm
	regTray
	regFilmStrip
	regInspector
)

type region struct {
	r    image.Rectangle
	kind regionKind
	sha  string
	idx  int
}

// PointerKind abstracts Gio pointer events so input handling is testable.
type PointerKind int

const (
	PtrDown PointerKind = iota
	PtrUp
	PtrMove
	PtrDrag
	PtrScroll
)

// Pointer is a window-space pointer event in pixels.
type Pointer struct {
	Kind   PointerKind
	Pos    image.Point
	Scroll float32 // vertical scroll in pixels, positive = down
	Shift  bool
	Ctrl   bool
	Alt    bool
}

type action int

const (
	actNone action = iota
	actAsset
	actCanvas
	actFilm
)

// App is the whole GUI. Create it with New and call Layout every frame.
type App struct {
	Ed *editor.Editor
	Th *material.Theme

	imgOps  map[string]paint.ImageOp
	hits    []region
	prev    []region
	size    image.Point
	rootTag struct{}
	cv      canvasGeom

	act          action
	dragSHA      string
	dragPos      image.Point
	dragStart    image.Point
	dragMoved    bool
	pendingAsset string
	dragPage     int
	dragOriginMM float64
	filmFrom     int
	pickTarget   editor.ColorTarget

	trayScroll, filmScroll int
	modal                  modalKind
	status                 string
	statusAt               time.Time

	overlays []func(gtx layout.Context)

	top  topState
	tray trayState
	insp inspState
	pm   printState
	om   orderState
}

// New creates the GUI around an editor.
func New(ed *editor.Editor) *App {
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	th.Palette.Bg = colPanel
	th.Palette.Fg = colText
	th.Palette.ContrastBg = colAccent
	a := &App{Ed: ed, Th: th, imgOps: map[string]paint.ImageOp{}, pickTarget: editor.TargetPageBackground}
	a.initWidgets()
	return a
}

func (a *App) setStatus(format string, args ...any) {
	a.status, a.statusAt = fmt.Sprintf(format, args...), time.Now()
}

func (a *App) fail(err error) {
	if err != nil {
		a.setStatus("%v", err)
	}
}

// Layout draws one frame.
func (a *App) Layout(gtx layout.Context) layout.Dimensions {
	a.Ed.Pump()
	a.size = gtx.Constraints.Max
	a.prev, a.hits = a.hits, a.prev[:0]
	a.overlays = a.overlays[:0]

	// Root input area (lowest layer): everything not captured by a widget
	// drawn later ends up here and is dispatched through the hit map.
	area := clip.Rect(image.Rectangle{Max: a.size}).Push(gtx.Ops)
	event.Op(gtx.Ops, &a.rootTag)
	area.Pop()
	a.processEvents(gtx)

	if a.Ed.Preview().Active {
		a.layoutPreview(gtx)
		return layout.Dimensions{Size: a.size}
	}

	fill(gtx, image.Rectangle{Max: a.size}, colBG)
	d := a.dims(gtx)
	a.layoutTopBar(gtx, d.top)
	a.layoutTray(gtx, d.tray)
	a.layoutCanvas(gtx, d.canvas)
	a.layoutInspector(gtx, d.insp)
	a.layoutFilmstrip(gtx, d.film)
	a.layoutStatus(gtx, d.status)
	for _, o := range a.overlays {
		o(gtx)
	}
	switch a.modal {
	case modalPrint:
		a.layoutPrintModal(gtx)
	case modalOrder:
		a.layoutOrderModal(gtx)
	}
	return layout.Dimensions{Size: a.size}
}

type dimsSet struct{ top, tray, canvas, insp, film, status image.Rectangle }

func (a *App) dims(gtx layout.Context) dimsSet {
	W, H := a.size.X, a.size.Y
	barH, trayW, inspW, filmH, statH := gtx.Dp(48), gtx.Dp(260), gtx.Dp(310), gtx.Dp(132), gtx.Dp(22)
	return dimsSet{
		top:    image.Rect(0, 0, W, barH),
		tray:   image.Rect(0, barH, trayW, H-filmH-statH),
		canvas: image.Rect(trayW, barH, W-inspW, H-filmH-statH),
		insp:   image.Rect(W-inspW, barH, W, H-filmH-statH),
		film:   image.Rect(0, H-filmH-statH, W, H-statH),
		status: image.Rect(0, H-statH, W, H),
	}
}

func (a *App) addRegion(r region) { a.hits = append(a.hits, r) }

func (a *App) regionAt(p image.Point, kinds ...regionKind) (region, bool) {
	for i := len(a.prev) - 1; i >= 0; i-- {
		r := a.prev[i]
		if !p.In(r.r) {
			continue
		}
		if len(kinds) == 0 {
			return r, true
		}
		for _, k := range kinds {
			if r.kind == k {
				return r, true
			}
		}
	}
	return region{}, false
}

// ---- Gio events -> Pointer / keys ----

func (a *App) processEvents(gtx layout.Context) {
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  &a.rootTag,
			Kinds:   pointer.Press | pointer.Release | pointer.Move | pointer.Drag | pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -4000, Max: 4000},
		})
		if !ok {
			break
		}
		pe, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		p := Pointer{Pos: image.Pt(int(pe.Position.X), int(pe.Position.Y)),
			Shift: pe.Modifiers.Contain(key.ModShift), Ctrl: pe.Modifiers.Contain(key.ModCtrl) || pe.Modifiers.Contain(key.ModCommand), Alt: pe.Modifiers.Contain(key.ModAlt)}
		switch pe.Kind {
		case pointer.Press:
			if pe.Buttons != pointer.ButtonPrimary {
				continue
			}
			p.Kind = PtrDown
		case pointer.Release, pointer.Cancel:
			p.Kind = PtrUp
		case pointer.Move:
			p.Kind = PtrMove
		case pointer.Drag:
			p.Kind = PtrDrag
		case pointer.Scroll:
			p.Kind, p.Scroll = PtrScroll, pe.Scroll.Y
		default:
			continue
		}
		a.HandlePointer(p)
	}
	a.processKeys(gtx)
}

func (a *App) textFocused(gtx layout.Context) bool {
	for _, f := range a.allFields() {
		if gtx.Focused(&f.ed) {
			return true
		}
	}
	return false
}

func (a *App) processKeys(gtx layout.Context) {
	filters := []event.Filter{
		key.Filter{Name: "Z", Required: key.ModShortcut, Optional: key.ModShift},
		key.Filter{Name: "Y", Required: key.ModShortcut},
		key.Filter{Name: "S", Required: key.ModShortcut},
		key.Filter{Name: "I"}, key.Filter{Name: key.NameSpace}, key.Filter{Name: key.NameF11},
		key.Filter{Name: key.NameLeftArrow}, key.Filter{Name: key.NameRightArrow},
		key.Filter{Name: key.NameDeleteForward}, key.Filter{Name: key.NameDeleteBackward}, key.Filter{Name: key.NameEscape},
	}
	typing := a.textFocused(gtx)
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return
		}
		ke, ok := ev.(key.Event)
		if !ok || ke.State != key.Press {
			continue
		}
		a.HandleKey(string(ke.Name), ke.Modifiers.Contain(key.ModShortcut), ke.Modifiers.Contain(key.ModShift), typing)
	}
}

// HandleKey executes a keyboard shortcut. typing is true while a text field
// has the focus, which disables the plain-key shortcuts.
func (a *App) HandleKey(name string, shortcut, shift, typing bool) {
	ed := a.Ed
	switch {
	case shortcut && name == "Z" && shift, shortcut && name == "Y":
		_, err := ed.Redo()
		a.fail(err)
	case shortcut && name == "Z":
		_, err := ed.Undo()
		a.fail(err)
	case shortcut && name == "S":
		a.fail(ed.Save(""))
		a.setStatus("saved %s", ed.Path())
	case typing:
		return
	case name == string(key.NameF11) || (name == string(key.NameSpace) && !a.modalOpen()):
		ed.TogglePreview()
	case name == string(key.NameEscape):
		switch {
		case ed.Preview().Active:
			ed.TogglePreview()
		case a.modal != modalNone:
			a.modal = modalNone
		case ed.Eyedropper():
			ed.SetEyedropper(false)
		default:
			ed.Select(0, -1)
		}
	case name == "I" && !a.modalOpen():
		ed.SetEyedropper(!ed.Eyedropper())
	case name == string(key.NameLeftArrow), name == string(key.NameRightArrow):
		d := 1
		if name == string(key.NameLeftArrow) {
			d = -1
		}
		if ed.Preview().Active {
			ed.PreviewStep(d)
		} else if !a.modalOpen() {
			if err := ed.SetSpread(ed.SpreadIndex() + d); err == nil {
				ed.Select(0, -1)
			}
		}
	case name == string(key.NameDeleteForward) || name == string(key.NameDeleteBackward):
		if !a.modalOpen() {
			if _, _, ok := ed.Selected(); ok {
				a.fail(ed.DeleteSelected())
			}
		}
	}
}

func (a *App) modalOpen() bool { return a.modal != modalNone }

// ---- pointer interactions ----

const dragSlop = 4

// HandlePointer runs one pointer event through the interaction state machine.
func (a *App) HandlePointer(p Pointer) {
	ed := a.Ed
	if ed.Preview().Active {
		if p.Kind == PtrDown {
			third := a.size.X / 3
			switch {
			case p.Pos.X < third:
				ed.PreviewStep(-1)
			case p.Pos.X > 2*third:
				ed.PreviewStep(1)
			default:
				ed.TogglePreview()
			}
		}
		return
	}
	if a.modalOpen() {
		return
	}
	switch p.Kind {
	case PtrDown:
		a.pointerDown(p)
	case PtrMove, PtrDrag:
		a.pointerDrag(p)
	case PtrUp:
		a.pointerUp(p)
	case PtrScroll:
		a.pointerScroll(p)
	}
}

func (a *App) canvasPoint(p image.Point) (page int, x, y float64, ok bool) {
	gx, gy := a.cv.toMM(p)
	return a.Ed.ToPage(a.cv.spread, gx, gy)
}

func (a *App) pointerDown(p Pointer) {
	ed := a.Ed
	r, ok := a.regionAt(p.Pos, regAssetUse, regAsset, regCanvas, regFilm)
	if !ok {
		return
	}
	switch r.kind {
	case regAssetUse:
		a.fail(ed.SwapDuplicate(r.sha))
	case regAsset:
		a.act, a.dragSHA, a.dragStart, a.dragPos, a.dragMoved = actAsset, r.sha, p.Pos, p.Pos, false
	case regFilm:
		a.act, a.filmFrom, a.dragStart, a.dragMoved = actFilm, r.idx, p.Pos, false
		if err := ed.SetSpread(r.idx); err == nil {
			ed.Select(0, -1)
		}
	case regCanvas:
		a.canvasDown(p)
	}
}

func (a *App) canvasDown(p Pointer) {
	ed := a.Ed
	page, x, y, ok := a.canvasPoint(p.Pos)
	if !ok {
		ed.Select(0, -1)
		return
	}
	if ed.Eyedropper() {
		s, err := ed.PickColor(page, x, y, a.pickTarget)
		if err != nil {
			a.fail(err)
		} else {
			a.setStatus("picked %s from the %s", s.Hex, s.Source)
		}
		return
	}
	// A tray photo waiting to be placed.
	if a.pendingAsset != "" {
		if err := ed.DropAsset(a.pendingAsset, page, x, y); err != nil {
			a.fail(err)
		} else {
			a.pendingAsset = ""
		}
		return
	}
	tol := 8 / a.cv.scale // 8 px in mm
	if sp, si, ok := ed.Selected(); ok && sp == page {
		if h, ok := ed.HandleAt(page, si, x, y, tol); ok {
			if err := ed.BeginResize(page, si, h, x, y); err == nil {
				a.act, a.dragPage, a.dragOriginMM = actCanvas, page, a.originOf(page)
				return
			}
		}
	}
	hit := ed.Hit(page, x, y)
	if hit < 0 {
		ed.Select(page, -1)
		return
	}
	ed.Select(page, hit)
	it, _ := ed.Item(page, hit)
	var err error
	if it.Kind == project.ItemPhoto && (p.Shift || p.Alt) {
		err = ed.BeginPan(page, hit, x, y)
	} else {
		err = ed.BeginMove(page, hit, x, y)
	}
	if err == nil {
		a.act, a.dragPage, a.dragOriginMM, a.dragStart, a.dragMoved = actCanvas, page, a.originOf(page), p.Pos, false
	}
}

func (a *App) originOf(page int) float64 {
	for _, o := range a.Ed.SpreadLayout(a.cv.spread) {
		if o.Page == page {
			return o.X
		}
	}
	return 0
}

func (a *App) pointerDrag(p Pointer) {
	switch a.act {
	case actAsset:
		a.dragPos = p.Pos
		if abs(p.Pos.X-a.dragStart.X)+abs(p.Pos.Y-a.dragStart.Y) > dragSlop {
			a.dragMoved = true
		}
	case actFilm:
		if abs(p.Pos.X-a.dragStart.X) > dragSlop {
			a.dragMoved = true
		}
	case actCanvas:
		gx, gy := a.cv.toMM(p.Pos)
		a.dragMoved = a.dragMoved || abs(p.Pos.X-a.dragStart.X)+abs(p.Pos.Y-a.dragStart.Y) > 2
		a.Ed.UpdateDrag(gx-a.dragOriginMM, gy, !p.Alt)
	}
}

func (a *App) pointerUp(p Pointer) {
	ed := a.Ed
	defer func() { a.act = actNone }()
	switch a.act {
	case actAsset:
		if !a.dragMoved {
			if a.pendingAsset == a.dragSHA {
				a.pendingAsset = ""
			} else {
				a.pendingAsset = a.dragSHA
				a.setStatus("click a photo frame to place it (Esc to cancel)")
			}
			return
		}
		if r, ok := a.regionAt(p.Pos, regCanvas); ok && r.kind == regCanvas {
			if page, x, y, ok := a.canvasPoint(p.Pos); ok {
				a.fail(ed.DropAsset(a.dragSHA, page, x, y))
			}
		}
	case actFilm:
		if a.dragMoved {
			if r, ok := a.regionAt(p.Pos, regFilm); ok && r.idx != a.filmFrom {
				a.fail(ed.MoveSpread(a.filmFrom, r.idx))
			}
		}
	case actCanvas:
		mode, dragging := ed.Dragging()
		if !dragging {
			return
		}
		if mode == editor.DragMove {
			if dpage, dx, dy, ok := a.canvasPoint(p.Pos); ok {
				_, sitem, _ := ed.Selected()
				skip := -1
				if dpage == a.dragPage {
					skip = sitem
				}
				if it, ok := ed.Item(a.dragPage, sitem); ok && it.Kind == project.ItemPhoto && ed.HitPhoto(dpage, dx, dy, skip) >= 0 {
					ed.EndDrag(false) // swapping instead of moving
					a.fail(ed.DropSwap(a.dragPage, sitem, dpage, dx, dy))
					return
				}
			}
		}
		a.fail(ed.EndDrag(true))
	}
}

func (a *App) pointerScroll(p Pointer) {
	ed := a.Ed
	r, ok := a.regionAt(p.Pos, regCanvas, regTray, regFilmStrip, regInspector)
	if !ok {
		return
	}
	switch r.kind {
	case regTray:
		a.trayScroll += int(p.Scroll)
	case regFilmStrip:
		a.filmScroll += int(p.Scroll)
	case regInspector:
		a.insp.scroll += int(p.Scroll)
	case regCanvas:
		page, x, y, ok := a.canvasPoint(p.Pos)
		if !ok {
			return
		}
		item := ed.Hit(page, x, y)
		if it, ok := ed.Item(page, item); ok && it.Kind == project.ItemPhoto {
			f := math.Pow(1.0015, -float64(p.Scroll))
			a.fail(ed.ZoomAt(page, item, x, y, f))
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// ---- small shared widgets ----

type field struct {
	ed      widget.Editor
	focused bool
}

func newField(single bool) *field {
	f := &field{}
	f.ed.SingleLine = single
	f.ed.Submit = single
	return f
}

// poll reports a committed edit: Enter pressed, or focus left with changes.
func (f *field) poll(gtx layout.Context, model string) (string, bool) {
	committed := false
	for {
		ev, ok := f.ed.Update(gtx)
		if !ok {
			break
		}
		if _, is := ev.(widget.SubmitEvent); is {
			committed = true
		}
	}
	has := gtx.Focused(&f.ed)
	if f.focused && !has && f.ed.Text() != model {
		committed = true
	}
	f.focused = has
	if committed {
		return f.ed.Text(), true
	}
	if !has && f.ed.Text() != model {
		f.ed.SetText(model)
	}
	return "", false
}

func parseF(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(s, ",", ".")), 64)
	return v, err == nil
}

func (a *App) drawField(gtx layout.Context, r image.Rectangle, f *field, hint string) {
	fill(gtx, r, colPanelAlt)
	strokeRect(gtx, r, 1, colMuted)
	in := r.Inset(gtx.Dp(4))
	at(gtx, in, func(g layout.Context) layout.Dimensions {
		e := material.Editor(a.Th, &f.ed, hint)
		e.Color, e.HintColor = colText, colMuted
		e.TextSize = a.Th.TextSize * 0.85
		return e.Layout(g)
	})
}

func (a *App) button(gtx layout.Context, r image.Rectangle, c *widget.Clickable, label string, on bool) bool {
	clicked := c.Clicked(gtx)
	at(gtx, r, func(g layout.Context) layout.Dimensions {
		b := material.Button(a.Th, c, label)
		b.TextSize = a.Th.TextSize * 0.8
		b.Inset = layout.UniformInset(0)
		b.CornerRadius = 3
		b.Background = colPanelAlt
		if on {
			b.Background = colAccent
		}
		return b.Layout(g)
	})
	return clicked
}

func (a *App) text(gtx layout.Context, r image.Rectangle, s string, size float32, col color.NRGBA) {
	a.label(gtx, r, s, size*gtx.Metric.PxPerSp, fontRegular, col, text.Start, 1)
}

func (a *App) heading(gtx layout.Context, r image.Rectangle, s string) {
	a.label(gtx, r, strings.ToUpper(s), 11*gtx.Metric.PxPerSp, fontBold, colMuted, text.Start, 1)
}
