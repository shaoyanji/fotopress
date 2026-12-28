package calendar

import (
	"bufio"
	"io"
	"strings"
	"time"
)

// ParseICS reads VEVENT entries from an iCalendar stream and returns them as
// Events. Yearly recurring events (RRULE:FREQ=YEARLY) become Year==0 events.
// Only all-day or date-time DTSTART values are used; time zones are ignored.
func ParseICS(r io.Reader) ([]Event, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	var lines []string
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += l[1:] // unfold
			continue
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	var out []Event
	var in, yearly bool
	var cur Event
	var have bool
	for _, l := range lines {
		switch {
		case l == "BEGIN:VEVENT":
			in, yearly, have, cur = true, false, false, Event{}
		case l == "END:VEVENT":
			if in && have && cur.Label != "" {
				if yearly {
					cur.Year = 0
				}
				out = append(out, cur)
			}
			in = false
		case in:
			name, val, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			name = strings.ToUpper(strings.SplitN(name, ";", 2)[0])
			switch name {
			case "DTSTART":
				v := val
				if len(v) >= 8 {
					if t, err := time.Parse("20060102", v[:8]); err == nil {
						cur.Year, cur.Month, cur.Day = t.Year(), t.Month(), t.Day()
						have = true
					}
				}
			case "SUMMARY":
				cur.Label = unescapeICS(val)
			case "RRULE":
				if strings.Contains(strings.ToUpper(val), "FREQ=YEARLY") {
					yearly = true
				}
			}
		}
	}
	return out, nil
}

func unescapeICS(s string) string {
	r := strings.NewReplacer(`\,`, ",", `\;`, ";", `\n`, "\n", `\N`, "\n", `\\`, `\`)
	return r.Replace(s)
}
