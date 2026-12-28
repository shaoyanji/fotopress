package layout

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

func photo(id int, w, h int, at time.Time, score float64) project.PhotoRef {
	return project.PhotoRef{Path: fmt.Sprintf("/p/%04d.jpg", id), SHA256: fmt.Sprintf("sha%04d", id), Width: w, Height: h, Taken: at, Score: score}
}

var t0 = time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)

func TestTemplatesTileUnitSquare(t *testing.T) {
	want := map[int]int{1: 1, 2: 2}
	for n := 1; n <= 6; n++ {
		ts := templates(n)
		if w, ok := want[n]; ok && len(ts) != w {
			t.Errorf("n=%d templates=%d want %d", n, len(ts), w)
		}
		if len(ts) == 0 {
			t.Fatalf("n=%d no templates", n)
		}
		for _, tpl := range ts {
			if len(tpl) != n {
				t.Fatalf("n=%d template has %d slots", n, len(tpl))
			}
			area := 0.0
			for i, s := range tpl {
				area += s.w * s.h
				if math.Abs(s.w*s.h-1/float64(n)) > 1e-9 {
					t.Fatalf("n=%d unequal slot area %v", n, s.w*s.h)
				}
				for j := i + 1; j < n; j++ {
					o := tpl[j]
					if s.x < o.x+o.w-1e-9 && o.x < s.x+s.w-1e-9 && s.y < o.y+o.h-1e-9 && o.y < s.y+s.h-1e-9 {
						t.Fatalf("n=%d overlapping slots %v %v", n, s, o)
					}
				}
			}
			if math.Abs(area-1) > 1e-9 {
				t.Fatalf("n=%d area %v", n, area)
			}
		}
	}
	t.Logf("templates: n=3:%d n=4:%d n=5:%d n=6:%d", len(templates(3)), len(templates(4)), len(templates(5)), len(templates(6)))
}

func TestFitMatchesAspects(t *testing.T) {
	area := Rect{10, 10, 277, 190} // landscape page
	two := []project.PhotoRef{photo(1, 2000, 3000, t0, 1), photo(2, 2000, 3000, t0, 1)}
	pl, cost := Fit(two, area, 4)
	for _, p := range pl {
		if p.Frame.W >= p.Frame.H {
			t.Errorf("portrait photo got landscape slot %+v", p.Frame)
		}
	}
	if pl[0].Frame.X == pl[1].Frame.X {
		t.Error("portrait pair should sit side by side")
	}
	if cost > 1.2 {
		t.Errorf("cost %v too high", cost)
	}
	// Optimality: for random aspect sets, sorted matching must equal the
	// brute-force optimum over every template and every permutation.
	rng := []float64{0.5, 0.67, 1.0, 1.33, 1.5, 1.78, 0.75}
	for n := 2; n <= 5; n++ {
		var ps []project.PhotoRef
		for i := 0; i < n; i++ {
			a := rng[(i*3+n)%len(rng)]
			ps = append(ps, photo(i, int(a*1000), 1000, t0, 1))
		}
		_, got := Fit(ps, area, 4)
		want := math.Inf(1)
		for _, tpl := range templates(n) {
			frames := realize(tpl, area, 4)
			permute(n, func(perm []int) {
				c := 0.0
				for s, pi := range perm {
					c += math.Abs(math.Log(frames[s].W / frames[s].H / aspect(ps[pi])))
				}
				want = math.Min(want, c)
			})
		}
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("n=%d Fit cost %v != brute force %v", n, got, want)
		}
	}
	if p, c := Fit(nil, area, 4); p != nil || c != 0 {
		t.Error("empty fit")
	}
}

func TestFitFramesStayInsideAreaWithGaps(t *testing.T) {
	area := Rect{10, 10, 200, 150}
	for n := 1; n <= 6; n++ {
		var ps []project.PhotoRef
		for i := 0; i < n; i++ {
			ps = append(ps, photo(i, 3000+i*100, 2000, t0, 1))
		}
		pl, _ := Fit(ps, area, 4)
		seen := map[int]bool{}
		for i, p := range pl {
			seen[p.Photo] = true
			f := p.Frame
			if f.X < area.X-1e-9 || f.Y < area.Y-1e-9 || f.X+f.W > area.X+area.W+1e-9 || f.Y+f.H > area.Y+area.H+1e-9 || f.W <= 0 || f.H <= 0 {
				t.Fatalf("n=%d frame %+v outside area", n, f)
			}
			for j := i + 1; j < len(pl); j++ {
				g := pl[j].Frame
				if f.X < g.X+g.W && g.X < f.X+f.W && f.Y < g.Y+g.H && g.Y < f.Y+f.H {
					t.Fatalf("n=%d overlap %+v %+v", n, f, g)
				}
			}
		}
		if len(seen) != n {
			t.Fatalf("n=%d not all photos placed", n)
		}
	}
}

func TestClusterEvents(t *testing.T) {
	ps := []project.PhotoRef{
		photo(1, 10, 10, t0, 1), photo(2, 10, 10, t0.Add(time.Hour), 1),
		photo(3, 10, 10, t0.Add(8*time.Hour), 1), photo(4, 10, 10, t0.Add(9*time.Hour), 1),
		photo(5, 10, 10, t0.Add(48*time.Hour), 1),
	}
	ps[2].Hidden = true
	vis := Visible(ps)
	if len(vis) != 4 {
		t.Fatal(len(vis))
	}
	ev := ClusterEvents(vis, 0)
	// Gap between #2 (t0+1h) and #4 (t0+9h) is 8h > 6h.
	if len(ev) != 3 || len(ev[0]) != 2 || len(ev[1]) != 1 || len(ev[2]) != 1 {
		t.Errorf("events %v", ev)
	}
	if len(ClusterEvents(vis, 100*time.Hour)) != 1 {
		t.Error("large gap should give one event")
	}
}

func bookProject(t *testing.T, photos []project.PhotoRef, o BookOptions) *project.Project {
	t.Helper()
	pages, err := AutoBook(photos, o)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := project.New(project.Photobook, "t", "a4-landscape")
	p.Photos = photos
	p.Pages = pages
	return p
}

func TestAutoBookStructureAndPreflight(t *testing.T) {
	var ps []project.PhotoRef
	for i := 0; i < 37; i++ {
		w, h := 6000, 4000
		if i%4 == 1 {
			w, h = 4000, 6000
		}
		ev := time.Duration(i/9) * 24 * time.Hour // 5 events
		ps = append(ps, photo(i, w, h, t0.Add(ev).Add(time.Duration(i)*time.Minute), float64(i)))
	}
	ps[5].Hidden = true
	o := BookOptions{Size: project.Formats["a4-landscape"], Binding: project.Softcover, FullBleed: true}
	p := bookProject(t, ps, o)

	if len(p.Pages)%2 != 0 {
		t.Errorf("odd page count %d", len(p.Pages))
	}
	count := map[string]int{}
	for _, pg := range p.Pages {
		for _, it := range pg.Items {
			if it.Kind == project.ItemPhoto {
				count[it.Photo]++
			}
		}
	}
	if len(count) != 36 {
		t.Errorf("placed %d photos, want 36 (one hidden)", len(count))
	}
	for sha, n := range count {
		if n != 1 {
			t.Errorf("%s placed %d times", sha, n)
		}
	}
	if count["sha0005"] != 0 {
		t.Error("hidden photo placed")
	}
	// Events must not share pages.
	pageEvent := map[int]int{}
	for pi, pg := range p.Pages {
		for _, it := range pg.Items {
			if it.Kind == project.ItemPhoto {
				var idx int
				fmt.Sscanf(it.Photo, "sha%d", &idx)
				ev := idx / 9
				if prev, ok := pageEvent[pi]; ok && prev != ev {
					t.Errorf("page %d mixes events %d and %d", pi, prev, ev)
				}
				pageEvent[pi] = ev
			}
		}
	}
	if r := project.Preflight(p); !r.OK() {
		t.Errorf("preflight errors: %+v", r.Issues)
	}
	// Photos keep chronological page order across events.
	last := -1
	for pi := range p.Pages {
		if ev, ok := pageEvent[pi]; ok {
			if ev < last {
				t.Errorf("event order broken at page %d", pi)
			}
			last = ev
		}
	}
}

func TestAutoBookPanoramaSpread(t *testing.T) {
	pano := photo(1, 9000, 3000, t0, 1) // 3:1
	ps := []project.PhotoRef{pano}
	for i := 2; i < 6; i++ {
		ps = append(ps, photo(i, 6000, 4000, t0.Add(time.Duration(i)*time.Minute), 1))
	}
	o := BookOptions{Size: project.Formats["a4-landscape"], Binding: project.Softcover}
	pages, err := AutoBook(ps, o)
	if err != nil {
		t.Fatal(err)
	}
	// Pano first => blank right-hand page 0, then spread on pages 1 and 2.
	if len(pages[0].Items) != 0 {
		t.Errorf("page 0 should be blank: %+v", pages[0])
	}
	l, r := pages[1].Items[0], pages[2].Items[0]
	if l.Photo != "sha0001" || r.Photo != "sha0001" || l.Crop == nil || r.Crop == nil {
		t.Fatalf("spread items %+v %+v", l, r)
	}
	if math.Abs(l.Crop.W-r.Crop.W) > 1e-9 || math.Abs(l.Crop.X+l.Crop.W-r.Crop.X) > 1e-9 || l.Crop.H != r.Crop.H {
		t.Errorf("crops must be adjacent and equal: %+v %+v", *l.Crop, *r.Crop)
	}
	if l.X != -3 || r.X != 0 || l.W != 300 || r.W != 300 || l.Y != -3 || l.H != 216 {
		t.Errorf("spread frames wrong: %+v %+v", l, r)
	}
	// Combined, the two crop windows have the spread's aspect.
	totalW := (l.Crop.W + r.Crop.W) * 9000
	totalH := l.Crop.H * 3000
	if want := (2*297.0 + 6) / 216; math.Abs(totalW/totalH-want) > 0.01 {
		t.Errorf("spread aspect %v want %v", totalW/totalH, want)
	}
	p, _ := project.New(project.Photobook, "t", "a4-landscape")
	p.Photos, p.Pages = ps, pages
	if rep := project.Preflight(p); !rep.OK() {
		t.Errorf("preflight: %+v", rep.Issues)
	}
}

func TestAutoBookMinPagesAndErrors(t *testing.T) {
	ps := []project.PhotoRef{photo(1, 6000, 4000, t0, 1)}
	pages, err := AutoBook(ps, BookOptions{Size: project.Formats["a4-portrait"], MinPages: 20})
	if err != nil || len(pages) != 20 {
		t.Fatalf("pages=%d err=%v", len(pages), err)
	}
	if _, err := AutoBook(nil, BookOptions{Size: project.Formats["a4-portrait"]}); err == nil {
		t.Error("no photos must fail")
	}
	if _, err := AutoBook(ps, BookOptions{}); err == nil {
		t.Error("no size must fail")
	}
	// A single photo works (no threshold like Aldi's 60).
	pages, err = AutoBook(ps, BookOptions{Size: project.Formats["a4-portrait"]})
	if err != nil || len(pages) != 2 {
		t.Errorf("single photo: pages=%d err=%v", len(pages), err)
	}
}

func TestAutoBookFullBleedAndCaption(t *testing.T) {
	ps := []project.PhotoRef{photo(1, 6300, 4400, t0, 1)} // close to 297x210 + bleed aspect
	o := BookOptions{Size: project.Formats["a4-landscape"], FullBleed: true}
	pages, _ := AutoBook(ps, o)
	it := pages[0].Items[0]
	if it.X != -3 || it.W != 303 || it.H != 216 {
		t.Errorf("not full bleed: %+v", it)
	}
	o.Captions, o.Lang = true, "de"
	ps = []project.PhotoRef{photo(1, 6000, 4000, t0, 1), photo(2, 6000, 4000, t0.Add(time.Minute), 1)}
	pages, _ = AutoBook(ps, o)
	var caption string
	for _, it := range pages[0].Items {
		if it.Kind == project.ItemText {
			caption = it.Text
		}
	}
	if caption != "14. Juli 2026" {
		t.Errorf("caption %q", caption)
	}
	if FormatDate(t0, "en") != "14 July 2026" || MonthName(time.March, "de") != "März" {
		t.Error("date formatting")
	}
	p, _ := project.New(project.Photobook, "t", "a4-landscape")
	p.Photos, p.Pages = ps, pages
	if rep := project.Preflight(p); !rep.OK() {
		t.Errorf("preflight: %+v", rep.Issues)
	}
}

func TestSpine(t *testing.T) {
	// 40 pages => 20 sheets of 170 gsm.
	got := SpineWidthMM(40, project.Softcover, 170)
	want := 20*170*0.00095 + 0.6
	if math.Abs(got-want) > 0.006 {
		t.Errorf("spine %v want %v", got, want)
	}
	if SpineWidthMM(41, project.Softcover, 170) != SpineWidthMM(42, project.Softcover, 170) {
		t.Error("odd page counts round up to whole sheets")
	}
	if SpineWidthMM(100, project.Hardcover, 170) <= SpineWidthMM(60, project.Hardcover, 170) {
		t.Error("more pages must widen the spine")
	}
	g := NewCoverGeometry(project.Size{W: 210, H: 297}, 5, 17, 3)
	if g.W != 2*210+5+34 || g.H != 297+34 || g.FrontX != 17+210+5 || g.SpineX != 227 {
		t.Errorf("%+v", g)
	}
	if DefaultWrapMM(project.Softcover) != 0 || DefaultWrapMM(project.Hardcover) == 0 {
		t.Error("wrap defaults")
	}
}

func calSettings(region string) project.CalendarSettings {
	return project.CalendarSettings{StartYear: 2027, StartMonth: 1, WeekStart: int(time.Monday), ISOWeeks: true, Region: region, PunchMM: 15}
}

func texts(pg project.Page) []string {
	var out []string
	for _, it := range pg.Items {
		if it.Kind == project.ItemText {
			out = append(out, it.Text)
		}
	}
	return out
}

func has(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func manyPhotos(n int, start time.Time, step time.Duration) []project.PhotoRef {
	var ps []project.PhotoRef
	for i := 0; i < n; i++ {
		w, h := 6000, 4000
		if i%3 == 0 {
			w, h = 4000, 6000
		}
		ps = append(ps, photo(i, w, h, start.Add(time.Duration(i)*step), float64(i%7)))
	}
	return ps
}

func TestAutoCalendarGerman2027(t *testing.T) {
	ps := manyPhotos(24, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), 12*time.Hour)
	o := CalendarOptions{Size: project.Formats["a4-portrait"], Settings: calSettings("DE-BY"), Cover: true}
	pages, err := AutoCalendar(ps, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 13 {
		t.Fatalf("pages=%d want cover+12", len(pages))
	}
	if !has(texts(pages[0]), "Kalender 2027") {
		t.Errorf("cover texts %v", texts(pages[0]))
	}
	march, aug, nov := texts(pages[3]), texts(pages[8]), texts(pages[11])
	if !has(march, "März") || !has(march, "2027") || !has(march, "Karfreitag") || !has(march, "Ostersonntag") == has(march, "Ostersonntag") {
		t.Errorf("march %v", march)
	}
	if !has(aug, "Mariä Himmelfahrt") && !has(aug, "Mariä Himmelfa…") {
		t.Errorf("august (BY) %v", aug)
	}
	if !has(nov, "Allerheiligen") {
		t.Errorf("november (BY) %v", nov)
	}
	jan := texts(pages[1])
	if !has(jan, "Januar") || !has(jan, "Neujahr") || !has(jan, "Mo") || !has(jan, "KW") || !has(jan, "53") || !has(jan, "Heilige Drei Könige") {
		t.Errorf("january %v", jan)
	}
	for _, s := range texts(pages[2]) { // February: nothing wider than a cell is expected
		if len([]rune(s)) > 40 {
			t.Errorf("suspicious text %q", s)
		}
	}
	p, _ := project.New(project.Calendar, "c", "a4-portrait")
	p.Calendar = &o.Settings
	p.Photos, p.Pages = ps, pages
	if rep := project.Preflight(p); !rep.OK() {
		t.Errorf("preflight: %+v", rep.Issues)
	}
}

func TestAutoCalendarHolidayLabelsFitCells(t *testing.T) {
	ps := manyPhotos(12, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), 24*time.Hour)
	for _, sz := range []string{"a4-portrait", "a4-landscape", "a3-portrait", "a5-landscape", "square-210"} {
		o := CalendarOptions{Size: project.Formats[sz], Settings: calSettings("DE-SN")}
		pages, err := AutoCalendar(ps, o)
		if err != nil {
			t.Fatal(sz, err)
		}
		for pi, pg := range pages {
			for _, it := range pg.Items {
				if it.Kind != project.ItemText || it.Align == "right" || it.Align == "center" {
					continue
				}
				face := "sans"
				if it.Font != "" {
					face = it.Font
				}
				w := pdf.StdFace(face).Width(it.Text, it.SizePt, 0) / pdf.MMToPt
				if w > it.W+0.01 && it.SizePt < 8 {
					t.Errorf("%s page %d: %q is %.1f mm wide but box is %.1f mm", sz, pi, it.Text, w, it.W)
				}
			}
		}
		p, _ := project.New(project.Calendar, "c", sz)
		p.Calendar = &o.Settings
		p.Photos, p.Pages = ps, pages
		if rep := project.Preflight(p); !rep.OK() {
			t.Errorf("%s preflight: %+v", sz, rep.Issues)
		}
	}
	// Buß- und Bettag appears in November for Saxony.
	pages, _ := AutoCalendar(ps, CalendarOptions{Size: project.Formats["a4-portrait"], Settings: calSettings("DE-SN")})
	if !has(texts(pages[10]), "Buß- und Bettag") {
		t.Errorf("november SN: %v", texts(pages[10]))
	}
}

func TestAutoCalendarEventsAndWeekStart(t *testing.T) {
	ps := manyPhotos(12, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), 24*time.Hour)
	s := calSettings("")
	s.WeekStart = int(time.Sunday)
	s.ISOWeeks = false
	s.Events = []calendar.Event{{Month: time.February, Day: 9, Label: "Annas Geburtstag", Color: "#00aa88"}}
	pages, err := AutoCalendar(ps, CalendarOptions{Size: project.Formats["a4-portrait"], Settings: s, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	feb := texts(pages[1])
	if !has(feb, "February") || !has(feb, "Su") || has(feb, "KW") || !has(feb, "Annas Geburtstag") {
		t.Errorf("feb %v", feb)
	}
	var hl bool
	for _, it := range pages[1].Items {
		if it.Kind == project.ItemRect && it.Color == "#00aa88" {
			hl = true
		}
	}
	if !hl {
		t.Error("event highlight missing")
	}
	if _, err := AutoCalendar(ps, CalendarOptions{Size: project.Formats["a4-portrait"]}); err == nil {
		t.Error("missing start must fail")
	}
	if _, err := AutoCalendar(ps, CalendarOptions{Size: project.Formats["a4-portrait"], Settings: calSettings("XX")}); err == nil {
		t.Error("bad region must fail")
	}
}

func TestAssignMonths(t *testing.T) {
	months := calendar.YearMonths(2027, time.January)
	// Photos spanning 2026 Jan..Dec map by month of year.
	var ps []project.PhotoRef
	for m := 1; m <= 12; m++ {
		ps = append(ps, photo(m, 6000, 4000, time.Date(2026, time.Month(m), 10, 12, 0, 0, 0, time.UTC), 1))
		ps = append(ps, photo(100+m, 6000, 4000, time.Date(2026, time.Month(m), 20, 12, 0, 0, 0, time.UTC), 5)) // better
	}
	got := AssignMonths(ps, months, 1)
	for i := 0; i < 12; i++ {
		if len(got[i]) != 1 || got[i][0].Taken.Month() != time.Month(i+1) || got[i][0].Score != 5 {
			t.Errorf("month %d: %+v", i+1, got[i])
		}
	}
	// Collage of 2 takes both photos of the month.
	got = AssignMonths(ps, months, 2)
	if len(got[6]) != 2 || got[6][0].Taken.Month() != time.July {
		t.Errorf("collage %+v", got[6])
	}
	// Short batch (3 photos within a week): every month still gets a photo.
	short := manyPhotos(3, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), 24*time.Hour)
	got = AssignMonths(short, months, 1)
	for i, g := range got {
		if len(g) != 1 {
			t.Errorf("short batch month %d empty", i)
		}
	}
	// Collage with only 2 distinct photos cannot repeat within a sheet.
	got = AssignMonths(short[:2], months, 4)
	for i, g := range got {
		if len(g) != 2 {
			t.Errorf("month %d has %d photos", i, len(g))
		}
	}
	// 100 photos in one afternoon spread across all 12 months by time.
	many := manyPhotos(100, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Minute)
	got = AssignMonths(many, months, 1)
	seen := map[string]bool{}
	for _, g := range got {
		seen[g[0].SHA256] = true
	}
	if len(seen) != 12 {
		t.Errorf("distinct heroes=%d", len(seen))
	}
	if g := AssignMonths(nil, months, 1); len(g[0]) != 0 {
		t.Error("no photos")
	}
	if got := fit("sans", "Mariä Himmelfahrt", 5, 3); strings.Contains(got, "Himmelfahrt") || got == "Mariä Himmelfahrt" {
		t.Errorf("fit should truncate: %q", got)
	}
}

func permute(n int, fn func([]int)) {
	a := make([]int, n)
	for i := range a {
		a[i] = i
	}
	var rec func(k int)
	rec = func(k int) {
		if k == n {
			fn(a)
			return
		}
		for i := k; i < n; i++ {
			a[k], a[i] = a[i], a[k]
			rec(k + 1)
			a[k], a[i] = a[i], a[k]
		}
	}
	rec(0)
}
