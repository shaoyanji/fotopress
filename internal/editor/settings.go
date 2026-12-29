package editor

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/project"
)

// SetType switches between Photobook and Calendar, keeping the photos and
// re-laying out with sensible defaults for the new type.
func (e *Editor) SetType(t project.Type) error {
	if t != project.Photobook && t != project.Calendar {
		return fmt.Errorf("editor: unsupported project type %q", t)
	}
	if e.Project().Type == t {
		return nil
	}
	err := e.edit("Change project type", func(p *project.Project) error {
		p.Type = t
		p.Pages = []project.Page{}
		switch t {
		case project.Photobook:
			p.Calendar = nil
			p.Binding, p.PaperGSM = project.Softcover, 170
			p.Format = "a4-landscape"
		case project.Calendar:
			p.Binding, p.PaperGSM, p.Cover = "", 0, nil
			p.Format = "a4-portrait"
			p.Calendar = &project.CalendarSettings{StartYear: time.Now().Year() + 1, StartMonth: 1, WeekStart: int(time.Monday), ISOWeeks: true, Region: "DE", PunchMM: 15}
		}
		if len(p.Photos) > 0 {
			return layoutProject(p)
		}
		return nil
	})
	if err == nil {
		e.spread, e.sel = 0, Selection{Item: -1}
	}
	return err
}

// SetFormat changes the page format and re-lays out the pages.
func (e *Editor) SetFormat(format string) error {
	if _, ok := project.Formats[format]; !ok {
		return fmt.Errorf("editor: unknown format %q", format)
	}
	err := e.edit("Change format", func(p *project.Project) error {
		p.Format = format
		if len(p.Photos) > 0 {
			return layoutProject(p)
		}
		return nil
	})
	if err == nil {
		e.spread, e.sel = 0, Selection{Item: -1}
	}
	return err
}

// SetBinding changes the photobook binding (affects spine, gutter shading and
// preflight, not the page layout).
func (e *Editor) SetBinding(b project.Binding) error {
	if e.bookOnly() != nil {
		return errors.New("editor: bindings apply to photobooks")
	}
	if b != project.Softcover && b != project.Hardcover && b != project.Layflat {
		return fmt.Errorf("editor: unknown binding %q", b)
	}
	return e.edit("Change binding", func(p *project.Project) error { p.Binding = b; p.SpineMM = 0; return nil })
}

// SetPaperGSM sets the interior paper weight used for the spine estimate.
func (e *Editor) SetPaperGSM(gsm int) error {
	if gsm < 80 || gsm > 400 {
		return errors.New("editor: paper weight must be between 80 and 400 g/m²")
	}
	return e.edit("Change paper", func(p *project.Project) error { p.PaperGSM = gsm; return nil })
}

// SetCover edits the photobook cover text and photo.
func (e *Editor) SetCover(c project.Cover) error {
	if e.bookOnly() != nil {
		return errors.New("editor: only photobooks have a cover")
	}
	if c.Photo != "" && photoMissing(e.Project(), c.Photo) {
		return errors.New("editor: cover photo is not part of the project")
	}
	return e.edit("Edit cover", func(p *project.Project) error { cc := c; p.Cover = &cc; return nil })
}

// SetCalendar changes the calendar settings. With relayout true the sheets
// are rebuilt (replacing manual edits); otherwise only the settings change.
func (e *Editor) SetCalendar(cs project.CalendarSettings, relayout bool) error {
	if e.Project().Type != project.Calendar {
		return errors.New("editor: calendar settings apply to calendars")
	}
	if cs.StartMonth < 1 || cs.StartMonth > 12 || cs.StartYear < 1900 || cs.StartYear > 2200 {
		return errors.New("editor: invalid start month or year")
	}
	if _, err := calendar.NormalizeRegion(cs.Region); err != nil {
		return err
	}
	return e.edit("Calendar settings", func(p *project.Project) error {
		c := cs
		c.Events = append([]calendar.Event(nil), cs.Events...)
		p.Calendar = &c
		if relayout && len(p.Photos) > 0 {
			return layoutProject(p)
		}
		return nil
	})
}

// ImportICS adds personal dates from an iCalendar file and returns how many.
func (e *Editor) ImportICS(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	evs, err := calendar.ParseICS(f)
	if err != nil {
		return 0, err
	}
	cs := *e.Project().Calendar
	cs.Events = append(append([]calendar.Event(nil), cs.Events...), evs...)
	return len(evs), e.SetCalendar(cs, true)
}

// AddEvent and RemoveEvent edit the custom dates.
func (e *Editor) AddEvent(ev calendar.Event) error {
	if e.Project().Type != project.Calendar {
		return errors.New("editor: events apply to calendars")
	}
	if ev.Label == "" || ev.Month < 1 || ev.Month > 12 || ev.Day < 1 || ev.Day > 31 {
		return errors.New("editor: an event needs a label and a valid date")
	}
	cs := *e.Project().Calendar
	cs.Events = append(append([]calendar.Event(nil), cs.Events...), ev)
	return e.SetCalendar(cs, true)
}

// RemoveEvent deletes the i-th custom date.
func (e *Editor) RemoveEvent(i int) error {
	if e.Project().Type != project.Calendar || i < 0 || i >= len(e.Project().Calendar.Events) {
		return errors.New("editor: no such event")
	}
	cs := *e.Project().Calendar
	cs.Events = append(append([]calendar.Event(nil), cs.Events[:i]...), cs.Events[i+1:]...)
	return e.SetCalendar(cs, true)
}
