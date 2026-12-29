package editor

import (
	"errors"
	"image"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shaoyanji/fotopress/internal/cache"
	"github.com/shaoyanji/fotopress/internal/ingest"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Filter selects which photos the tray shows.
type Filter int

const (
	FilterAll        Filter = iota // visible photos
	FilterUnused                   // visible and not placed anywhere
	FilterBest                     // top quartile by score, plus burst winners
	FilterDuplicates               // hidden near-duplicates
)

type assetState struct {
	filter Filter
	query  string
}

// SetFilter and SetQuery drive the tray.
func (e *Editor) SetFilter(f Filter) { e.assets.filter = f }

// SetQuery filters by file name (substring) or date prefix such as "2026-06".
func (e *Editor) SetQuery(q string) { e.assets.query = strings.TrimSpace(q) }

// Filter and Query return the current tray settings.
func (e *Editor) Filter() Filter { return e.assets.filter }
func (e *Editor) Query() string  { return e.assets.query }

// Asset is one tray entry.
type Asset struct {
	Ref    project.PhotoRef
	Name   string
	Used   bool
	Best   bool
	Hidden bool
	// Alternatives is how many other shots of the same burst exist.
	Alternatives int
}

func (e *Editor) usedSet() map[string]bool {
	used := map[string]bool{}
	for _, pg := range e.Project().Pages {
		for _, it := range pg.Items {
			if it.Kind == project.ItemPhoto && it.Photo != "" {
				used[it.Photo] = true
			}
		}
	}
	return used
}

// Used reports whether a photo is placed on any page.
func (e *Editor) Used(sha string) bool { return e.usedSet()[sha] }

// Assets returns the tray contents for the current filter and query, sorted
// by capture time.
func (e *Editor) Assets() []Asset {
	p := e.Project()
	used := e.usedSet()
	var scores []float64
	for _, r := range p.Photos {
		if !r.Hidden {
			scores = append(scores, r.Score)
		}
	}
	sort.Float64s(scores)
	q75 := 0.0
	if len(scores) > 0 {
		q75 = scores[(len(scores)*3)/4]
	}
	burst := map[string]int{}
	for _, r := range p.Photos {
		if r.BurstOf != "" {
			burst[r.BurstOf]++
		}
	}
	q := strings.ToLower(e.assets.query)
	var out []Asset
	for _, r := range p.Photos {
		a := Asset{Ref: r, Name: filepath.Base(r.Path), Used: used[r.SHA256], Hidden: r.Hidden}
		a.Alternatives = burst[r.SHA256]
		if r.BurstOf != "" {
			a.Alternatives = burst[r.BurstOf]
		}
		a.Best = !r.Hidden && (r.Score >= q75 && len(scores) > 0 && q75 > 0 || burst[r.SHA256] > 0)
		switch e.assets.filter {
		case FilterAll:
			if r.Hidden {
				continue
			}
		case FilterUnused:
			if r.Hidden || a.Used {
				continue
			}
		case FilterBest:
			if !a.Best {
				continue
			}
		case FilterDuplicates:
			if !r.Hidden {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(a.Name), q) && !strings.HasPrefix(r.Taken.Format("2006-01-02 15:04"), q) {
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Ref.Taken.Equal(out[j].Ref.Taken) {
			return out[i].Ref.Taken.Before(out[j].Ref.Taken)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// SwapDuplicate is the one-click duplicate swap: the chosen photo becomes
// the visible one of its burst, the previous primary is hidden, and every
// frame showing the old primary now shows the chosen shot. Called on a
// primary with alternatives, it cycles to the next alternative.
func (e *Editor) SwapDuplicate(sha string) error {
	p := e.Project()
	ref, ok := p.PhotoBySHA(sha)
	if !ok {
		return errors.New("editor: unknown photo")
	}
	primary := sha
	if ref.BurstOf != "" {
		primary = ref.BurstOf
	} else {
		// A primary: pick the next member of its burst.
		var members []string
		for _, r := range p.Photos {
			if r.BurstOf == sha {
				members = append(members, r.SHA256)
			}
		}
		if len(members) == 0 {
			return errors.New("editor: this photo has no duplicates")
		}
		sort.Strings(members)
		return e.swapPrimary(sha, members[0])
	}
	return e.swapPrimary(primary, sha)
}

// swapPrimary makes newPrimary the visible photo of old's burst.
func (e *Editor) swapPrimary(old, newPrimary string) error {
	return e.edit("Swap duplicate", func(p *project.Project) error {
		for i := range p.Photos {
			r := &p.Photos[i]
			switch {
			case r.SHA256 == newPrimary:
				r.Hidden, r.BurstOf = false, ""
			case r.SHA256 == old:
				r.Hidden, r.BurstOf = true, newPrimary
			case r.BurstOf == old:
				r.BurstOf = newPrimary
			}
		}
		nr, _ := p.PhotoBySHA(newPrimary)
		for pi := range p.Pages {
			for ii := range p.Pages[pi].Items {
				it := &p.Pages[pi].Items[ii]
				if it.Kind == project.ItemPhoto && it.Photo == old {
					it.Photo, it.Zoom = newPrimary, 1
					if it.Crop == nil && nr != nil {
						it.FocusX, it.FocusY = nr.FocusX, nr.FocusY
					}
				}
			}
		}
		return nil
	})
}

// ---- images from the cache ----

type imageStore struct {
	decoded  map[string]image.Image
	order    []string
	inflight map[string]bool
	failed   map[string]error
	sem      chan struct{}
}

func newImageStore() imageStore {
	return imageStore{decoded: map[string]image.Image{}, inflight: map[string]bool{}, failed: map[string]error{}, sem: make(chan struct{}, 3)}
}

const maxDecoded = 600

func (e *Editor) remember(key string, img image.Image) {
	if _, ok := e.images.decoded[key]; !ok {
		e.images.order = append(e.images.order, key)
		if len(e.images.order) > maxDecoded {
			delete(e.images.decoded, e.images.order[0])
			e.images.order = e.images.order[1:]
		}
	}
	e.images.decoded[key] = img
}

func (e *Editor) cached(sha string, k cache.Kind) (image.Image, bool) {
	key := string(k) + sha
	if img, ok := e.images.decoded[key]; ok {
		return img, true
	}
	if img, ok := e.env.Cache.GetImage(sha, k); ok {
		e.remember(key, img)
		return img, true
	}
	return nil, false
}

// Thumb returns the 320 px thumbnail of a photo. When it is not cached yet it
// returns false and starts loading it in the background.
func (e *Editor) Thumb(sha string) (image.Image, bool) { return e.image(sha, cache.Thumb) }

// Proxy returns the 1600 px editing proxy.
func (e *Editor) Proxy(sha string) (image.Image, bool) { return e.image(sha, cache.Proxy) }

func (e *Editor) image(sha string, k cache.Kind) (image.Image, bool) {
	if img, ok := e.cached(sha, k); ok {
		return img, true
	}
	e.ensureLoaded(sha)
	return nil, false
}

// ImageError returns why a photo could not be loaded.
func (e *Editor) ImageError(sha string) error { return e.images.failed[sha] }

func (e *Editor) ensureLoaded(sha string) {
	if e.images.inflight[sha] || e.images.failed[sha] != nil {
		return
	}
	ref, ok := e.photoRef(sha)
	if !ok {
		return
	}
	e.images.inflight[sha] = true
	sem, c := e.images.sem, e.env.Cache
	e.spawn(func() func(*Editor) {
		sem <- struct{}{}
		defer func() { <-sem }()
		img, _, _, err := ingest.LoadOriented(ref.Path, cache.ProxySize)
		if err == nil {
			err = c.StoreImage(sha, img)
		}
		return func(e *Editor) {
			delete(e.images.inflight, sha)
			if err != nil {
				e.images.failed[sha] = err
			}
		}
	})
}

// ThumbsPending reports how many images are still loading.
func (e *Editor) ThumbsPending() int { return len(e.images.inflight) }
