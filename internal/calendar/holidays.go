// Package calendar generates calendar grids, German public holidays and
// personal events for photo calendars. It is pure Go and has no I/O except
// ICS parsing from an io.Reader.
package calendar

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Holiday is a public holiday on a given date.
type Holiday struct {
	Date    time.Time `json:"date"`
	Name    string    `json:"name"`
	Regions []string  `json:"regions,omitempty"` // empty means nationwide
}

// Nationwide reports whether the holiday applies in all of Germany.
func (h Holiday) Nationwide() bool { return len(h.Regions) == 0 }

// DEStates lists the 16 German Bundesland codes.
var DEStates = []string{"BB", "BE", "BW", "BY", "HB", "HE", "HH", "MV", "NI", "NW", "RP", "SH", "SL", "SN", "ST", "TH"}

// Easter returns Easter Sunday (Gregorian, anonymous algorithm) at 00:00 UTC.
func Easter(year int) time.Time {
	a := year % 19
	b := year / 100
	c := year % 100
	d := b / 4
	e := b % 4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i := c / 4
	k := c % 4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return date(year, time.Month(month), day)
}

func date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// BussUndBettag returns the Wednesday before 23 November.
func BussUndBettag(year int) time.Time {
	d := date(year, time.November, 22)
	for d.Weekday() != time.Wednesday {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// NormalizeRegion accepts "", "DE", "BW" or "DE-BW" (case-insensitive) and
// returns "" for nationwide only or the two-letter Bundesland code.
func NormalizeRegion(region string) (string, error) {
	r := strings.ToUpper(strings.TrimSpace(region))
	r = strings.TrimPrefix(r, "DE-")
	if r == "" || r == "DE" {
		return "", nil
	}
	for _, s := range DEStates {
		if s == r {
			return r, nil
		}
	}
	return "", fmt.Errorf("calendar: unknown German region %q", region)
}

func list(codes ...string) []string { return codes }

// HolidaysDE returns the German public holidays of a year sorted by date.
// With region "" or "DE" only nationwide holidays are returned; with a
// Bundesland ("BW" or "DE-BW") the nationwide holidays plus that state's
// holidays are returned. Regional holidays that only apply in parts of a state
// (e.g. Mariä Himmelfahrt in Bayern) are included for the whole state.
func HolidaysDE(year int, region string) ([]Holiday, error) {
	st, err := NormalizeRegion(region)
	if err != nil {
		return nil, err
	}
	e := Easter(year)
	all := []Holiday{
		{date(year, time.January, 1), "Neujahr", nil},
		{e.AddDate(0, 0, -2), "Karfreitag", nil},
		{e.AddDate(0, 0, 1), "Ostermontag", nil},
		{date(year, time.May, 1), "Tag der Arbeit", nil},
		{e.AddDate(0, 0, 39), "Christi Himmelfahrt", nil},
		{e.AddDate(0, 0, 50), "Pfingstmontag", nil},
		{date(year, time.October, 3), "Tag der Deutschen Einheit", nil},
		{date(year, time.December, 25), "1. Weihnachtstag", nil},
		{date(year, time.December, 26), "2. Weihnachtstag", nil},

		{date(year, time.January, 6), "Heilige Drei Könige", list("BW", "BY", "ST")},
		{date(year, time.March, 8), "Internationaler Frauentag", list("BE", "MV")},
		{e, "Ostersonntag", list("BB")},
		{e.AddDate(0, 0, 49), "Pfingstsonntag", list("BB")},
		{e.AddDate(0, 0, 60), "Fronleichnam", list("BW", "BY", "HE", "NW", "RP", "SL")},
		{date(year, time.August, 15), "Mariä Himmelfahrt", list("BY", "SL")},
		{date(year, time.September, 20), "Weltkindertag", list("TH")},
		{date(year, time.October, 31), "Reformationstag", list("BB", "HB", "HH", "MV", "NI", "SN", "ST", "SH", "TH")},
		{date(year, time.November, 1), "Allerheiligen", list("BW", "BY", "NW", "RP", "SL")},
		{BussUndBettag(year), "Buß- und Bettag", list("SN")},
	}
	// Frauentag in MV only since 2023, in BE since 2019; Weltkindertag TH since 2019;
	// Reformationstag in HB/HH/NI/SH since 2018.
	var out []Holiday
	for _, h := range all {
		if h.Name == "Internationaler Frauentag" {
			h.Regions = nil
			if year >= 2019 {
				h.Regions = append(h.Regions, "BE")
			}
			if year >= 2023 {
				h.Regions = append(h.Regions, "MV")
			}
			if len(h.Regions) == 0 {
				continue
			}
		}
		if h.Name == "Weltkindertag" && year < 2019 {
			continue
		}
		if h.Name == "Reformationstag" && year < 2018 {
			h.Regions = list("BB", "MV", "SN", "ST", "TH")
		}
		if h.Nationwide() || (st != "" && contains(h.Regions, st)) {
			out = append(out, h)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	return out, nil
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
