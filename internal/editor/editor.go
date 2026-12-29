// Package editor is the headless editing engine behind the GUI. It owns the
// project, selection, undo history, drag/snap state, asset tray, preview,
// background loading and the order/print flows, and has no dependency on any
// graphics library. A renderer only has to draw what the editor reports and
// forward user input to its methods.
//
// Threading: an Editor is used from one goroutine (the UI goroutine). Work
// that takes time (ingest, thumbnails, quotes, orders) runs in goroutines
// that never touch editor state; they hand a closure back that Pump applies
// on the UI goroutine. Env.Notify is called (from any goroutine) when a Pump
// is due, e.g. to invalidate a window.
package editor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shaoyanji/fotopress/internal/cache"
	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/localprint"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Env is what the editor needs from its surroundings.
type Env struct {
	Config   *config.Config
	Cache    *cache.Cache // thumbnails and proxies; a temp cache is created if nil
	Runner   localprint.Runner
	Uploader printapi.AssetUploader
	Notify   func() // may be called from any goroutine
	OutDir   string // exports and order files; default: a temp dir
	Now      func() time.Time
}

// Selection identifies an item; Item is -1 when nothing is selected.
type Selection struct{ Page, Item int }

// ViewOptions toggle the canvas overlays.
type ViewOptions struct {
	Trim, Bleed, Gutter, Punch, Grid bool
}

// Editor is the editing session of one project.
type Editor struct {
	env  Env
	hist *project.History
	path string
	ver  int

	pf    project.Report
	pfVer int

	sel     Selection
	spread  int
	View    ViewOptions
	Snap    SnapOptions
	drag    *dragState
	eyedrop bool

	assets assetState
	images imageStore
	pv     Preview
	build  BuildState
	print  PrintState
	co     Checkout

	printers []localprint.Printer

	mu      sync.Mutex // guards pending only
	pending []func(*Editor)
	wg      sync.WaitGroup
}

// New creates an editor for p. path is where Save writes (may be empty).
func New(p *project.Project, path string, env Env) (*Editor, error) {
	if p == nil {
		return nil, errors.New("editor: nil project")
	}
	if env.Config == nil {
		env.Config, _ = config.Load("/nonexistent/fotopress.toml", func(string) string { return "" })
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.Runner == nil {
		env.Runner = localprint.ExecRunner{}
	}
	if env.Cache == nil {
		dir, err := os.MkdirTemp("", "fotopress-cache-*")
		if err != nil {
			return nil, err
		}
		c, err := cache.New(dir, 64<<20, 512<<20)
		if err != nil {
			return nil, err
		}
		env.Cache = c
	}
	e := &Editor{env: env, hist: project.NewHistory(p, 200), path: path, sel: Selection{Item: -1},
		View: ViewOptions{Trim: true, Bleed: true, Gutter: true, Punch: true}, Snap: DefaultSnap(),
		pv: Preview{}, images: newImageStore()}
	e.co.Ship = recipientFromConfig(env.Config)
	e.co.Qty = 1
	e.co.Provider = "auto"
	return e, nil
}

// ---- async plumbing ----

func (e *Editor) notify() {
	if e.env.Notify != nil {
		e.env.Notify()
	}
}

// spawn runs work in a goroutine; the closure it returns is applied by Pump.
func (e *Editor) spawn(work func() func(*Editor)) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		fn := work()
		if fn != nil {
			e.mu.Lock()
			e.pending = append(e.pending, fn)
			e.mu.Unlock()
		}
		e.notify()
	}()
}

// Pump applies results of finished background work. Call it from the UI
// goroutine once per frame. It returns how many results were applied.
func (e *Editor) Pump() int {
	e.mu.Lock()
	fns := e.pending
	e.pending = nil
	e.mu.Unlock()
	for _, f := range fns {
		f(e)
	}
	return len(fns)
}

// Wait blocks until all background work has finished and its results have
// been applied. It is meant for tests and shutdown.
func (e *Editor) Wait() {
	for {
		e.wg.Wait()
		if e.Pump() == 0 {
			e.mu.Lock()
			n := len(e.pending)
			e.mu.Unlock()
			if n == 0 {
				return
			}
		}
	}
}

// Busy reports whether background work is running.
func (e *Editor) Busy() bool {
	return e.build.Phase == PhaseRunning || e.print.Phase == PhaseRunning ||
		e.co.Phase == CheckoutQuoting || e.co.Phase == CheckoutPlanning || e.co.Phase == CheckoutSubmitting
}

// ---- project access ----

// Project returns the current document. Callers must not modify it.
func (e *Editor) Project() *project.Project { return e.hist.Project() }

// Version increases with every change of the document (including undo/redo).
func (e *Editor) Version() int { return e.ver }

// Path is the file Save writes to.
func (e *Editor) Path() string { return e.path }

// Preflight returns the (cached) preflight report of the current document.
func (e *Editor) Preflight() project.Report {
	if e.pfVer != e.ver+1 {
		e.pf, e.pfVer = project.Preflight(e.Project()), e.ver+1
	}
	return e.pf
}

// Save writes the project; with a non-empty path it also remembers it.
func (e *Editor) Save(path string) error {
	if path != "" {
		e.path = path
	}
	if e.path == "" {
		return errors.New("editor: no file name")
	}
	return project.Save(e.path, e.Project())
}

// edit applies fn as one undoable change and bumps the version.
func (e *Editor) edit(name string, fn func(p *project.Project) error) error {
	before := e.Project()
	if err := e.hist.Edit(name, fn); err != nil {
		return err
	}
	e.afterEdit(before)
	return nil
}

func (e *Editor) editKeyed(name, key string, fn func(p *project.Project) error) error {
	before := e.Project()
	if err := e.hist.EditKeyed(name, key, e.env.Now(), 800*time.Millisecond, fn); err != nil {
		return err
	}
	e.afterEdit(before)
	return nil
}

func (e *Editor) afterEdit(before *project.Project) {
	if e.Project() == before {
		return
	}
	e.ver++
	e.fixSelection()
	e.clampSpread()
}

// Undo and Redo return the name of the reverted/re-applied edit.
func (e *Editor) Undo() (string, error) {
	e.cancelDrag()
	n, err := e.hist.Undo()
	if err == nil {
		e.ver++
		e.fixSelection()
		e.clampSpread()
	}
	return n, err
}

// Redo re-applies the last undone edit.
func (e *Editor) Redo() (string, error) {
	e.cancelDrag()
	n, err := e.hist.Redo()
	if err == nil {
		e.ver++
		e.fixSelection()
		e.clampSpread()
	}
	return n, err
}

// CanUndo and CanRedo report availability.
func (e *Editor) CanUndo() bool { return e.hist.CanUndo() }
func (e *Editor) CanRedo() bool { return e.hist.CanRedo() }

// ---- geometry of the document ----

// PageSize is the trim size of one page in mm.
func (e *Editor) PageSize() project.Size {
	s, _ := e.Project().TrimSize()
	return s
}

// BleedMM is the project's bleed.
func (e *Editor) BleedMM() float64 {
	if b := e.Project().BleedMM; b > 0 {
		return b
	}
	return project.DefaultBleedMM
}

// Spine is the spine width shown in the filmstrip: the provider-reported
// override if set, else the estimate from page count, binding and paper.
func (e *Editor) Spine() float64 {
	p := e.Project()
	if p.Type != project.Photobook {
		return 0
	}
	if p.SpineMM > 0 {
		return p.SpineMM
	}
	return layout.SpineWidthMM(len(p.Pages), p.Binding, p.PaperGSM)
}

func (e *Editor) bookOptions() layout.BookOptions {
	p := e.Project()
	return layout.BookOptions{Size: e.PageSize(), Bleed: e.BleedMM(), Binding: p.Binding, FullBleed: true}
}

func (e *Editor) validPage(page int) error {
	if page < 0 || page >= len(e.Project().Pages) {
		return fmt.Errorf("editor: page %d out of range", page)
	}
	return nil
}

func (e *Editor) validItem(page, item int) error {
	if err := e.validPage(page); err != nil {
		return err
	}
	if item < 0 || item >= len(e.Project().Pages[page].Items) {
		return fmt.Errorf("editor: item %d out of range on page %d", item, page)
	}
	return nil
}

// Items returns a copy of a page's items, including a dragged item's live
// draft position.
func (e *Editor) Items(page int) []project.Item {
	if e.validPage(page) != nil {
		return nil
	}
	src := e.Project().Pages[page].Items
	out := append([]project.Item(nil), src...)
	if d := e.drag; d != nil && d.page == page && d.item < len(out) {
		out[d.item] = d.draft
	}
	return out
}

// Item returns one item (draft-aware).
func (e *Editor) Item(page, item int) (project.Item, bool) {
	its := e.Items(page)
	if item < 0 || item >= len(its) {
		return project.Item{}, false
	}
	return its[item], true
}

// PageBackground returns the background colour of a page ("" = white).
func (e *Editor) PageBackground(page int) string {
	if e.validPage(page) != nil {
		return ""
	}
	return e.Project().Pages[page].Background
}

func (e *Editor) photoRef(sha string) (project.PhotoRef, bool) {
	r, ok := e.Project().PhotoBySHA(sha)
	if !ok {
		return project.PhotoRef{}, false
	}
	return *r, true
}

// ---- selection ----

// Selected returns the selected item.
func (e *Editor) Selected() (page, item int, ok bool) {
	if e.sel.Item < 0 || e.validItem(e.sel.Page, e.sel.Item) != nil {
		return 0, -1, false
	}
	return e.sel.Page, e.sel.Item, true
}

// Select selects an item (item -1 clears the selection).
func (e *Editor) Select(page, item int) error {
	if item < 0 {
		e.sel = Selection{Page: page, Item: -1}
		return nil
	}
	if err := e.validItem(page, item); err != nil {
		return err
	}
	e.sel = Selection{page, item}
	return nil
}

func (e *Editor) fixSelection() {
	if e.sel.Item >= 0 && e.validItem(e.sel.Page, e.sel.Item) != nil {
		e.sel = Selection{Item: -1}
	}
}

// DeleteSelected removes the selected item. Deleting a photo frame leaves its
// photo in the tray as unused.
func (e *Editor) DeleteSelected() error {
	pg, it, ok := e.Selected()
	if !ok {
		return errors.New("editor: nothing selected")
	}
	err := e.edit("Delete item", func(p *project.Project) error {
		items := p.Pages[pg].Items
		p.Pages[pg].Items = append(items[:it:it], items[it+1:]...)
		return nil
	})
	if err == nil {
		e.sel = Selection{Item: -1}
	}
	return err
}

// ---- helpers ----

func clamp(v, lo, hi float64) float64 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ctx returns a cancellable context tied to a background task.
func bg() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }

func tempOutDir(e *Editor, sub string) (string, error) {
	base := e.env.OutDir
	if base == "" {
		d, err := os.MkdirTemp("", "fotopress-"+sub+"-*")
		return d, err
	}
	d := filepath.Join(base, sub)
	return d, os.MkdirAll(d, 0o755)
}
