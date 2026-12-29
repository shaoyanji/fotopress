//go:build gui

// Command fotopress-gui is the native editor window. It only builds with
// -tags gui; the headless CLI (cmd/fotopress) never imports Gio.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/editor"
	"github.com/shaoyanji/fotopress/internal/project"
	"github.com/shaoyanji/fotopress/internal/ui"
)

func main() {
	cfgPath := flag.String("config", "", "config file (default ~/.config/fotopress/config.toml)")
	typ := flag.String("type", "photobook", "new project type: photobook or calendar")
	format := flag.String("format", "", "new project page format (default a4-landscape / a4-portrait)")
	name := flag.String("name", "Untitled", "new project name")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: fotopress-gui [flags] [project.fpress.json | photo folders...]\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	cfg, err := config.Load(*cfgPath, os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	var proj *project.Project
	var path string
	var folders []string
	for _, arg := range flag.Args() {
		if strings.HasSuffix(arg, ".fpress.json") && proj == nil {
			if proj, err = project.Load(arg); err != nil {
				log.Fatal(err)
			}
			path, _ = filepath.Abs(arg)
			continue
		}
		folders = append(folders, arg)
	}
	if proj == nil {
		t, f := project.Photobook, *format
		if *typ == "calendar" {
			t = project.Calendar
		}
		if f == "" {
			f = map[project.Type]string{project.Photobook: "a4-landscape", project.Calendar: "a4-portrait"}[t]
		}
		if proj, err = project.New(t, *name, f); err != nil {
			log.Fatal(err)
		}
	}

	var win atomic.Pointer[app.Window]
	ed, err := editor.New(proj, path, editor.Env{Config: cfg, Notify: func() {
		if w := win.Load(); w != nil {
			w.Invalidate()
		}
	}})
	if err != nil {
		log.Fatal(err)
	}
	gui := ui.New(ed)
	if len(folders) > 0 {
		if err := ed.AutoBuild(folders); err != nil {
			log.Fatal(err)
		}
	}

	go func() {
		w := new(app.Window)
		w.Option(app.Title("fotopress"), app.Size(unit.Dp(1500), unit.Dp(920)), app.MinSize(unit.Dp(1100), unit.Dp(680)))
		win.Store(w)
		if err := loop(w, gui, ed); err != nil {
			log.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}()
	app.Main()
}

func loop(w *app.Window, gui *ui.App, ed *editor.Editor) error {
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			gui.Layout(gtx)
			e.Frame(gtx.Ops)
			if ed.Busy() || ed.ThumbsPending() > 0 {
				// keep progress bars moving while background work runs
				time.AfterFunc(100*time.Millisecond, w.Invalidate)
			}
		}
	}
}
