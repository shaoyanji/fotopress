package editor

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync/atomic"

	"github.com/shaoyanji/fotopress/internal/ingest"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Phase of a background task.
type Phase int

const (
	PhaseIdle Phase = iota
	PhaseRunning
	PhaseDone
	PhaseFailed
)

// BuildState is the progress of Auto-Build.
type BuildState struct {
	Phase    Phase
	Done     int
	Total    int
	Err      error
	cancel   context.CancelFunc
	progress *atomic.Int64
}

// Build returns the Auto-Build state; while running, Done reflects live progress.
func (e *Editor) Build() BuildState {
	b := e.build
	if b.progress != nil {
		b.Done = int(b.progress.Load())
	}
	return b
}

// CancelBuild stops a running ingest.
func (e *Editor) CancelBuild() {
	if e.build.cancel != nil {
		e.build.cancel()
	}
}

// AutoBuild ingests the given photo folders/files in the background (with
// thumbnails going into the cache as they are read), merges the photos into
// the project and lays it out. The whole result is one undo step. With no
// paths it only re-runs the layout for the photos already in the project.
func (e *Editor) AutoBuild(paths []string) error {
	if e.build.Phase == PhaseRunning {
		return errors.New("editor: Auto-Build is already running")
	}
	if len(paths) == 0 {
		return e.Relayout()
	}
	files, err := ingest.Collect(paths, true)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("editor: no photos found")
	}
	ctx, cancel := context.WithCancel(context.Background())
	prog := new(atomic.Int64)
	e.build = BuildState{Phase: PhaseRunning, Total: len(files), cancel: cancel, progress: prog}
	c := e.env.Cache
	e.spawn(func() func(*Editor) {
		defer cancel()
		var skipped atomic.Int64
		phs, err := ingest.Scan(ctx, files, ingest.Options{Recursive: true,
			OnImage: func(p *ingest.Photo, proxy image.Image) {
				_ = c.StoreImage(p.SHA256, proxy)
				prog.Add(1)
			},
			OnError: func(string, error) { skipped.Add(1); prog.Add(1) }})
		return func(e *Editor) {
			e.build.cancel = nil
			if err != nil {
				e.build.Phase, e.build.Err = PhaseFailed, err
				return
			}
			if len(phs) == 0 {
				e.build.Phase, e.build.Err = PhaseFailed, errors.New("no usable photos found")
				return
			}
			bursts := ingest.ClusterBursts(phs)
			err = e.edit("Auto-Build", func(p *project.Project) error {
				p.AddPhotos(phs)
				p.MarkBursts(bursts)
				return layoutProject(p)
			})
			if err != nil {
				e.build.Phase, e.build.Err = PhaseFailed, err
				return
			}
			e.build.Phase, e.build.Done = PhaseDone, len(phs)
			e.spread, e.sel = 0, Selection{Item: -1}
		}
	})
	return nil
}

// Relayout rebuilds all pages from the project's photos and settings (an
// undoable step; manual page edits are replaced).
func (e *Editor) Relayout() error {
	if len(e.Project().Photos) == 0 {
		return errors.New("editor: the project has no photos yet")
	}
	err := e.edit("Auto-Build", layoutProject)
	if err == nil {
		e.spread, e.sel = 0, Selection{Item: -1}
	}
	return err
}

// layoutProject lays out p.Pages from p.Photos according to the project type.
func layoutProject(p *project.Project) error {
	size, err := p.TrimSize()
	if err != nil {
		return err
	}
	switch p.Type {
	case project.Photobook:
		pages, err := layout.AutoBook(p.Photos, layout.BookOptions{Size: size, Bleed: p.BleedMM, Binding: p.Binding, FullBleed: true, Captions: true})
		if err != nil {
			return err
		}
		p.Pages = pages
		if p.Cover == nil {
			p.Cover = &project.Cover{Title: p.Name, SpineText: p.Name}
		}
		if p.Cover.Photo == "" || photoMissing(p, p.Cover.Photo) {
			p.Cover.Photo = bestVisible(p.Photos).SHA256
		}
	case project.Calendar:
		cs := p.Calendar
		if cs == nil {
			return errors.New("editor: calendar settings missing")
		}
		pages, err := layout.AutoCalendar(p.Photos, layout.CalendarOptions{Size: size, Bleed: p.BleedMM, Settings: *cs, Cover: true})
		if err != nil {
			return err
		}
		p.Pages = pages
	default:
		return fmt.Errorf("editor: cannot lay out a %q project", p.Type)
	}
	return nil
}

func photoMissing(p *project.Project, sha string) bool { _, ok := p.PhotoBySHA(sha); return !ok }

func bestVisible(refs []project.PhotoRef) project.PhotoRef {
	var best project.PhotoRef
	found := false
	for _, r := range refs {
		if !r.Hidden && (!found || r.Score > best.Score) {
			best, found = r, true
		}
	}
	return best
}
