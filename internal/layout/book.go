package layout

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/shaoyanji/fotopress/internal/project"
)

// BookOptions configure AutoBook.
type BookOptions struct {
	Size    project.Size // trim size of one page
	Bleed   float64      // default project.DefaultBleedMM
	Binding project.Binding

	EventGap      time.Duration // default 6h
	TargetPerPage int           // preferred photos per page, default 3
	MaxPerPage    int           // 1..6, default 6
	Margin        float64       // outer page margin, default 10 mm
	Gutter        float64       // extra inner margin next to the binding, default 5 mm (0 for layflat)
	Gap           float64       // space between photos, default 4 mm
	PanoAspect    float64       // aspect ratio from which a photo gets a spread, default 2.2
	MinPages      int           // pad with blank pages up to this count
	FullBleed     bool          // single photos that match the page well fill it to the bleed
	Captions      bool          // add a German date caption to the first page of each event
	Lang          string        // "de" (default) or "en"
}

func (o *BookOptions) defaults() error {
	if o.Size.W <= 0 || o.Size.H <= 0 {
		return errors.New("layout: page size required")
	}
	if o.Bleed <= 0 {
		o.Bleed = project.DefaultBleedMM
	}
	if o.EventGap <= 0 {
		o.EventGap = DefaultEventGap
	}
	if o.TargetPerPage <= 0 {
		o.TargetPerPage = 3
	}
	if o.MaxPerPage <= 0 || o.MaxPerPage > 6 {
		o.MaxPerPage = 6
	}
	if o.TargetPerPage > o.MaxPerPage {
		o.TargetPerPage = o.MaxPerPage
	}
	if o.Margin <= 0 {
		o.Margin = 10
	}
	if o.Gutter == 0 && o.Binding != project.Layflat {
		o.Gutter = 5
	}
	if o.Gap <= 0 {
		o.Gap = 4
	}
	if o.PanoAspect <= 0 {
		o.PanoAspect = 2.2
	}
	return nil
}

const (
	captionHeight = 9.0
	// pageCountPenalty weights deviation from the target photos per page
	// against cropping cost in the page-partitioning search.
	pageCountPenalty = 0.35
	// fullBleedMaxCost is the largest |ln(aspect ratio)| mismatch for which a
	// single photo is stretched to the bleed edges.
	fullBleedMaxCost = 0.25
)

// contentArea returns the usable area of page index pi (0-based; page 1 is a
// right-hand page with the binding on its left).
func (o *BookOptions) contentArea(pi int, caption bool) Rect {
	left, right := o.Margin, o.Margin
	if pi%2 == 0 {
		left += o.Gutter
	} else {
		right += o.Gutter
	}
	a := Rect{left, o.Margin, o.Size.W - left - right, o.Size.H - 2*o.Margin}
	if caption {
		a.H -= captionHeight
	}
	return a
}

// PageArea returns the usable photo area of page index pi (0-based) for the
// options, after applying defaults. Invalid options yield an empty Rect.
func (o BookOptions) PageArea(pi int) Rect {
	if err := o.defaults(); err != nil {
		return Rect{}
	}
	return o.contentArea(pi, false)
}

// AutoBook lays photos out chronologically into single pages. Pages[0] is a
// right-hand page, so spreads are (1,2), (3,4), ... in zero-based indices.
// Panoramas get a double-page spread (the picture is split across two
// pages); when the next page would be a right-hand page a blank page is
// inserted first. The result always has an even page count.
func AutoBook(photos []project.PhotoRef, o BookOptions) ([]project.Page, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	vis := Visible(photos)
	if len(vis) == 0 {
		return nil, errors.New("layout: no visible photos")
	}
	var pages []project.Page
	for _, ev := range ClusterEvents(vis, o.EventGap) {
		first := true
		flush := func(run []project.PhotoRef) {
			if len(run) == 0 {
				return
			}
			for _, grp := range partition(run, &o, len(pages)) {
				pages = append(pages, o.buildPage(grp, len(pages), first && o.Captions))
				first = false
			}
		}
		var run []project.PhotoRef
		for _, p := range ev {
			if aspect(p) >= o.PanoAspect {
				flush(run)
				run = nil
				if len(pages)%2 == 0 {
					pages = append(pages, project.Page{Items: []project.Item{}})
				}
				first = false
				l, r := o.panoramaSpread(p)
				pages = append(pages, l, r)
				continue
			}
			run = append(run, p)
		}
		flush(run)
	}
	for len(pages)%2 != 0 || len(pages) < o.MinPages {
		pages = append(pages, project.Page{Items: []project.Item{}})
	}
	if o.Captions {
		o.addCaptions(pages, vis)
	}
	return pages, nil
}

// partition splits a run of photos into page groups of 1..MaxPerPage photos,
// minimising cropping cost plus a penalty for deviating from the target
// group size (dynamic programming over the run).
func partition(run []project.PhotoRef, o *BookOptions, firstPage int) [][]project.PhotoRef {
	n := len(run)
	dp := make([]float64, n+1)
	from := make([]int, n+1)
	for i := 1; i <= n; i++ {
		dp[i] = math.Inf(1)
		for g := 1; g <= o.MaxPerPage && g <= i; g++ {
			j := i - g
			// Only the gutter side differs between pages, so the parity of the
			// run's first page is a good enough proxy for the area shape.
			_, cost := Fit(run[j:i], o.contentArea(firstPage, false), o.Gap)
			c := dp[j] + cost + pageCountPenalty*math.Abs(float64(g-o.TargetPerPage))
			if c < dp[i] {
				dp[i], from[i] = c, j
			}
		}
	}
	var groups [][]project.PhotoRef
	for i := n; i > 0; i = from[i] {
		groups = append(groups, run[from[i]:i])
	}
	for l, r := 0, len(groups)-1; l < r; l, r = l+1, r-1 {
		groups[l], groups[r] = groups[r], groups[l]
	}
	return groups
}

func (o *BookOptions) buildPage(photos []project.PhotoRef, pi int, caption bool) project.Page {
	if len(photos) == 1 && o.FullBleed {
		p := photos[0]
		full := Rect{-o.Bleed, -o.Bleed, o.Size.W + 2*o.Bleed, o.Size.H + 2*o.Bleed}
		if math.Abs(math.Log(full.W/full.H/aspect(p))) <= fullBleedMaxCost && !caption {
			return project.Page{Items: []project.Item{photoItem(p, full)}}
		}
	}
	pl, _ := Fit(photos, o.contentArea(pi, caption), o.Gap)
	items := make([]project.Item, 0, len(pl)+1)
	for _, x := range pl {
		items = append(items, photoItem(photos[x.Photo], x.Frame))
	}
	return project.Page{Items: items}
}

// panoramaSpread returns the left and right page of a double-page photo.
func (o *BookOptions) panoramaSpread(p project.PhotoRef) (left, right project.Page) {
	b := o.Bleed
	S := 2*o.Size.W + 2*b // spread width including outer bleed
	H := o.Size.H + 2*b
	c := project.CoverCrop(p.Width, p.Height, S, H, 1, p.FocusX, p.FocusY)
	half := (o.Size.W + b) / S
	lc := project.Crop{X: c.X, Y: c.Y, W: c.W * half, H: c.H}
	rc := project.Crop{X: c.X + c.W*half, Y: c.Y, W: c.W * half, H: c.H}
	mk := func(x float64, cr project.Crop) project.Page {
		return project.Page{Items: []project.Item{{Kind: project.ItemPhoto, Photo: p.SHA256,
			X: x, Y: -b, W: o.Size.W + b, H: H, Crop: &cr}}}
	}
	return mk(-b, lc), mk(0, rc)
}

var germanMonths = [...]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"}
var englishMonths = [...]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}

// MonthName returns the localised month name ("de" or "en").
func MonthName(m time.Month, lang string) string {
	if lang == "en" {
		return englishMonths[m-1]
	}
	return germanMonths[m-1]
}

// FormatDate renders a date like "14. Juli 2026" (de) or "14 July 2026" (en).
func FormatDate(t time.Time, lang string) string {
	if lang == "en" {
		return fmt.Sprintf("%d %s %d", t.Day(), MonthName(t.Month(), lang), t.Year())
	}
	return fmt.Sprintf("%d. %s %d", t.Day(), MonthName(t.Month(), lang), t.Year())
}

// addCaptions writes a date caption on the first page of every event. Event
// first pages are found by matching photos to pages.
func (o *BookOptions) addCaptions(pages []project.Page, vis []project.PhotoRef) {
	taken := map[string]time.Time{}
	for _, p := range vis {
		taken[p.SHA256] = p.Taken
	}
	prevEnd := time.Time{}
	evStart := map[string]bool{}
	for i, p := range vis {
		if i == 0 || p.Taken.Sub(prevEnd) > o.EventGap {
			evStart[p.SHA256] = true
		}
		prevEnd = p.Taken
	}
	for pi := range pages {
		for _, it := range pages[pi].Items {
			if it.Kind != project.ItemPhoto || !evStart[it.Photo] || it.Crop != nil {
				continue
			}
			t := taken[it.Photo]
			a := o.contentArea(pi, true)
			pages[pi].Items = append(pages[pi].Items, project.Item{
				Kind: project.ItemText, Text: FormatDate(t, o.Lang), Font: "sans-italic", SizePt: 9,
				X: a.X, Y: a.Y + a.H + 2, W: a.W, H: captionHeight - 3, Align: "left", Color: "#555555",
			})
		}
	}
}
