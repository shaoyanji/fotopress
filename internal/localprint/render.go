package localprint

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/project"
)

// RenderOptions describe a local print or PDF export of a project.
type RenderOptions struct {
	Paper          Paper
	Finish         Finish
	Borderless     bool
	NUp            int   // 0 = no imposition
	Sheet          Paper // sheet for N-up
	Gap, Margin    float64
	PrintMargin    float64 // white border of bordered photo prints
	PhotoPrints    bool    // print the project's photos as individual prints instead of its pages
	Orientation    string
	NoOutputIntent bool
}

// RenderResult describes the written PDF and the paper to request from CUPS.
type RenderResult struct {
	File     export.File
	JobPaper Paper
	NUp      *export.NUpSpec
	Scale    float64 // N-up cell scale
}

// RenderPDF writes the PDF for a local print: either the project's pages (as
// they are, or imposed N-up on a sheet) or its photos as photo-paper prints.
func RenderPDF(p *project.Project, path string, o RenderOptions) (RenderResult, error) {
	src := p
	if o.PhotoPrints {
		var photos []project.PhotoRef
		for _, ph := range p.Photos {
			if !ph.Hidden {
				photos = append(photos, ph)
			}
		}
		var err error
		if src, err = BuildPrints(photos, PrintOptions{Paper: o.Paper, Orientation: o.Orientation, Borderless: o.Borderless, Margin: o.PrintMargin}); err != nil {
			return RenderResult{}, err
		}
	} else if o.Borderless {
		return RenderResult{}, errors.New("localprint: borderless applies to photo prints only")
	}
	opt := export.Options{NoOutputIntent: o.NoOutputIntent}
	res := RenderResult{JobPaper: o.Paper}
	var render func(io.Writer) (export.File, error)
	if o.NUp > 0 {
		if o.Borderless {
			return res, errors.New("localprint: borderless and N-up cannot be combined")
		}
		size, err := src.TrimSize()
		if err != nil {
			return res, err
		}
		spec, scale, err := PlanNUp(size, o.Sheet, o.NUp, o.Gap, o.Margin)
		if err != nil {
			return res, err
		}
		res.NUp, res.Scale, res.JobPaper = &spec, scale, o.Sheet
		render = func(w io.Writer) (export.File, error) { return export.RenderNUp(src, spec, w, opt) }
	} else {
		render = func(w io.Writer) (export.File, error) { return export.Render(src, export.RoleCombined, w, opt) }
	}
	f, err := WriteFile(path, render)
	res.File = f
	return res, err
}

// WriteFile renders to <path>.part, hashes the bytes and renames atomically.
func WriteFile(path string, render func(io.Writer) (export.File, error)) (export.File, error) {
	tmp := path + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return export.File{}, err
	}
	sh := sha256.New()
	f, err := render(io.MultiWriter(out, sh))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return export.File{}, err
	}
	f.Path, f.SHA256 = path, hex.EncodeToString(sh.Sum(nil))
	return f, nil
}
