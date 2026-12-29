package layout

import (
	"errors"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

// CalendarOptions configure AutoCalendar.
type CalendarOptions struct {
	Size           project.Size // trim size, portrait or landscape
	Bleed          float64
	Settings       project.CalendarSettings
	Lang           string // "de" (default) or "en"
	Cover          bool   // add a cover page before the 12 month pages
	PhotosPerMonth int    // 1 (hero) to 4 (collage), default 1
	Title          string // cover title; default "Kalender <year>"
}

var weekdayDE = [...]string{"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"}
var weekdayEN = [...]string{"Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"}

// WeekdayShort returns the two-letter weekday label.
func WeekdayShort(d time.Weekday, lang string) string {
	if lang == "en" {
		return weekdayEN[d]
	}
	return weekdayDE[d]
}

// Calendar colours.
const (
	colText    = "#222222"
	colMuted   = "#b5b5b5"
	colRed     = "#c0392b"
	colGrid    = "#d0d0d0"
	colWeekend = "#8a8a8a"
)

// AssignMonths picks photos for each of the 12 calendar sheets (in calendar
// order starting at startMonth). If the photos span about a year, photos are
// matched to their month of the year; otherwise the best photos are spread
// evenly in chronological order. Photos are reused when there are too few.
func AssignMonths(photos []project.PhotoRef, months [12][2]int, per int) [12][]project.PhotoRef {
	var out [12][]project.PhotoRef
	vis := Visible(photos)
	if len(vis) == 0 {
		return out
	}
	if per < 1 {
		per = 1
	}
	best := func(ps []project.PhotoRef) []project.PhotoRef {
		c := append([]project.PhotoRef(nil), ps...)
		sort.SliceStable(c, func(i, j int) bool { return c[i].Score > c[j].Score })
		return c
	}
	used := map[string]bool{}
	span := vis[len(vis)-1].Taken.Sub(vis[0].Taken)
	if span >= 300*24*time.Hour {
		byMonth := map[time.Month][]project.PhotoRef{}
		for _, p := range vis {
			byMonth[p.Taken.Month()] = append(byMonth[p.Taken.Month()], p)
		}
		for i, ym := range months {
			for _, p := range best(byMonth[time.Month(ym[1])]) {
				if len(out[i]) < per {
					out[i] = append(out[i], p)
					used[p.SHA256] = true
				}
			}
		}
	} else {
		// 12 contiguous chronological buckets.
		for i := 0; i < 12; i++ {
			lo, hi := i*len(vis)/12, (i+1)*len(vis)/12
			for _, p := range best(vis[lo:hi]) {
				if len(out[i]) < per {
					out[i] = append(out[i], p)
					used[p.SHA256] = true
				}
			}
		}
	}
	// Fill gaps with the best unused photos, then reuse photos round-robin.
	var spare []project.PhotoRef
	for _, p := range best(vis) {
		if !used[p.SHA256] {
			spare = append(spare, p)
		}
	}
	all := best(vis)
	next := 0
	for i := range out {
		for len(out[i]) < per {
			if len(spare) > 0 {
				out[i] = append(out[i], spare[0])
				spare = spare[1:]
				continue
			}
			added := false
			for try := 0; try < len(all) && !added; try++ {
				cand := all[next%len(all)]
				next++
				dup := false
				for _, q := range out[i] {
					dup = dup || q.SHA256 == cand.SHA256
				}
				if !dup {
					out[i] = append(out[i], cand)
					added = true
				}
			}
			if !added {
				break // fewer distinct photos than slots
			}
		}
	}
	return out
}

// AutoCalendar builds the month sheets (plus an optional cover first).
func AutoCalendar(photos []project.PhotoRef, o CalendarOptions) ([]project.Page, error) {
	if o.Size.W <= 0 || o.Size.H <= 0 {
		return nil, errors.New("layout: page size required")
	}
	if o.Bleed <= 0 {
		o.Bleed = project.DefaultBleedMM
	}
	if o.Lang == "" {
		o.Lang = "de"
	}
	if o.PhotosPerMonth < 1 {
		o.PhotosPerMonth = 1
	}
	if o.PhotosPerMonth > 4 {
		o.PhotosPerMonth = 4
	}
	s := o.Settings
	if s.StartYear == 0 || s.StartMonth < 1 || s.StartMonth > 12 {
		return nil, errors.New("layout: calendar start year/month required")
	}
	months := calendar.YearMonths(s.StartYear, time.Month(s.StartMonth))
	assigned := AssignMonths(photos, months, o.PhotosPerMonth)

	// Holidays for every year touched by the sheets.
	var hols []calendar.Holiday
	for y := months[0][0]; y <= months[11][0]; y++ {
		hs, err := calendar.HolidaysDE(y, s.Region)
		if err != nil {
			return nil, err
		}
		hols = append(hols, hs...)
	}
	opt := calendar.Options{WeekStart: time.Weekday(s.WeekStart), Holidays: hols, Events: s.Events}

	var pages []project.Page
	if o.Cover {
		pages = append(pages, o.coverPage(photos, months))
	}
	for i, ym := range months {
		pages = append(pages, o.monthPage(ym[0], time.Month(ym[1]), assigned[i], opt))
	}
	return pages, nil
}

func (o *CalendarOptions) coverPage(photos []project.PhotoRef, months [12][2]int) project.Page {
	b := o.Bleed
	full := Rect{-b, -b, o.Size.W + 2*b, o.Size.H + 2*b}
	var items []project.Item
	vis := Visible(photos)
	if len(vis) > 0 {
		best := vis[0]
		for _, p := range vis {
			if p.Score > best.Score {
				best = p
			}
		}
		items = append(items, photoItem(best, full))
	}
	title := o.Title
	if title == "" {
		word := "Kalender "
		if o.Lang == "en" {
			word = "Calendar "
		}
		title = word + yearStr(months[0][0])
		if months[11][0] != months[0][0] {
			title += "/" + yearStr(months[11][0])
		}
	}
	u := o.Size.W / 210
	items = append(items,
		project.Item{Kind: project.ItemRect, X: 0, Y: o.Size.H - 40*u, W: o.Size.W, H: 40 * u, Color: "#000000", Opacity: 0.35},
		project.Item{Kind: project.ItemText, Text: title, Font: "sans-bold", SizePt: 34 * u, Align: "center",
			X: 10 * u, Y: o.Size.H - 30*u, W: o.Size.W - 20*u, H: 16 * u, Color: "#ffffff", Shadow: true})
	return project.Page{Items: items}
}

func yearStr(y int) string {
	return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006")
}

// mmWidth measures text in millimetres.
func mmWidth(font, text string, sizePt float64) float64 {
	return pdf.StdFace(font).Width(text, sizePt, 0) / pdf.MMToPt
}

// fit truncates text with an ellipsis (or "..") so it fits width mm.
func fit(font, text string, sizePt, width float64) string {
	if mmWidth(font, text, sizePt) <= width {
		return text
	}
	face := pdf.StdFace(font)
	ell := "…"
	if _, ok := face.GlyphID('…'); !ok {
		ell = ".."
	}
	r := []rune(text)
	for len(r) > 0 {
		r = r[:len(r)-1]
		if c := string(r) + ell; mmWidth(font, c, sizePt) <= width {
			return c
		}
	}
	return ""
}

func (o *CalendarOptions) monthPage(year int, month time.Month, photos []project.PhotoRef, opt calendar.Options) project.Page {
	W, H, b := o.Size.W, o.Size.H, o.Bleed
	landscape := W > H*1.1
	u := math.Min(W, H) / 210 // typography scale: 1 for A4 portrait width
	if landscape {
		u = H / 210
	}
	var photoArea, gridArea Rect
	margin := 12 * u
	if landscape {
		pw := 0.42 * W
		photoArea = Rect{-b, -b, pw + b, H + 2*b}
		top := math.Max(16*u, o.Settings.PunchMM+2)
		gridArea = Rect{pw + margin, top, W - pw - 2*margin, H - top - margin}
	} else {
		ph := 0.54 * H
		photoArea = Rect{-b, -b, W + 2*b, ph + b}
		gridArea = Rect{margin, ph + 8*u, W - 2*margin, H - ph - 8*u - margin}
	}

	var items []project.Item
	// Photos.
	if len(photos) == 1 {
		items = append(items, photoItem(photos[0], photoArea))
	} else if len(photos) > 1 {
		pl, _ := Fit(photos, photoArea, 3)
		for _, p := range pl {
			items = append(items, photoItem(photos[p.Photo], p.Frame))
		}
	} else {
		items = append(items, project.Item{Kind: project.ItemRect, X: photoArea.X, Y: photoArea.Y, W: photoArea.W, H: photoArea.H, Color: "#e8e8e8"})
	}

	// Title row.
	titleSize := 26 * u
	titleH := 12 * u
	title := MonthName(month, o.Lang)
	items = append(items,
		project.Item{Kind: project.ItemText, Text: title, Font: "sans-bold", SizePt: titleSize, X: gridArea.X, Y: gridArea.Y, W: gridArea.W * 0.7, H: titleH, Color: colText},
		project.Item{Kind: project.ItemText, Text: yearStr(year), Font: "sans", SizePt: titleSize * 0.75, Align: "right", X: gridArea.X + gridArea.W*0.7, Y: gridArea.Y + 1.2*u, W: gridArea.W * 0.3, H: titleH, Color: colMuted})

	// Grid geometry.
	weeks := calendar.MonthGrid(year, month, opt)
	kwW := 0.0
	if o.Settings.ISOWeeks {
		kwW = 8 * u
	}
	gx := gridArea.X + kwW
	cw := (gridArea.W - kwW) / 7
	headY := gridArea.Y + titleH + 4*u
	headH := 6 * u
	rowsTop := headY + headH
	ch := (gridArea.Y + gridArea.H - rowsTop) / float64(len(weeks))
	if ch > 30*u {
		ch = 30 * u
	}

	hdr := calendar.WeekdayHeaders(opt.WeekStart)
	for i, wd := range hdr {
		col := colText
		if wd == time.Saturday || wd == time.Sunday {
			col = colWeekend
		}
		items = append(items, project.Item{Kind: project.ItemText, Text: WeekdayShort(wd, o.Lang), Font: "sans-bold", SizePt: 8.5 * u,
			Align: "center", X: gx + float64(i)*cw, Y: headY, W: cw, H: headH, Color: col})
	}
	if o.Settings.ISOWeeks {
		items = append(items, project.Item{Kind: project.ItemText, Text: "KW", Font: "sans-bold", SizePt: 7 * u, Align: "center",
			X: gridArea.X, Y: headY, W: kwW, H: headH, Color: colMuted})
	}
	// Horizontal rules.
	for r := 0; r <= len(weeks); r++ {
		y := rowsTop + float64(r)*ch
		items = append(items, project.Item{Kind: project.ItemRect, X: gridArea.X, Y: y - 0.07, W: gridArea.W, H: 0.14, Color: colGrid})
	}
	for r, wk := range weeks {
		y := rowsTop + float64(r)*ch
		if o.Settings.ISOWeeks {
			items = append(items, project.Item{Kind: project.ItemText, Text: itoa(wk.ISOWeek), Font: "sans", SizePt: 7 * u, Align: "center",
				X: gridArea.X, Y: y + 1.5*u, W: kwW, H: 4 * u, Color: colMuted})
		}
		for c, d := range wk.Days {
			x := gx + float64(c)*cw
			if len(d.Events) > 0 && d.InMonth {
				items = append(items, project.Item{Kind: project.ItemRect, X: x + 0.3, Y: y + 0.3, W: cw - 0.6, H: ch - 0.6,
					Color: orStr(d.Events[0].Color, "#f5a623"), Opacity: 0.28})
			}
			col := colText
			switch {
			case !d.InMonth:
				col = colMuted
			case d.IsHoliday:
				col = colRed
			case d.Weekend:
				col = colWeekend
			}
			font := "sans"
			if d.InMonth && d.IsHoliday {
				font = "sans-bold"
			}
			items = append(items, project.Item{Kind: project.ItemText, Text: itoa(d.Date.Day()), Font: font, SizePt: 12 * u,
				X: x + 1.5*u, Y: y + 1.2*u, W: cw - 3*u, H: 5.5 * u, Color: col})
			if !d.InMonth {
				continue
			}
			ly := y + 7.2*u
			small := 5.2 * u
			lineH := 2.4 * u
			for _, h := range d.Holidays {
				if ly+lineH > y+ch {
					break
				}
				items = append(items, project.Item{Kind: project.ItemText, Text: fit("sans", h.Name, small, cw-3*u), Font: "sans", SizePt: small,
					X: x + 1.5*u, Y: ly, W: cw - 3*u, H: lineH, Color: colRed})
				ly += lineH + 0.4*u
			}
			for _, ev := range d.Events {
				if ly+lineH > y+ch {
					break
				}
				items = append(items, project.Item{Kind: project.ItemText, Text: fit("sans", ev.Label, small, cw-3*u), Font: "sans-italic", SizePt: small,
					X: x + 1.5*u, Y: ly, W: cw - 3*u, H: lineH, Color: colText})
				ly += lineH + 0.4*u
			}
		}
	}
	return project.Page{Items: items}
}

func itoa(n int) string { return strconv.Itoa(n) }

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
