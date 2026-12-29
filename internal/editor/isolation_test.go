package editor

import (
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Gio may only be imported by files guarded with the "gui" build tag, and
// gioui.org/app only by cmd/fotopress-gui, so headless builds and the
// internal/ui widget tests never need platform graphics headers.
func TestGioIsConfinedToGuiFiles(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, path, src, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return err
		}
		guarded := false
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if constraint.IsGoBuild(c.Text) {
					if expr, err := constraint.Parse(c.Text); err == nil && strings.Contains(expr.String(), "gui") {
						guarded = true
					}
				}
			}
		}
		rel, _ := filepath.Rel(root, path)
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(p, "gioui.org") {
				continue
			}
			checked++
			if !guarded {
				t.Errorf("%s imports %s without a //go:build gui constraint", rel, p)
			}
			if p == "gioui.org/app" && !strings.HasPrefix(filepath.ToSlash(rel), "cmd/fotopress-gui/") {
				t.Errorf("%s imports gioui.org/app; only cmd/fotopress-gui may", rel)
			}
			if !strings.HasPrefix(filepath.ToSlash(rel), "internal/ui/") && !strings.HasPrefix(filepath.ToSlash(rel), "cmd/fotopress-gui/") {
				t.Errorf("%s imports Gio but is outside internal/ui and cmd/fotopress-gui", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Error("found no Gio imports at all; the walker is broken")
	}
}
