package calendar

import (
	"strings"
	"testing"
	"time"
)

func d(y int, m time.Month, day int) time.Time { return date(y, m, day) }

func TestEaster(t *testing.T) {
	want := map[int]time.Time{
		2024: d(2024, 3, 31), 2025: d(2025, 4, 20), 2026: d(2026, 4, 5),
		2027: d(2027, 3, 28), 2028: d(2028, 4, 16),
	}
	for y, w := range want {
		if got := Easter(y); !got.Equal(w) {
			t.Errorf("Easter(%d)=%v want %v", y, got, w)
		}
	}
}

func find(hs []Holiday, name string) (Holiday, bool) {
	for _, h := range hs {
		if h.Name == name {
			return h, true
		}
	}
	return Holiday{}, false
}

func TestMovableHolidays2026to2028(t *testing.T) {
	type row struct {
		year                                     int
		karfreitag, ostermontag, himmel, pfingst time.Time
		fronleichnam, buss                       time.Time
	}
	rows := []row{
		{2026, d(2026, 4, 3), d(2026, 4, 6), d(2026, 5, 14), d(2026, 5, 25), d(2026, 6, 4), d(2026, 11, 18)},
		{2027, d(2027, 3, 26), d(2027, 3, 29), d(2027, 5, 6), d(2027, 5, 17), d(2027, 5, 27), d(2027, 11, 17)},
		{2028, d(2028, 4, 14), d(2028, 4, 17), d(2028, 5, 25), d(2028, 6, 5), d(2028, 6, 15), d(2028, 11, 22)},
	}
	for _, r := range rows {
		hs, err := HolidaysDE(r.year, "DE-SN") // SN has Buß- und Bettag
		if err != nil {
			t.Fatal(err)
		}
		check := func(name string, want time.Time) {
			h, ok := find(hs, name)
			if !ok {
				t.Errorf("%d: %s missing", r.year, name)
				return
			}
			if !h.Date.Equal(want) {
				t.Errorf("%d: %s=%v want %v", r.year, name, h.Date, want)
			}
		}
		check("Karfreitag", r.karfreitag)
		check("Ostermontag", r.ostermontag)
		check("Christi Himmelfahrt", r.himmel)
		check("Pfingstmontag", r.pfingst)
		check("Buß- und Bettag", r.buss)
		hs, _ = HolidaysDE(r.year, "BW")
		h, ok := find(hs, "Fronleichnam")
		if !ok || !h.Date.Equal(r.fronleichnam) {
			t.Errorf("%d: Fronleichnam %v ok=%v want %v", r.year, h.Date, ok, r.fronleichnam)
		}
	}
}

func TestRegionalRules(t *testing.T) {
	nat, _ := HolidaysDE(2027, "")
	if len(nat) != 9 {
		t.Errorf("nationwide count=%d want 9", len(nat))
	}
	for _, h := range nat {
		if !h.Nationwide() {
			t.Errorf("%s not nationwide", h.Name)
		}
	}
	cases := []struct {
		region, name string
		want         bool
	}{
		{"BW", "Heilige Drei Könige", true},
		{"BE", "Heilige Drei Könige", false},
		{"BE", "Internationaler Frauentag", true},
		{"MV", "Internationaler Frauentag", true},
		{"BY", "Allerheiligen", true},
		{"NI", "Allerheiligen", false},
		{"NI", "Reformationstag", true},
		{"BY", "Reformationstag", false},
		{"TH", "Weltkindertag", true},
		{"BB", "Ostersonntag", true},
		{"HH", "Fronleichnam", false},
		{"de-by", "Mariä Himmelfahrt", true},
	}
	for _, c := range cases {
		hs, err := HolidaysDE(2027, c.region)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := find(hs, c.name); ok != c.want {
			t.Errorf("%s/%s got %v want %v", c.region, c.name, ok, c.want)
		}
	}
	// historic gates
	if hs, _ := HolidaysDE(2018, "BE"); func() bool { _, ok := find(hs, "Internationaler Frauentag"); return ok }() {
		t.Error("Frauentag BE must not exist in 2018")
	}
	if hs, _ := HolidaysDE(2022, "MV"); func() bool { _, ok := find(hs, "Internationaler Frauentag"); return ok }() {
		t.Error("Frauentag MV must not exist in 2022")
	}
	if _, err := HolidaysDE(2027, "XX"); err == nil {
		t.Error("expected error for unknown region")
	}
}

func TestHolidaysSorted(t *testing.T) {
	hs, _ := HolidaysDE(2026, "BY")
	for i := 1; i < len(hs); i++ {
		if hs[i].Date.Before(hs[i-1].Date) {
			t.Fatal("not sorted")
		}
	}
}

func TestMonthGridMondayISO(t *testing.T) {
	hs, _ := HolidaysDE(2027, "BW")
	opt := DefaultOptions()
	opt.Holidays = hs
	opt.Events = []Event{{Month: time.January, Day: 15, Label: "Geburtstag", Color: "#f80"}}
	g := MonthGrid(2027, time.January, opt)
	if len(g) != 5 {
		t.Fatalf("weeks=%d want 5", len(g))
	}
	if g[0].ISOWeek != 53 || g[0].ISOYear != 2026 {
		t.Errorf("first row ISO=%d/%d want 53/2026", g[0].ISOYear, g[0].ISOWeek)
	}
	if g[1].ISOWeek != 1 {
		t.Errorf("second row ISO week=%d want 1", g[1].ISOWeek)
	}
	// Jan 1 2027 is Friday => index 4 in Monday-first row.
	c := g[0].Days[4]
	if !c.InMonth || c.Date.Day() != 1 || !c.IsHoliday {
		t.Errorf("Jan 1 cell wrong: %+v", c)
	}
	if g[0].Days[0].InMonth {
		t.Error("Dec 28 should be outside month")
	}
	if !g[0].Days[5].Weekend || !g[0].Days[6].Weekend {
		t.Error("weekend flags wrong")
	}
	// Jan 6 (Heilige Drei Könige, BW)
	if !g[1].Days[2].IsHoliday {
		t.Error("Jan 6 should be holiday in BW")
	}
	// Event on Jan 15 (Friday).
	if len(g[2].Days[4].Events) != 1 {
		t.Error("event missing on Jan 15")
	}
}

func TestMonthGridSundayStart(t *testing.T) {
	opt := Options{WeekStart: time.Sunday}
	g := MonthGrid(2027, time.February, opt) // Feb 1 2027 is Monday
	if g[0].Days[0].Date.Weekday() != time.Sunday || g[0].Days[0].InMonth {
		t.Errorf("first cell should be out-of-month Sunday: %+v", g[0].Days[0])
	}
	if g[0].Days[1].Date.Day() != 1 {
		t.Error("Feb 1 should be second cell")
	}
	// Thursday of first row is Feb 4 => ISO week 5.
	if g[0].ISOWeek != 5 {
		t.Errorf("iso=%d want 5", g[0].ISOWeek)
	}
	h := WeekdayHeaders(time.Sunday)
	if h[0] != time.Sunday || h[6] != time.Saturday {
		t.Errorf("headers=%v", h)
	}
}

func TestEveryMonthCoversAllDays(t *testing.T) {
	for _, ws := range []time.Weekday{time.Monday, time.Sunday} {
		for y := 2026; y <= 2028; y++ {
			for m := time.January; m <= time.December; m++ {
				g := MonthGrid(y, m, Options{WeekStart: ws})
				n := 0
				for _, w := range g {
					if w.Days[0].Date.Weekday() != ws {
						t.Fatalf("row does not start on %v", ws)
					}
					for _, dd := range w.Days {
						if dd.InMonth {
							n++
						}
					}
				}
				want := d(y, m, 1).AddDate(0, 1, -1).Day()
				if n != want {
					t.Errorf("%d-%d ws=%v days=%d want %d", y, m, ws, n, want)
				}
			}
		}
	}
}

func TestYearMonthsRolling(t *testing.T) {
	ym := YearMonths(2026, time.October)
	if ym[0] != [2]int{2026, 10} || ym[3] != [2]int{2027, 1} || ym[11] != [2]int{2027, 9} {
		t.Errorf("rolling=%v", ym)
	}
}

func TestEventMatches(t *testing.T) {
	e := Event{Month: time.March, Day: 3, Year: 2027}
	if !e.Matches(d(2027, 3, 3)) || e.Matches(d(2028, 3, 3)) {
		t.Error("year-specific match wrong")
	}
	e.Year = 0
	if !e.Matches(d(2028, 3, 3)) {
		t.Error("recurring match wrong")
	}
}

func TestParseICS(t *testing.T) {
	src := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nDTSTART;VALUE=DATE:20270514\r\nSUMMARY:Anna\\, Geburtstag\r\nRRULE:FREQ=YEARLY\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nDTSTART:20271201T180000Z\r\nSUMMARY:Konzert mit\r\n  langem Titel\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nSUMMARY:no date\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	evs, err := ParseICS(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("events=%d %+v", len(evs), evs)
	}
	if evs[0].Label != "Anna, Geburtstag" || evs[0].Year != 0 || evs[0].Month != time.May || evs[0].Day != 14 {
		t.Errorf("ev0=%+v", evs[0])
	}
	if evs[1].Year != 2027 || evs[1].Day != 1 || evs[1].Label != "Konzert mit langem Titel" {
		t.Errorf("ev1=%+v", evs[1])
	}
}
