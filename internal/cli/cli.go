// Package cli implements the fotopress command line. It is separate from
// package main so every subcommand can be tested in-process.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/localprint"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Version is set by the linker (-ldflags "-X ...cli.Version=...").
var Version = "dev"

// Exit codes.
const (
	ExitOK        = 0
	ExitError     = 1
	ExitUsage     = 2
	ExitNeedsOK   = 3 // an explicit confirmation is required before a live order
	ExitPreflight = 4
)

// Env carries the process environment so tests can substitute it.
type Env struct {
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	Runner         localprint.Runner
	HTTP           *http.Client
	Uploader       printapi.AssetUploader // overrides the S3 uploader (tests)
}

func (e *Env) defaults() {
	if e.Stdout == nil {
		e.Stdout = os.Stdout
	}
	if e.Stderr == nil {
		e.Stderr = os.Stderr
	}
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.Runner == nil {
		e.Runner = localprint.ExecRunner{}
	}
}

type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func usageErr(format string, a ...any) error {
	return &exitError{ExitUsage, fmt.Sprintf(format, a...)}
}

const usage = `fotopress - photobooks and calendars, print-ready

Usage: fotopress <command> [flags] [photo folders...]

Commands:
  auto-book       ingest photos, lay out a photobook, write .fpress.json and print-ready PDF(s)
  auto-calendar   build a 12-month calendar (German holidays per Bundesland)
  local-print     photo-paper / N-up PDFs for a home printer, optionally sent with lp
  quote           compare landed prices (print + shipping + tax) across configured providers
  order           place a sandbox/draft order, or a live one with --live --confirm-sha256
  version         print the version

Run 'fotopress <command> -h' for the flags of a command.
`

type command func(ctx context.Context, args []string, env *Env) error

// Run executes the CLI and returns the process exit code.
func Run(ctx context.Context, args []string, env Env) int {
	env.defaults()
	cmds := map[string]command{
		"auto-book": cmdAutoBook, "auto-calendar": cmdAutoCalendar, "local-print": cmdLocalPrint,
		"quote": cmdQuote, "order": cmdOrder,
	}
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, usage)
		return ExitUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(env.Stdout, usage)
		return ExitOK
	case "version", "--version":
		fmt.Fprintln(env.Stdout, "fotopress", Version)
		return ExitOK
	}
	cmd, ok := cmds[args[0]]
	if !ok {
		fmt.Fprintf(env.Stderr, "fotopress: unknown command %q\n\n%s", args[0], usage)
		return ExitUsage
	}
	err := cmd(ctx, args[1:], &env)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return ExitOK
	default:
		var ee *exitError
		if errors.As(err, &ee) {
			if ee.msg != "" {
				fmt.Fprintln(env.Stderr, "fotopress:", ee.msg)
			}
			return ee.code
		}
		fmt.Fprintln(env.Stderr, "fotopress:", err)
		return ExitError
	}
}

// newFlags creates a flag set that reports errors instead of exiting.
func newFlags(name string, env *Env) *flag.FlagSet {
	fs := flag.NewFlagSet("fotopress "+name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	return fs
}

// parseInterspersed parses flags that may appear before, between or after
// positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, &exitError{ExitUsage, ""}
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func loadConfig(path string, env *Env) (*config.Config, error) {
	c, err := config.Load(path, env.Getenv)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func loadProject(path string) (*project.Project, error) {
	if path == "" {
		return nil, usageErr("--project is required")
	}
	return project.Load(path)
}

func httpClient(env *Env) *http.Client {
	if env.HTTP != nil {
		return env.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}
