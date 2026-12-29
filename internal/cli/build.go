package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/ingest"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

// outputFlags are shared by the commands that write print PDFs.
type outputFlags struct {
	out, name string
	mode      string
	marks     bool
	noOI      bool
	fourEdge  bool
	bleedMM   float64
}

func (o *outputFlags) register(fs *flag.FlagSet, defName string) {
	fs.StringVar(&o.out, "out", ".", "output directory")
	fs.StringVar(&o.name, "name", defName, "base name of the output files")
	fs.StringVar(&o.mode, "mode", "combined", "photobook files: combined (one PDF, cover first) or separate (cover + single-page interior)")
	fs.BoolVar(&o.marks, "marks", false, "add crop marks (and Wire-O punch marks for calendars)")
	fs.BoolVar(&o.noOI, "no-output-intent", false, "omit the sRGB output intent (fallback for printers that reject it)")
	fs.BoolVar(&o.fourEdge, "four-edge-bleed", false, "extend artwork on the binding edge too (bleed on all four edges)")
	fs.Float64Var(&o.bleedMM, "bleed", 0, "bleed in mm (default 3; Lulu needs 3.175)")
}

func (o *outputFlags) options() (export.Options, error) {
	opt := export.Options{NoOutputIntent: o.noOI, BleedMM: o.bleedMM}
	switch o.mode {
	case "combined":
		opt.Mode = export.Combined
	case "separate":
		opt.Mode = export.Separate
	default:
		return opt, usageErr("--mode must be combined or separate")
	}
	if o.marks {
		opt.Marks = pdf.Marks{Crop: true}
	}
	if o.fourEdge {
		opt.BleedMode = pdf.FourEdge
	}
	return opt, nil
}

var reName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(s string) string {
	s = strings.Trim(reName.ReplaceAllString(s, "-"), "-.")
	if s == "" {
		return "fotopress"
	}
	return s
}

// ingestDirs scans folders and reports unreadable files on stderr.
func ingestDirs(ctx context.Context, env *Env, dirs []string) ([]*ingest.Photo, error) {
	if len(dirs) == 0 {
		return nil, usageErr("give at least one photo folder or file")
	}
	var bad int
	phs, err := ingest.Scan(ctx, dirs, ingest.Options{Recursive: true, OnError: func(p string, err error) {
		bad++
		fmt.Fprintf(env.Stderr, "warning: skipped %s: %v\n", p, err)
	}})
	if err != nil {
		return nil, err
	}
	if len(phs) == 0 {
		return nil, fmt.Errorf("no usable photos found in %s", strings.Join(dirs, ", "))
	}
	fmt.Fprintf(env.Stdout, "ingested %d photos", len(phs))
	if bad > 0 {
		fmt.Fprintf(env.Stdout, " (%d skipped)", bad)
	}
	fmt.Fprintln(env.Stdout)
	return phs, nil
}

func bestPhoto(refs []project.PhotoRef) project.PhotoRef {
	var best project.PhotoRef
	found := false
	for _, r := range refs {
		if r.Hidden {
			continue
		}
		if !found || r.Score > best.Score {
			best, found = r, true
		}
	}
	return best
}

func report(env *Env, projPath string, res *export.Result) {
	fmt.Fprintf(env.Stdout, "project   %s\n", projPath)
	for _, f := range res.Files {
		fmt.Fprintf(env.Stdout, "%-9s %s  (%d pages, %.1f MB)\n          md5 %s\n          sha256 %s\n", f.Role, f.Path, f.Pages, float64(f.Bytes)/(1<<20), f.MD5, f.SHA256)
		for _, w := range f.Warnings {
			fmt.Fprintf(env.Stdout, "          warning: %s\n", w)
		}
	}
	printPreflight(env, res.Preflight)
}

func printPreflight(env *Env, r project.Report) {
	fmt.Fprintf(env.Stdout, "preflight %d errors, %d warnings\n", r.Errors, r.Warnings)
	shown := 0
	for _, i := range r.Issues {
		if shown == 12 {
			fmt.Fprintf(env.Stdout, "  ... %d more\n", len(r.Issues)-shown)
			break
		}
		where := "project"
		if i.Page >= 0 {
			where = fmt.Sprintf("page %d", i.Page+1)
		}
		fmt.Fprintf(env.Stdout, "  %-7s %s: %s (%s)\n", i.Severity, where, i.Message, i.Code)
		shown++
	}
}

func cmdAutoBook(ctx context.Context, args []string, env *Env) error {
	fs := newFlags("auto-book", env)
	var o outputFlags
	o.register(fs, "")
	format := fs.String("format", "a4-landscape", "page format: "+formatList())
	binding := fs.String("binding", "softcover", "softcover, hardcover or layflat")
	gsm := fs.Int("paper-gsm", 170, "interior paper weight (for the spine estimate)")
	title := fs.String("title", "", "book title (default: name of the first folder)")
	perPage := fs.Int("per-page", 3, "preferred photos per page (1-6)")
	gap := fs.Duration("event-gap", layout.DefaultEventGap, "pause that starts a new event")
	minPages := fs.Int("min-pages", 0, "pad with blank pages up to this count")
	captions := fs.Bool("captions", true, "date caption at the start of each event")
	fullBleed := fs.Bool("full-bleed", true, "let single well-fitting photos fill the page")
	lang := fs.String("lang", "de", "caption language: de or en")
	dirs, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	size, ok := project.Formats[*format]
	if !ok {
		return usageErr("unknown --format %q (have %s)", *format, formatList())
	}
	bind := project.Binding(*binding)
	if bind != project.Softcover && bind != project.Hardcover && bind != project.Layflat {
		return usageErr("--binding must be softcover, hardcover or layflat")
	}
	opt, err := o.options()
	if err != nil {
		return err
	}
	phs, err := ingestDirs(ctx, env, dirs)
	if err != nil {
		return err
	}
	if *title == "" {
		*title = filepath.Base(filepath.Clean(dirs[0]))
	}
	if o.name == "" {
		o.name = safeName(*title)
	}
	p, err := project.New(project.Photobook, *title, *format)
	if err != nil {
		return err
	}
	p.Binding, p.PaperGSM = bind, *gsm
	p.AddPhotos(phs)
	bursts := ingest.ClusterBursts(phs)
	p.MarkBursts(bursts)
	pages, err := layout.AutoBook(p.Photos, layout.BookOptions{Size: size, Binding: bind, EventGap: *gap, TargetPerPage: *perPage,
		MinPages: *minPages, FullBleed: *fullBleed, Captions: *captions, Lang: *lang})
	if err != nil {
		return err
	}
	p.Pages = pages
	p.Cover = &project.Cover{Title: *title, SpineText: *title, Photo: bestPhoto(p.Photos).SHA256}
	hidden := 0
	for _, r := range p.Photos {
		if r.Hidden {
			hidden++
		}
	}
	fmt.Fprintf(env.Stdout, "layout    %d pages from %d photos (%d near-duplicates hidden)\n", len(pages), len(p.Photos)-hidden, hidden)

	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	projPath := filepath.Join(o.out, o.name+".fpress.json")
	if err := project.Save(projPath, p); err != nil {
		return err
	}
	res, err := export.Export(p, o.out, o.name, opt)
	if err != nil {
		return err
	}
	report(env, projPath, res)
	fmt.Fprintf(env.Stdout, "spine     %.2f mm (estimated; `fotopress order` uses the provider's exact figure)\n", res.SpineMM)
	return nil
}

func formatList() string {
	var k []string
	for name := range project.Formats {
		k = append(k, name)
	}
	sortStrings(k)
	return strings.Join(k, ", ")
}

func cmdAutoCalendar(ctx context.Context, args []string, env *Env) error {
	fs := newFlags("auto-calendar", env)
	var o outputFlags
	o.register(fs, "")
	format := fs.String("format", "a4-portrait", "page format: "+formatList())
	year := fs.Int("year", time.Now().Year()+1, "first year")
	month := fs.Int("month", 1, "first month (1-12) for rolling calendars")
	region := fs.String("region", "DE", "holiday region: DE or a Bundesland such as DE-BW")
	weekStart := fs.String("week-start", "mon", "mon or sun")
	kw := fs.Bool("kw", true, "show ISO week numbers")
	perMonth := fs.Int("per-month", 1, "photos per month (1 hero, 2-4 collage)")
	cover := fs.Bool("cover", true, "add a cover page")
	title := fs.String("title", "", "cover title")
	lang := fs.String("lang", "de", "de or en")
	punch := fs.Float64("punch", 15, "Wire-O punch zone in mm kept free of text (0 = none)")
	ics := fs.String("ics", "", "iCalendar file with personal dates")
	var events stringList
	fs.Var(&events, "event", "personal date MM-DD=Label (yearly) or YYYY-MM-DD=Label; repeatable")
	dirs, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	size, ok := project.Formats[*format]
	if !ok {
		return usageErr("unknown --format %q (have %s)", *format, formatList())
	}
	if *month < 1 || *month > 12 {
		return usageErr("--month must be 1-12")
	}
	ws := time.Monday
	switch *weekStart {
	case "mon":
	case "sun":
		ws = time.Sunday
	default:
		return usageErr("--week-start must be mon or sun")
	}
	if _, err := calendar.NormalizeRegion(*region); err != nil {
		return usageErr("%v", err)
	}
	opt, err := o.options()
	if err != nil {
		return err
	}
	evs, err := parseEvents(events, *ics)
	if err != nil {
		return err
	}
	phs, err := ingestDirs(ctx, env, dirs)
	if err != nil {
		return err
	}
	if o.name == "" {
		o.name = fmt.Sprintf("calendar-%d", *year)
	}
	p, err := project.New(project.Calendar, fmt.Sprintf("Kalender %d", *year), *format)
	if err != nil {
		return err
	}
	p.AddPhotos(phs)
	p.MarkBursts(ingest.ClusterBursts(phs))
	p.Calendar = &project.CalendarSettings{StartYear: *year, StartMonth: *month, WeekStart: int(ws), ISOWeeks: *kw,
		Region: *region, Events: evs, PunchMM: *punch}
	pages, err := layout.AutoCalendar(p.Photos, layout.CalendarOptions{Size: size, Settings: *p.Calendar, Cover: *cover,
		PhotosPerMonth: *perMonth, Lang: *lang, Title: *title})
	if err != nil {
		return err
	}
	p.Pages = pages
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	projPath := filepath.Join(o.out, o.name+".fpress.json")
	if err := project.Save(projPath, p); err != nil {
		return err
	}
	if o.marks && *punch > 0 {
		opt.Marks.PunchYMM = *punch
	}
	res, err := export.Export(p, o.out, o.name, opt)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "layout    %d sheets, region %s, week starts %s\n", len(pages), *region, strings.ToLower(ws.String()[:3]))
	report(env, projPath, res)
	return nil
}

var reEvent = regexp.MustCompile(`^(?:(\d{4})-)?(\d{2})-(\d{2})=(.+)$`)

func parseEvents(specs []string, icsPath string) ([]calendar.Event, error) {
	var out []calendar.Event
	if icsPath != "" {
		f, err := os.Open(icsPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		evs, err := calendar.ParseICS(f)
		if err != nil {
			return nil, err
		}
		out = append(out, evs...)
	}
	for _, s := range specs {
		m := reEvent.FindStringSubmatch(s)
		if m == nil {
			return nil, usageErr("--event %q: want MM-DD=Label or YYYY-MM-DD=Label", s)
		}
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		y, _ := strconv.Atoi(m[1])
		if mo < 1 || mo > 12 || d < 1 || d > 31 {
			return nil, usageErr("--event %q: invalid date", s)
		}
		out = append(out, calendar.Event{Month: time.Month(mo), Day: d, Year: y, Label: m[4]})
	}
	return out, nil
}
