package localprint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

// Runner executes external commands. Tests use DryRunner; production uses
// ExecRunner.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs real processes without a shell.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// DryRunner records commands instead of running them. Responses maps a
// command name (e.g. "lpstat") to canned stdout.
type DryRunner struct {
	Out       io.Writer // if set, each command line is printed here
	Responses map[string]string
	Commands  []string
}

// Run implements Runner.
func (d *DryRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := CommandLine(name, args)
	d.Commands = append(d.Commands, line)
	if d.Out != nil {
		fmt.Fprintln(d.Out, line)
	}
	return []byte(d.Responses[name]), nil
}

// CommandLine renders a command for display with shell-style quoting. It is
// never executed through a shell.
func CommandLine(name string, args []string) string {
	parts := []string{name}
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"\\$`&;|<>()*?[]{}!#~") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// Printer is a CUPS destination.
type Printer struct {
	Name    string
	Enabled bool
	Default bool
	Status  string
}

var rePrinter = regexp.MustCompile(`^printer (\S+) (is idle|now printing|disabled|is processing)[^.]*`)

// ListPrinters parses `lpstat -p -d`.
func ListPrinters(ctx context.Context, r Runner) ([]Printer, error) {
	out, err := r.Run(ctx, "lpstat", "-p", "-d")
	if err != nil {
		return nil, err
	}
	var ps []Printer
	def := ""
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if m := rePrinter.FindStringSubmatch(line); m != nil {
			ps = append(ps, Printer{Name: m[1], Enabled: m[2] != "disabled", Status: strings.TrimSpace(strings.TrimPrefix(line, "printer "+m[1]))})
		} else if rest, ok := strings.CutPrefix(line, "system default destination:"); ok {
			def = strings.TrimSpace(rest)
		}
	}
	for i := range ps {
		ps[i].Default = ps[i].Name == def
	}
	return ps, nil
}

var rePrinterName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:-]*$`)

// Job is a print request for one PDF.
type Job struct {
	Printer    string // empty = CUPS default
	File       string
	Paper      Paper
	Finish     Finish
	Borderless bool
	Copies     int
	Duplex     bool
	Quality    int // 3 draft, 4 normal, 5 high (default 5)

	// MediaTypes overrides DefaultMediaTypes; BorderlessSuffix is appended to
	// the media name for borderless prints (default ".Borderless").
	MediaTypes       map[Finish]string
	BorderlessSuffix string
}

// Args builds the `lp` argument list.
func (j Job) Args() ([]string, error) {
	if j.File == "" {
		return nil, errors.New("localprint: no file to print")
	}
	if j.Printer != "" && !rePrinterName.MatchString(j.Printer) {
		return nil, fmt.Errorf("localprint: invalid printer name %q", j.Printer)
	}
	if j.Copies < 0 || j.Copies > 999 {
		return nil, fmt.Errorf("localprint: unreasonable copy count %d", j.Copies)
	}
	if j.Copies == 0 {
		j.Copies = 1
	}
	if j.Quality == 0 {
		j.Quality = 5
	}
	if j.Quality < 3 || j.Quality > 5 {
		return nil, fmt.Errorf("localprint: print-quality must be 3-5, got %d", j.Quality)
	}
	mt, ok := j.MediaTypes[j.Finish]
	if !ok {
		mt, ok = DefaultMediaTypes[j.Finish]
	}
	if !ok {
		return nil, fmt.Errorf("localprint: unknown finish %q", j.Finish)
	}
	media := j.Paper.CUPSMedia
	if media == "" {
		return nil, errors.New("localprint: paper has no CUPS media name")
	}
	if j.Borderless {
		suffix := j.BorderlessSuffix
		if suffix == "" {
			suffix = ".Borderless"
		}
		media += suffix
	}
	sides := "one-sided"
	if j.Duplex {
		sides = "two-sided-long-edge"
	}
	var a []string
	if j.Printer != "" {
		a = append(a, "-d", j.Printer)
	}
	a = append(a, "-n", fmt.Sprint(j.Copies),
		"-o", "media="+media,
		"-o", "MediaType="+mt,
		"-o", fmt.Sprintf("print-quality=%d", j.Quality),
		"-o", "sides="+sides,
		"-o", "print-scaling=none",
		"--", j.File)
	return a, nil
}

// Dispatch sends the job with `lp` and returns the command line used.
func Dispatch(ctx context.Context, r Runner, j Job) (cmdline string, output string, err error) {
	args, err := j.Args()
	if err != nil {
		return "", "", err
	}
	out, err := r.Run(ctx, "lp", args...)
	return CommandLine("lp", args), strings.TrimSpace(string(out)), err
}
