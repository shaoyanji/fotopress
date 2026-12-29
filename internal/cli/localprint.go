package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/localprint"
	"github.com/shaoyanji/fotopress/internal/project"
)

func cmdLocalPrint(ctx context.Context, args []string, env *Env) error {
	fs := newFlags("local-print", env)
	cfgPath := fs.String("config", "", "config file (default ~/.config/fotopress/config.toml)")
	projPath := fs.String("project", "", "print the pages of an .fpress.json project instead of loose photos")
	paperKey := fs.String("paper", "10x15", "paper: 10x15, 13x18, a5, a4, a3, a3+")
	finishKey := fs.String("finish", "glossy", "glossy, luster, matte or baryta")
	borderless := fs.Bool("borderless", false, "fill the sheet (extends 2.5 mm past each edge)")
	orient := fs.String("orientation", "auto", "auto, portrait or landscape")
	margin := fs.Float64("margin", 5, "white border for bordered prints, mm")
	nup := fs.Int("nup", 0, "impose N pages per sheet (e.g. 2 A5 pages on A4, 4 prints of 10x15 on A4)")
	sheetKey := fs.String("sheet", "a4", "sheet paper for --nup")
	gap := fs.Float64("gap", 0, "gap between N-up cells, mm")
	sheetMargin := fs.Float64("sheet-margin", 0, "margin around the N-up block, mm")
	copies := fs.Int("copies", 1, "copies")
	duplex := fs.Bool("duplex", false, "print double-sided (long edge)")
	quality := fs.Int("quality", 5, "print-quality 3 (draft) to 5 (high)")
	outDir := fs.String("out", ".", "output directory")
	name := fs.String("name", "prints", "output file base name")
	noOI := fs.Bool("no-output-intent", false, "omit the sRGB output intent")
	dispatch := fs.Bool("dispatch", false, "send the PDF to the printer with lp")
	dryRun := fs.Bool("dry-run", false, "print the lp command instead of running it")
	printer := fs.String("printer", "", "CUPS printer name (default: config or the system default)")
	list := fs.Bool("list-printers", false, "list CUPS printers (lpstat) and exit")
	dirs, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(*cfgPath, env)
	if err != nil {
		return err
	}
	var runner localprint.Runner = env.Runner
	if *dryRun {
		runner = &localprint.DryRunner{Out: env.Stdout}
	}
	if *list {
		ps, err := localprint.ListPrinters(ctx, env.Runner)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "PRINTER\tSTATE\tDEFAULT")
		for _, p := range ps {
			state := "enabled"
			if !p.Enabled {
				state = "disabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%v\n", p.Name, state, p.Default)
		}
		return tw.Flush()
	}

	paper, err := localprint.LookupPaper(*paperKey)
	if err != nil {
		return usageErr("%v", err)
	}
	finish, err := localprint.ParseFinish(*finishKey)
	if err != nil {
		return usageErr("%v", err)
	}
	if *borderless && *nup > 0 {
		return usageErr("--borderless and --nup cannot be combined")
	}
	if *printer == "" {
		*printer = cfg.LocalPrint.Printer
	}

	var p *project.Project
	if *projPath != "" {
		if p, err = project.Load(*projPath); err != nil {
			return err
		}
	} else {
		phs, err := ingestDirs(ctx, env, dirs)
		if err != nil {
			return err
		}
		tmp, err := project.New(project.Prints, "prints", project.CustomFormat)
		if err != nil {
			return err
		}
		tmp.AddPhotos(phs)
		if p, err = localprint.BuildPrints(tmp.Photos, localprint.PrintOptions{Paper: paper, Orientation: *orient, Borderless: *borderless, Margin: *margin}); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	opt := export.Options{NoOutputIntent: *noOI}
	outPath := filepath.Join(*outDir, *name+".pdf")
	jobPaper := paper
	var file export.File
	if *nup > 0 {
		sheet, err := localprint.LookupPaper(*sheetKey)
		if err != nil {
			return usageErr("%v", err)
		}
		size, err := p.TrimSize()
		if err != nil {
			return err
		}
		spec, scale, err := localprint.PlanNUp(size, sheet, *nup, *gap, *sheetMargin)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Stdout, "n-up      %d x %d of %.0f x %.0f mm on %s (%s), scale %.1f%%\n", spec.Cols, spec.Rows, size.W, size.H,
			sheet.Key, orientationName(spec.Sheet), scale*100)
		if scale < 0.9999 {
			fmt.Fprintf(env.Stdout, "          note: cells are scaled to %.1f%% to fit the sheet\n", scale*100)
		}
		file, err = writePDF(outPath, func(w io.Writer) (export.File, error) { return export.RenderNUp(p, spec, w, opt) })
		if err != nil {
			return err
		}
		jobPaper = sheet
	} else {
		file, err = writePDF(outPath, func(w io.Writer) (export.File, error) { return export.Render(p, export.RoleCombined, w, opt) })
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(env.Stdout, "pdf       %s  (%d sheets, %.1f MB)\n          md5 %s\n          sha256 %s\n", outPath, file.Pages, float64(file.Bytes)/(1<<20), file.MD5, file.SHA256)
	for _, w := range file.Warnings {
		fmt.Fprintf(env.Stdout, "          warning: %s\n", w)
	}

	mediaTypes := map[localprint.Finish]string{}
	for k, v := range cfg.LocalPrint.MediaTypes {
		mediaTypes[localprint.Finish(k)] = v
	}
	job := localprint.Job{Printer: *printer, File: outPath, Paper: jobPaper, Finish: finish, Borderless: *borderless,
		Copies: *copies, Duplex: *duplex, Quality: *quality, MediaTypes: mediaTypes, BorderlessSuffix: cfg.LocalPrint.BorderlessSuffix}
	jargs, err := job.Args()
	if err != nil {
		return usageErr("%v", err)
	}
	cmdline := localprint.CommandLine("lp", jargs)
	if !*dispatch {
		fmt.Fprintf(env.Stdout, "print     %s\n          (add --dispatch to send it, --dry-run to preview)\n", cmdline)
		return nil
	}
	cl, out, err := localprint.Dispatch(ctx, runner, job)
	if err != nil {
		return fmt.Errorf("printing failed: %w", err)
	}
	if !*dryRun {
		fmt.Fprintf(env.Stdout, "sent      %s\n", cl)
		if out != "" {
			fmt.Fprintf(env.Stdout, "          %s\n", out)
		}
	}
	return nil
}

func orientationName(s project.Size) string {
	if s.W > s.H {
		return "landscape"
	}
	return "portrait"
}

// writePDF renders to <path>.part, hashes the bytes and renames atomically.
func writePDF(path string, render func(io.Writer) (export.File, error)) (export.File, error) {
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
