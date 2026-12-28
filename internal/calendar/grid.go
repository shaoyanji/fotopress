package calendar

import (
	"time"
)

// Event is a personal date such as a birthday. Year == 0 means it recurs
// every year. Color is a CSS-style hex string such as "#ff8800".
type Event struct {
	Month     time.Month `json:"month"`
	Day       int        `json:"day"`
	Year      int        `json:"year,omitempty"`
	Label     string     `json:"label"`
	Color     string     `json:"color,omitempty"`
	PhotoPath string     `json:"photo,omitempty"` // optional circular badge photo
}

// Matches reports whether the event falls on d.
func (e Event) Matches(d time.Time) bool {
	if e.Month != d.Month() || e.Day != d.Day() {
		return false
	}
	return e.Year == 0 || e.Year == d.Year()
}

// Day is one cell of a month grid.
type Day struct {
	Date      time.Time
	InMonth   bool
	Weekend   bool
	Holidays  []Holiday
	Events    []Event
	IsHoliday bool // any holiday (weekend or not)
}

// Week is one row of a month grid.
type Week struct {
	ISOWeek int // ISO 8601 week number of the row (taken from its Thursday)
	ISOYear int
	Days    [7]Day
}

// Options configure grid generation.
type Options struct {
	WeekStart time.Weekday // time.Monday (default for zero value is Sunday!) use DefaultOptions
	Holidays  []Holiday
	Events    []Event
}

// DefaultOptions returns Monday-start options with no holidays or events.
func DefaultOptions() Options { return Options{WeekStart: time.Monday} }

// MonthGrid builds the weeks covering the given month. The grid always
// contains full weeks, with days outside the month flagged InMonth=false.
func MonthGrid(year int, month time.Month, opt Options) []Week {
	first := date(year, month, 1)
	offset := (int(first.Weekday()) - int(opt.WeekStart) + 7) % 7
	start := first.AddDate(0, 0, -offset)
	last := first.AddDate(0, 1, -1)

	byDate := map[time.Time][]Holiday{}
	for _, h := range opt.Holidays {
		k := date(h.Date.Year(), h.Date.Month(), h.Date.Day())
		byDate[k] = append(byDate[k], h)
	}

	var weeks []Week
	for d := start; !d.After(last); d = d.AddDate(0, 0, 7) {
		var w Week
		for i := 0; i < 7; i++ {
			cur := d.AddDate(0, 0, i)
			day := Day{
				Date:     cur,
				InMonth:  cur.Month() == month,
				Weekend:  cur.Weekday() == time.Saturday || cur.Weekday() == time.Sunday,
				Holidays: byDate[cur],
			}
			day.IsHoliday = len(day.Holidays) > 0
			for _, ev := range opt.Events {
				if ev.Matches(cur) {
					day.Events = append(day.Events, ev)
				}
			}
			w.Days[i] = day
		}
		w.ISOYear, w.ISOWeek = RowISOWeek(w.Days[0].Date, opt.WeekStart)
		weeks = append(weeks, w)
	}
	return weeks
}

// RowISOWeek returns the ISO week of a row starting at rowStart. For rows
// starting on Monday this is the exact ISO week. For Sunday-start rows the
// week containing the Thursday of that row is used, which matches the
// convention printed by most Sunday-first calendars.
func RowISOWeek(rowStart time.Time, ws time.Weekday) (year, week int) {
	if ws == time.Monday {
		return rowStart.ISOWeek()
	}
	// shift to the Thursday of this row
	delta := (int(time.Thursday) - int(ws) + 7) % 7
	return rowStart.AddDate(0, 0, delta).ISOWeek()
}

// WeekdayHeaders returns the seven weekdays beginning with ws.
func WeekdayHeaders(ws time.Weekday) [7]time.Weekday {
	var out [7]time.Weekday
	for i := range out {
		out[i] = time.Weekday((int(ws) + i) % 7)
	}
	return out
}

// YearMonths returns the 12 consecutive (year, month) pairs starting at
// startYear/startMonth, supporting rolling calendars.
func YearMonths(startYear int, startMonth time.Month) [12][2]int {
	var out [12][2]int
	for i := 0; i < 12; i++ {
		d := date(startYear, startMonth, 1).AddDate(0, i, 0)
		out[i] = [2]int{d.Year(), int(d.Month())}
	}
	return out
}
