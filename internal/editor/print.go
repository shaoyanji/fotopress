package editor

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/localprint"
)

// PrintRequest is the content of the Local Print dialog.
type PrintRequest struct {
	Paper          string // 10x15 ... a3+
	Finish         string // glossy, luster, matte, baryta
	Borderless     bool
	NUp            int    // 0 or 2,3,4,6,8,9
	Sheet          string // sheet paper for N-up
	Gap, Margin    float64
	PhotoPrints    bool // print the photos as separate prints instead of the pages
	Orientation    string
	Copies         int
	Duplex         bool
	Printer        string
	Name           string // file name without extension
	Dispatch       bool   // send to the printer (otherwise only write the PDF)
	DryRun         bool   // show the lp command instead of running it
	NoOutputIntent bool
}

// PrintState is the result of the last local print.
type PrintState struct {
	Phase   Phase
	File    export.File
	Command string
	Output  string
	Note    string
	Err     error
}

// PrintStatus returns the last local print state.
func (e *Editor) PrintStatus() PrintState { return e.print }

// Printers returns the CUPS printers found by RefreshPrinters.
func (e *Editor) Printers() []localprint.Printer {
	return append([]localprint.Printer(nil), e.printers...)
}

// RefreshPrinters runs lpstat in the background.
func (e *Editor) RefreshPrinters() {
	r := e.env.Runner
	e.spawn(func() func(*Editor) {
		ps, err := localprint.ListPrinters(context.Background(), r)
		return func(e *Editor) {
			if err == nil {
				e.printers = ps
			}
		}
	})
}

// LocalPrint exports a PDF for the home printer and optionally sends it.
// It works on a snapshot of the project, so editing can continue meanwhile.
func (e *Editor) LocalPrint(req PrintRequest) error {
	if e.print.Phase == PhaseRunning {
		return errors.New("editor: a print job is already running")
	}
	paper, err := localprint.LookupPaper(req.Paper)
	if err != nil {
		return err
	}
	finish, err := localprint.ParseFinish(req.Finish)
	if err != nil {
		return err
	}
	opt := localprint.RenderOptions{Paper: paper, Finish: finish, Borderless: req.Borderless, NUp: req.NUp, Gap: req.Gap, Margin: req.Margin,
		PhotoPrints: req.PhotoPrints, Orientation: req.Orientation, NoOutputIntent: req.NoOutputIntent}
	if req.NUp > 0 {
		sheet := req.Sheet
		if sheet == "" {
			sheet = "a4"
		}
		if opt.Sheet, err = localprint.LookupPaper(sheet); err != nil {
			return err
		}
	}
	dir, err := tempOutDir(e, "print")
	if err != nil {
		return err
	}
	name := req.Name
	if name == "" {
		name = "print"
	}
	path := filepath.Join(dir, name+".pdf")
	snap := e.Project().Clone()
	// Photo paths are resolved at load time; keep them absolute in the snapshot.
	cfg, r := e.env.Config, e.env.Runner
	job := localprint.Job{Printer: req.Printer, File: path, Finish: finish, Borderless: req.Borderless, Copies: req.Copies, Duplex: req.Duplex,
		BorderlessSuffix: cfg.LocalPrint.BorderlessSuffix, MediaTypes: map[localprint.Finish]string{}}
	for k, v := range cfg.LocalPrint.MediaTypes {
		job.MediaTypes[localprint.Finish(k)] = v
	}
	if job.Printer == "" {
		job.Printer = cfg.LocalPrint.Printer
	}
	e.print = PrintState{Phase: PhaseRunning}
	e.spawn(func() func(*Editor) {
		res, err := localprint.RenderPDF(snap, path, opt)
		st := PrintState{Phase: PhaseDone, File: res.File}
		if err != nil {
			st.Phase, st.Err = PhaseFailed, err
			return func(e *Editor) { e.print = st }
		}
		if res.NUp != nil && res.Scale < 0.9999 {
			st.Note = "pages are scaled down to fit the sheet"
		}
		job.Paper = res.JobPaper
		if req.Dispatch {
			var run localprint.Runner = r
			if req.DryRun {
				run = &localprint.DryRunner{}
			}
			cl, out, derr := localprint.Dispatch(context.Background(), run, job)
			st.Command, st.Output = cl, out
			if derr != nil {
				st.Phase, st.Err = PhaseFailed, derr
			}
		} else if args, aerr := job.Args(); aerr == nil {
			st.Command = localprint.CommandLine("lp", args)
		}
		return func(e *Editor) { e.print = st }
	})
	return nil
}
