package editor

import (
	"fmt"
	"testing"

	"github.com/shaoyanji/fotopress/internal/project"
)

func spreadShape(e *Editor) string {
	s := ""
	for _, sp := range e.Spreads() {
		s += fmt.Sprint(sp.Pages)
	}
	return s
}

func marker(e *Editor, page int) string {
	for _, it := range e.Project().Pages[page].Items {
		if it.Kind == project.ItemPhoto {
			return it.Photo
		}
	}
	return ""
}

func TestSpreadStructure(t *testing.T) {
	e := bookEditor(t) // 6 pages
	if got := spreadShape(e); got != "[0][1 2][3 4][5]" {
		t.Errorf("shape %s", got)
	}
	if e.SpreadOf(4) != 2 || e.SpreadOf(5) != 3 {
		t.Error("SpreadOf")
	}
	w := e.PageSize().W
	l := e.SpreadLayout(1)
	if len(l) != 2 || l[0].X != 0 || l[1].X != w || l[0].Page != 1 {
		t.Errorf("layout %+v", l)
	}
	if l := e.SpreadLayout(0); len(l) != 1 || l[0].X != w {
		t.Errorf("first page sits on the right: %+v", l)
	}
	if l := e.SpreadLayout(3); len(l) != 1 || l[0].X != 0 {
		t.Errorf("last page sits on the left: %+v", l)
	}
	// Point mapping across the gutter.
	if pg, x, _, ok := e.ToPage(1, w+10, 5); !ok || pg != 2 || x != 10 {
		t.Errorf("ToPage %v %v %v", pg, x, ok)
	}
	if pg, x, _, ok := e.ToPage(1, 30, 5); !ok || pg != 1 || x != 30 {
		t.Errorf("ToPage %v %v", pg, x)
	}
	if _, _, _, ok := e.ToPage(0, 10, 5); ok { // empty left half of the first spread
		t.Error("the empty half must not resolve to a page")
	}
	if e.SpreadWidth() != 2*w {
		t.Error("width")
	}
	// Calendars: one page per spread, no reordering.
	c := calEditor(t)
	if len(c.Spreads()) != 13 || c.SpreadWidth() != c.PageSize().W {
		t.Error("calendar spreads")
	}
	if c.MoveSpread(1, 2) == nil || c.InsertSpread(1) == nil || c.DeleteSpread(1) == nil {
		t.Error("calendar pages are fixed")
	}
}

func TestMoveInsertDeleteSpread(t *testing.T) {
	e := bookEditor(t)
	// Tag the inner spreads: (1,2) holds sha001/sha002, (3,4) sha003 on page 3 only.
	e.edit("t", func(p *project.Project) error {
		p.Pages[4].Items = []project.Item{{Kind: project.ItemPhoto, Photo: "sha004", X: 10, Y: 10, W: 50, H: 50}}
		p.Pages[5].Items = []project.Item{{Kind: project.ItemPhoto, Photo: "sha005", X: 10, Y: 10, W: 50, H: 50}}
		return nil
	})
	if err := e.MoveSpread(1, 2); err != nil {
		t.Fatal(err)
	}
	// Spread (3,4) is now first inside the book; first and last pages are unchanged.
	if marker(e, 0) != "sha000" || marker(e, 2) != "sha004" || marker(e, 3) != "sha001" || marker(e, 4) != "sha003" || marker(e, 5) != "sha005" || len(e.Project().Pages) != 6 {
		t.Errorf("after move: %q %q %q %q %q", marker(e, 0), marker(e, 2), marker(e, 3), marker(e, 4), marker(e, 5))
	}
	if e.SpreadIndex() != 2 {
		t.Errorf("current spread %d", e.SpreadIndex())
	}
	for _, bad := range [][2]int{{0, 1}, {1, 3}, {3, 1}, {1, 9}} {
		if e.MoveSpread(bad[0], bad[1]) == nil {
			t.Errorf("move %v accepted", bad)
		}
	}
	e.Undo()
	if marker(e, 1) != "sha001" || marker(e, 4) != "sha004" {
		t.Error("undo of move")
	}

	// Insert: two blank pages after spread 1, parity preserved.
	if err := e.InsertSpread(1); err != nil {
		t.Fatal(err)
	}
	if len(e.Project().Pages) != 8 || spreadShape(e) != "[0][1 2][3 4][5 6][7]" || len(e.Project().Pages[3].Items) != 0 || marker(e, 2) != "sha003" || marker(e, 6) != "sha004" {
		t.Errorf("insert: %d pages %s", len(e.Project().Pages), spreadShape(e))
	}
	if e.SpreadIndex() != 2 {
		t.Errorf("current spread should be the new one: %d", e.SpreadIndex())
	}
	if err := e.InsertSpread(4); err == nil {
		t.Error("inserting after the last page would break the parity")
	}
	if err := e.InsertSpread(0); err != nil || spreadShape(e) != "[0][1 2][3 4][5 6][7 8][9]" {
		t.Errorf("insert after the first page: %v %s", err, spreadShape(e))
	}
	// Delete.
	if err := e.DeleteSpread(1); err != nil {
		t.Fatal(err)
	}
	if len(e.Project().Pages) != 8 {
		t.Errorf("pages %d", len(e.Project().Pages))
	}
	for _, bad := range []int{0, 99} {
		if e.DeleteSpread(bad) == nil {
			t.Errorf("delete %d accepted", bad)
		}
	}
	last := len(e.Spreads()) - 1
	if e.DeleteSpread(last) == nil {
		t.Error("the last page must not be deletable")
	}
	if err := e.ClearPage(0); err != nil || len(e.Project().Pages[0].Items) != 0 {
		t.Error("clear page")
	}
	// Whatever we did, the page count stays even.
	if len(e.Project().Pages)%2 != 0 {
		t.Error("parity broken")
	}
	// Undo everything.
	for e.CanUndo() {
		e.Undo()
	}
	if len(e.Project().Pages) != 6 || marker(e, 2) != "sha003" {
		t.Error("full undo")
	}
}

func TestTemplates(t *testing.T) {
	e := bookEditor(t)
	// Page 1 has two photos; apply a 4-grid: two spare photos are pulled from the tray.
	if err := e.ApplyTemplate(1, Grid4); err != nil {
		t.Fatal(err)
	}
	items := e.Project().Pages[1].Items
	if len(items) != 4 {
		t.Fatalf("items %d", len(items))
	}
	seen := map[string]bool{}
	for _, it := range items {
		if it.Kind != project.ItemPhoto || seen[it.Photo] {
			t.Fatalf("duplicate or non-photo: %+v", it)
		}
		seen[it.Photo] = true
	}
	// Spare photos are the unused ones with the best score first: sha007, sha006.
	if !seen["sha007"] || !seen["sha006"] {
		t.Errorf("spares not used best-first: %v", seen)
	}
	area := e.bookOptions().PageArea(1)
	for _, it := range items {
		if it.X < area.X-1e-6 || it.Y < area.Y-1e-6 || it.X+it.W > area.X+area.W+1e-6 || it.Y+it.H > area.Y+area.H+1e-6 {
			t.Errorf("frame outside the page area: %+v vs %+v", it, area)
		}
	}
	if r := e.Preflight(); r.Errors != 0 {
		t.Errorf("preflight after template: %+v", r.Issues)
	}
	// Fewer slots than photos: the surplus returns to the tray.
	if err := e.ApplyTemplate(1, Grid1); err != nil {
		t.Fatal(err)
	}
	if len(e.Project().Pages[1].Items) != 1 {
		t.Error("grid1")
	}
	// Full bleed fills the page including bleed.
	if err := e.ApplyTemplate(0, FullBleed); err != nil {
		t.Fatal(err)
	}
	it := e.Project().Pages[0].Items[0]
	if it.X != -3 || it.Y != -3 || it.W != 303 || it.H != 216 {
		t.Errorf("full bleed %+v", it)
	}
	// Text layers survive a template change.
	e.AddText(0, 20, 20)
	e.ApplyTemplate(0, Grid2)
	hasText := false
	for _, it := range e.Project().Pages[0].Items {
		hasText = hasText || it.Kind == project.ItemText
	}
	if !hasText {
		t.Error("text was removed")
	}
	if e.ApplyTemplate(0, Template(9)) == nil || e.ApplyTemplate(40, Grid1) == nil {
		t.Error("bad arguments accepted")
	}
	for tpl := Grid1; tpl <= FullBleed; tpl++ {
		if err := e.ApplyTemplate(2, tpl); err != nil {
			t.Errorf("template %d: %v", tpl, err)
		}
	}
}

func TestPreviewNavigationAndGutterShading(t *testing.T) {
	e := bookEditor(t)
	if e.PreviewStep(1) {
		t.Error("stepping while inactive")
	}
	e.SetSpread(1)
	e.TogglePreview()
	if pv := e.Preview(); !pv.Active || pv.Spread != 1 {
		t.Fatalf("%+v", pv)
	}
	if !e.GutterShading() {
		t.Error("two-page softcover spread needs gutter shading")
	}
	if !e.PreviewStep(1) || e.Preview().Spread != 2 {
		t.Error("next")
	}
	if !e.PreviewStep(1) || e.GutterShading() { // spread 3 is the lone last page
		t.Errorf("single page must not be shaded (spread %d)", e.Preview().Spread)
	}
	if e.PreviewStep(1) {
		t.Error("stepped past the end")
	}
	e.PreviewStep(-3)
	if e.Preview().Spread != 0 || e.PreviewStep(-1) {
		t.Error("stepped before the start")
	}
	e.PreviewStep(1)
	e.TogglePreview()
	if e.Preview().Active || e.SpreadIndex() != 1 {
		t.Errorf("leaving preview should land on the last previewed spread: %d", e.SpreadIndex())
	}
	// Layflat books have no gutter shading.
	e.SetBinding(project.Layflat)
	e.SetSpread(1)
	e.TogglePreview()
	if e.GutterShading() {
		t.Error("layflat must not be shaded")
	}
	// Calendars never are.
	c := calEditor(t)
	c.TogglePreview()
	if c.GutterShading() {
		t.Error("calendar shading")
	}
}

func TestSpineAndBookSettings(t *testing.T) {
	e := bookEditor(t)
	s0 := e.Spine()
	e.SetBinding(project.Hardcover)
	if e.Spine() <= s0 {
		t.Error("hardcover spine should be wider than softcover")
	}
	e.edit("pages", func(p *project.Project) error { p.Pages = append(p.Pages, project.Page{}, project.Page{}); return nil })
	if e.Spine() <= s0 {
		t.Error("more pages, wider spine")
	}
	e.edit("spine", func(p *project.Project) error { p.SpineMM = 9.5; return nil })
	if e.Spine() != 9.5 {
		t.Error("provider spine override")
	}
	if e.SetPaperGSM(10) == nil || e.SetPaperGSM(200) != nil {
		t.Error("paper validation")
	}
	if e.SetBinding("spiral") == nil {
		t.Error("binding validation")
	}
	if e.SetCover(project.Cover{Title: "T", Photo: "nope"}) == nil {
		t.Error("cover photo must exist")
	}
	if err := e.SetCover(project.Cover{Title: "Südtirol", SpineText: "S", Photo: "sha001"}); err != nil || e.Project().Cover.Title != "Südtirol" {
		t.Error(err)
	}
	if e.SetFormat("tabloid") == nil {
		t.Error("format validation")
	}
	if err := e.SetFormat("a4-portrait"); err != nil || e.PageSize().W != 210 {
		t.Error("format change")
	}
	c := calEditor(t)
	if c.SetBinding(project.Hardcover) == nil || c.SetCover(project.Cover{}) == nil {
		t.Error("calendars have neither binding nor cover")
	}
	if c.Spine() != 0 {
		t.Error("calendar spine")
	}
}
