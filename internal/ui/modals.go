//go:build gui

package ui

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"

	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/localprint"
	"github.com/shaoyanji/fotopress/internal/printapi"
)

type printState struct {
	paper, finish, sheet, printer string
	photoPrints, borderless       bool
	nup                           int
	duplex                        bool
	scroll                        int
	tag                           struct{}
}

type orderState struct {
	live   bool
	scroll int
	tag    struct{}
}

func (a *App) initModals() {
	a.pm = printState{paper: "10x15", finish: "glossy", sheet: "a4"}
}

func (p *printState) opened(a *App) {
	a.fld("pcopies", true).ed.SetText("1")
	p.scroll = 0
	a.Ed.RefreshPrinters()
}

func (o *orderState) opened(a *App) {
	co := a.Ed.Checkout()
	set := func(k, v string) { a.fld(k, true).ed.SetText(v) }
	set("oname", co.Ship.Name)
	set("ostreet", co.Ship.Street1)
	set("ostreet2", co.Ship.Street2)
	set("opost", co.Ship.Postcode)
	set("ocity", co.Ship.City)
	set("ostate", co.Ship.State)
	set("ocountry", co.Ship.Country)
	set("oemail", co.Ship.Email)
	set("ophone", co.Ship.Phone)
	set("oqty", fmt.Sprint(co.Qty))
	o.scroll, o.live = 0, false
}

// modalFrame draws the scrim and the dialog box, blocks input to everything
// below it, and returns the content area plus a scroll offset.
func (a *App) modalFrame(gtx layout.Context, title string, tag *struct{}, scroll *int, widthDp, heightDp int) (image.Rectangle, bool) {
	full := image.Rectangle{Max: a.size}
	fill(gtx, full, colScrim)
	st := clip.Rect(full).Push(gtx.Ops)
	event.Op(gtx.Ops, tag)
	st.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Release | pointer.Move | pointer.Drag | pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -4000, Max: 4000}})
		if !ok {
			break
		}
		if pe, ok := ev.(pointer.Event); ok && pe.Kind == pointer.Scroll {
			*scroll += int(pe.Scroll.Y)
		}
	}
	w, h := gtx.Dp(unitDp(widthDp)), gtx.Dp(unitDp(heightDp))
	if h > a.size.Y-gtx.Dp(30) {
		h = a.size.Y - gtx.Dp(30)
	}
	if w > a.size.X-gtx.Dp(30) {
		w = a.size.X - gtx.Dp(30)
	}
	box := image.Rect((a.size.X-w)/2, (a.size.Y-h)/2, (a.size.X+w)/2, (a.size.Y+h)/2)
	fill(gtx, box.Inset(-2), colAccent)
	fill(gtx, box, colPanel)
	head := image.Rect(box.Min.X, box.Min.Y, box.Max.X, box.Min.Y+gtx.Dp(40))
	fill(gtx, head, colPanelAlt)
	a.label(gtx, head.Inset(gtx.Dp(10)), title, 16*gtx.Metric.PxPerSp, fontBold, colText, text.Start, 1)
	closed := a.button(gtx, image.Rect(head.Max.X-gtx.Dp(40), head.Min.Y+gtx.Dp(6), head.Max.X-gtx.Dp(6), head.Max.Y-gtx.Dp(6)), a.clk("modal-close"), "✕", false)
	return image.Rect(box.Min.X, head.Max.Y, box.Max.X, box.Max.Y), closed
}

func (a *App) layoutPrintModal(gtx layout.Context) {
	ed := a.Ed
	pm := &a.pm
	body, closed := a.modalFrame(gtx, "Local Print / PDF", &pm.tag, &pm.scroll, 700, 640)
	if closed {
		a.modal = modalNone
		return
	}
	defer clipTo(gtx, body)()
	f := &flow{gtx: gtx, rect: body, gap: gtx.Dp(12)}
	f.start = body.Min.Y - pm.scroll
	f.y = f.start + f.gap
	rh := gtx.Dp(28)
	choose := func(keys []string, current string, label string, apply func(string)) {
		r := f.row(rh)
		cols := split(r, 2, 8)
		a.text(gtx, cols[0], label, 12, colMuted)
		parts := split(cols[1], weights(len(keys))...)
		for i, k := range keys {
			if a.button(gtx, parts[i], a.clk("pm-"+label+k), k, current == k) {
				apply(k)
			}
		}
	}
	src := []string{"project pages", "photo prints"}
	cur := src[0]
	if pm.photoPrints {
		cur = src[1]
	}
	choose(src, cur, "Print", func(k string) {
		pm.photoPrints = k == src[1]
		if !pm.photoPrints {
			pm.borderless = false
		}
	})
	choose(localprint.PaperKeys(), pm.paper, "Paper", func(k string) { pm.paper = k })
	choose([]string{"glossy", "luster", "matte", "baryta"}, pm.finish, "Finish", func(k string) { pm.finish = k })
	if pm.photoPrints {
		r := split(f.row(rh), 3, 3, 4)
		if a.button(gtx, r[0], a.clk("pm-borderless"), "Borderless (+2.5 mm)", pm.borderless) {
			pm.borderless = !pm.borderless
			if pm.borderless {
				pm.nup = 0
			}
		}
	}
	nups := []string{"off", "2", "4", "6", "8"}
	curN := "off"
	if pm.nup > 0 {
		curN = fmt.Sprint(pm.nup)
	}
	choose(nups, curN, "N-up", func(k string) {
		pm.nup = 0
		if k != "off" {
			fmt.Sscan(k, &pm.nup)
			pm.borderless = false
		}
	})
	if pm.nup > 0 {
		choose([]string{"a4", "a3", "a3+"}, pm.sheet, "Sheet", func(k string) { pm.sheet = k })
	}
	r := split(f.row(rh), 2, 2, 2, 3)
	a.text(gtx, r[0], "Copies", 12, colMuted)
	cf := a.fld("pcopies", true)
	cf.poll(gtx, cf.ed.Text())
	a.drawField(gtx, r[1], cf, "1")
	if a.button(gtx, r[2], a.clk("pm-duplex"), "Duplex", pm.duplex) {
		pm.duplex = !pm.duplex
	}

	// printers
	a.heading(gtx, f.row(gtx.Dp(14)), "CUPS printer (lpstat)")
	printers := ed.Printers()
	if len(printers) == 0 {
		a.text(gtx, f.row(gtx.Dp(18)), "No printers found. Export the PDF, or install CUPS.", 12, colMuted)
	}
	for i, p := range printers {
		label := p.Name
		if p.Default {
			label += "  (default)"
		}
		if !p.Enabled {
			label += "  (disabled)"
		}
		if a.button(gtx, f.row(rh), a.clk(fmt.Sprint("pm-printer", i)), label, pm.printer == p.Name) {
			pm.printer = p.Name
		}
	}
	if a.button(gtx, split(f.row(rh), 1, 3)[0], a.clk("pm-refresh"), "Refresh", false) {
		ed.RefreshPrinters()
	}

	req := func(dispatch, dry bool) editor.PrintRequest {
		copies := 1
		fmt.Sscan(cf.ed.Text(), &copies)
		return editor.PrintRequest{Paper: pm.paper, Finish: pm.finish, Borderless: pm.borderless, NUp: pm.nup, Sheet: pm.sheet,
			PhotoPrints: pm.photoPrints, Copies: copies, Duplex: pm.duplex, Printer: pm.printer, Name: "print", Dispatch: dispatch, DryRun: dry}
	}
	acts := split(f.row(rh+gtx.Dp(4)), 1, 1, 1)
	if a.button(gtx, acts[0], a.clk("pm-export"), "Export PDF", false) {
		a.fail(ed.LocalPrint(req(false, false)))
	}
	if a.button(gtx, acts[1], a.clk("pm-print"), "Print", false) {
		a.fail(ed.LocalPrint(req(true, false)))
	}
	if a.button(gtx, acts[2], a.clk("pm-dry"), "Show lp command", false) {
		a.fail(ed.LocalPrint(req(true, true)))
	}
	st := ed.PrintStatus()
	switch st.Phase {
	case editor.PhaseRunning:
		a.text(gtx, f.row(rh), "working…", 13, colAccent)
	case editor.PhaseDone:
		a.label(gtx, f.row(gtx.Dp(110)), fmt.Sprintf("PDF  %s\n%d sheets · md5 %s\n%s\n%s\n%s", st.File.Path, st.File.Pages, st.File.MD5, st.Note, st.Command, st.Output),
			12*gtx.Metric.PxPerSp, fontRegular, colGood, text.Start, 8)
	case editor.PhaseFailed:
		a.label(gtx, f.row(gtx.Dp(60)), fmt.Sprint(st.Err), 12*gtx.Metric.PxPerSp, fontRegular, colBad, text.Start, 4)
	}
	pm.scroll = clampInt(pm.scroll, 0, maxInt(0, f.y-f.start-body.Dy()+gtx.Dp(20)))
}

func weights(n int) []int {
	w := make([]int, n)
	for i := range w {
		w[i] = 1
	}
	return w
}

func (a *App) layoutOrderModal(gtx layout.Context) {
	ed := a.Ed
	om := &a.om
	body, closed := a.modalFrame(gtx, "Order Cheapest API", &om.tag, &om.scroll, 860, 760)
	if closed {
		a.modal = modalNone
		return
	}
	defer clipTo(gtx, body)()
	co := ed.Checkout()
	f := &flow{gtx: gtx, rect: body, gap: gtx.Dp(12)}
	f.start = body.Min.Y - om.scroll
	f.y = f.start + f.gap
	rh := gtx.Dp(26)

	// mode
	m := split(f.row(rh), 3, 3, 4)
	if a.button(gtx, m[0], a.clk("om-sandbox"), "Sandbox / Draft", !om.live) {
		om.live = false
		ed.ResetCheckout()
	}
	if a.button(gtx, m[1], a.clk("om-live"), "LIVE (paid)", om.live) {
		om.live = true
		ed.ResetCheckout()
	}
	if om.live {
		a.text(gtx, m[2], "real order: preflight must have 0 errors", 12, colBad)
	} else {
		a.text(gtx, m[2], "nothing is produced or charged", 12, colGood)
	}

	// recipient
	a.heading(gtx, f.row(gtx.Dp(14)), "Ship to")
	pair := func(k1, l1, k2, l2 string) {
		r := split(f.row(rh), 1, 1)
		for i, kl := range [][2]string{{k1, l1}, {k2, l2}} {
			c := split(r[i], 2, 4)
			a.text(gtx, c[0], kl[1], 12, colMuted)
			fl := a.fld(kl[0], true)
			fl.poll(gtx, fl.ed.Text())
			a.drawField(gtx, c[1], fl, "")
		}
	}
	pair("oname", "Name", "oemail", "E-mail")
	pair("ostreet", "Street", "ostreet2", "Line 2")
	pair("opost", "Postcode", "ocity", "City")
	pair("ostate", "State", "ocountry", "Country")
	pair("ophone", "Phone", "oqty", "Copies")
	form := func() printapi.Address {
		g := func(k string) string { return strings.TrimSpace(a.fld(k, true).ed.Text()) }
		return printapi.Address{Name: g("oname"), Street1: g("ostreet"), Street2: g("ostreet2"), Postcode: g("opost"), City: g("ocity"),
			State: g("ostate"), Country: strings.ToUpper(g("ocountry")), Email: g("oemail"), Phone: g("ophone")}
	}
	apply := func() {
		ed.SetShipTo(form())
		q := 1
		fmt.Sscan(a.fld("oqty", true).ed.Text(), &q)
		ed.SetQuantity(q)
	}

	// provider choice
	provs := []string{"auto"}
	for _, q := range co.Comparison.Ranked {
		provs = append(provs, q.Provider)
	}
	pr := split(f.row(rh), weights(len(provs)+1)...)
	a.text(gtx, pr[0], "Provider", 12, colMuted)
	for i, p := range provs {
		label := p
		if p == "auto" {
			label = "cheapest"
		}
		if a.button(gtx, pr[i+1], a.clk("om-prov"+p), label, co.Provider == p) {
			ed.SetProvider(p)
		}
	}

	acts := split(f.row(rh+gtx.Dp(4)), 1, 1, 1)
	busy := co.Phase == editor.CheckoutQuoting || co.Phase == editor.CheckoutPlanning || co.Phase == editor.CheckoutSubmitting
	if a.button(gtx, acts[0], a.clk("om-quote"), "1  Get quotes", co.Phase == editor.CheckoutQuoted) && !busy {
		apply()
		a.fail(ed.StartQuote())
	}
	if a.button(gtx, acts[1], a.clk("om-plan"), "2  Prepare files", co.Phase == editor.CheckoutPlanned) && !busy {
		apply()
		a.fail(ed.StartPlan(om.live))
	}
	ok, why := ed.CanSubmit()
	if a.button(gtx, acts[2], a.clk("om-submit"), "3  Place order", ok) {
		a.fail(ed.Submit())
	}

	// status
	switch co.Phase {
	case editor.CheckoutQuoting:
		a.text(gtx, f.row(rh), "asking all providers…", 13, colAccent)
	case editor.CheckoutPlanning:
		a.text(gtx, f.row(rh), "exporting print files…", 13, colAccent)
	case editor.CheckoutSubmitting:
		a.text(gtx, f.row(rh), "uploading and ordering…", 13, colAccent)
	case editor.CheckoutFailed:
		a.label(gtx, f.row(gtx.Dp(54)), fmt.Sprint(co.Err), 12*gtx.Metric.PxPerSp, fontRegular, colBad, text.Start, 4)
	case editor.CheckoutDone:
		kind := "ORDER PLACED"
		if co.Receipt.Draft {
			kind = "Sandbox/draft order created"
		}
		a.label(gtx, f.row(rh), fmt.Sprintf("%s: %s order %s (%s)", kind, co.Receipt.Provider, co.Receipt.ID, co.Receipt.Status), 14*gtx.Metric.PxPerSp, fontBold, colGood, text.Start, 2)
	}

	// quote table
	if len(co.Comparison.Ranked) > 0 {
		a.heading(gtx, f.row(gtx.Dp(14)), "Landed price in EUR  (print + shipping + tax)")
		cols := []int{3, 5, 2, 2, 2, 2, 1, 2}
		hdr := split(f.row(gtx.Dp(18)), cols...)
		for i, h := range []string{"Provider", "SKU", "Print", "Ship", "Tax", "Total €", "Days", ""} {
			a.text(gtx, hdr[i], h, 11, colMuted)
		}
		for _, q := range co.Comparison.Ranked {
			row := f.row(rh)
			if q.Cheapest {
				fill(gtx, row, color.NRGBA{0x2a, 0x4a, 0x35, 0xff})
			}
			c := split(row, cols...)
			days := "-"
			if q.Days > 0 {
				days = fmt.Sprint(q.Days)
			}
			badge := ""
			if q.Cheapest {
				badge = "CHEAPEST"
			}
			vals := []string{q.Provider, shorten(q.SKU, 26), q.Items.String(), q.Shipping.String(), q.Tax.String(), q.EUR.String(), days, badge}
			for i, v := range vals {
				col := colText
				if i == 7 {
					col = colGood
				}
				a.text(gtx, c[i], v, 12, col)
			}
		}
		for _, q := range co.Comparison.Ranked {
			for _, n := range q.Notes {
				a.label(gtx, f.row(gtx.Dp(30)), q.Provider+": "+n, 11*gtx.Metric.PxPerSp, fontItalic, colAmber, text.Start, 2)
			}
		}
		for name, err := range co.Comparison.Errors {
			msg := fmt.Sprint(err)
			if err == printapi.ErrUnsupported {
				msg = "not available for this product"
			}
			a.text(gtx, f.row(gtx.Dp(16)), name+": "+shorten(msg, 90), 11, colMuted)
		}
	}

	// plan summary + confirmation
	if pl := co.Plan; pl != nil && co.Phase >= editor.CheckoutPlanned {
		a.heading(gtx, f.row(gtx.Dp(14)), "Order summary")
		fill(gtx, f.row(1), colMuted)
		lines := []string{
			pl.Mode(),
			fmt.Sprintf("Provider      %s", pl.Winner.Provider),
			fmt.Sprintf("SKU           %s", pl.Winner.SKU),
			fmt.Sprintf("Landed total  %s EUR   (%s %s: print %s + shipping %s + tax %s)", pl.Winner.EUR, pl.Winner.Landed(), pl.Winner.Currency, pl.Winner.Items, pl.Winner.Shipping, pl.Winner.Tax),
			fmt.Sprintf("Ship to       %s, %s, %s %s, %s", pl.Ship.Name, pl.Ship.Street1, pl.Ship.Postcode, pl.Ship.City, strings.ToUpper(pl.Ship.Country)),
		}
		for _, fl := range pl.Export.Files {
			lines = append(lines, fmt.Sprintf("File %-9s sha256 %s", fl.Role, fl.SHA256))
		}
		lines = append(lines, "Fingerprint   "+pl.Fingerprint)
		for _, l := range lines {
			a.label(gtx, f.row(gtx.Dp(17)), l, 12*gtx.Metric.PxPerSp, fontRegular, colText, text.Start, 1)
		}
		if pl.Preflight.Errors > 0 {
			a.text(gtx, f.row(rh), fmt.Sprintf("Preflight reports %d error(s)%s", pl.Preflight.Errors, map[bool]string{true: ": a live order is refused", false: " (allowed for sandbox)"}[pl.Live]), 12, colBad)
		}
		if pl.Live {
			label := "I confirm provider, SKU, price, address and files above"
			if a.button(gtx, f.row(rh), a.clk("om-ack"), label, co.Acknowledged) {
				a.fail(ed.Acknowledge(!co.Acknowledged))
			}
		}
		if !ok && co.Phase == editor.CheckoutPlanned {
			a.text(gtx, f.row(rh), "Cannot place the order yet: "+why, 12, colAmber)
		}
	}
	om.scroll = clampInt(om.scroll, 0, maxInt(0, f.y-f.start-body.Dy()+gtx.Dp(20)))
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
