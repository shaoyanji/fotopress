package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/ingest"
)

func sampleBook(t *testing.T) *Project {
	t.Helper()
	p, err := New(Photobook, "Urlaub", "a4-landscape")
	if err != nil {
		t.Fatal(err)
	}
	p.Photos = []PhotoRef{{Path: "/abs/a.jpg", SHA256: "aa", Width: 6000, Height: 4000, Taken: time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)}}
	p.Pages = []Page{{Items: []Item{{Kind: ItemPhoto, Photo: "aa", X: -3, Y: -3, W: 303, H: 216, Zoom: 1}}}, {}}
	return p
}

func TestRoundTripAndRelativePaths(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "photos", "a.jpg")
	_ = os.MkdirAll(filepath.Dir(img), 0o755)
	_ = os.WriteFile(img, []byte("data"), 0o644)
	sum, _ := FileSHA256(img)

	p, _ := New(Calendar, "Kalender 2027", "a4-portrait")
	p.Photos = []PhotoRef{
		{Path: img, SHA256: sum, Width: 10, Height: 10},
		{Path: "/elsewhere/x.jpg", SHA256: "ff"},
	}
	p.Calendar.Region = "DE-BW"
	p.Calendar.Events = []calendar.Event{{Month: time.May, Day: 14, Label: "Anna", Color: "#f80"}}
	p.Pages = []Page{{Items: []Item{{Kind: ItemText, Text: "Januar", X: 10, Y: 20, W: 50, H: 10}}}}

	file := filepath.Join(dir, "k.fpress.json")
	if err := Save(file, p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !strings.Contains(string(raw), `"path": "photos/a.jpg"`) || !strings.Contains(string(raw), "/elsewhere/x.jpg") {
		t.Errorf("paths not relativized correctly:\n%s", raw)
	}
	if strings.Contains(string(raw), "\n  \"photos\": [\n    {\n      \"path\": \""+dir) {
		t.Error("absolute path leaked")
	}

	got, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if got.Photos[0].Path != img || got.Photos[1].Path != "/elsewhere/x.jpg" {
		t.Errorf("paths after load: %v", got.Photos)
	}
	// Modified is set by Save; align and compare.
	if !got.Modified.Equal(p.Modified) {
		t.Errorf("Modified not propagated: %v vs %v", got.Modified, p.Modified)
	}
	if !Equal(got, p) {
		a, _ := got.Marshal()
		b, _ := p.Marshal()
		t.Errorf("round trip mismatch:\n%s\n---\n%s", a, b)
	}
	// No temp files left behind.
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover %s", e.Name())
		}
	}
}

func TestUnmarshalVersionChecks(t *testing.T) {
	if _, err := Unmarshal([]byte(`{"version":99}`)); err == nil {
		t.Error("future version accepted")
	}
	if _, err := Unmarshal([]byte(`{}`)); err == nil {
		t.Error("missing version accepted")
	}
	if _, err := Unmarshal([]byte(`{bad`)); err == nil {
		t.Error("bad json accepted")
	}
	if _, err := Unmarshal([]byte(`{"version":1,"futureField":true}`)); err != nil {
		t.Errorf("unknown fields must be tolerated: %v", err)
	}
	if _, err := New(Photobook, "x", "nope"); err == nil {
		t.Error("unknown format accepted")
	}
	if _, err := New("poster", "x", "a4-portrait"); err == nil {
		t.Error("unknown type accepted")
	}
}

func TestVerifyAndRelink(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.jpg")
	b := filepath.Join(dir, "b.jpg")
	c := filepath.Join(dir, "c.jpg")
	_ = os.WriteFile(a, []byte("AAA"), 0o644)
	_ = os.WriteFile(b, []byte("BBB"), 0o644)
	_ = os.WriteFile(c, []byte("CCC"), 0o644)
	sa, _ := FileSHA256(a)
	sb, _ := FileSHA256(b)
	sc, _ := FileSHA256(c)
	p, _ := New(Photobook, "x", "a4-portrait")
	p.Photos = []PhotoRef{{Path: a, SHA256: sa}, {Path: b, SHA256: sb}, {Path: c, SHA256: sc}}

	_ = os.WriteFile(b, []byte("changed"), 0o644)
	moved := filepath.Join(dir, "moved", "c2.jpg")
	_ = os.MkdirAll(filepath.Dir(moved), 0o755)
	_ = os.Rename(c, moved)

	st := p.VerifyPhotos()
	if st[sa] != PhotoOK || st[sb] != PhotoChanged || st[sc] != PhotoMissing {
		t.Errorf("states=%v", st)
	}
	if PhotoMissing.String() != "missing" {
		t.Error("String")
	}
	n, err := p.Relink(dir)
	if err != nil || n != 1 || p.Photos[2].Path != moved {
		t.Errorf("relink n=%d err=%v path=%s", n, err, p.Photos[2].Path)
	}
}

func TestAddPhotosAndBursts(t *testing.T) {
	p, _ := New(Photobook, "x", "a4-portrait")
	a := &ingest.Photo{Path: "a", SHA256: "a", Score: 10}
	b := &ingest.Photo{Path: "b", SHA256: "b", Score: 5}
	if n := p.AddPhotos([]*ingest.Photo{a, b}); n != 2 {
		t.Fatal(n)
	}
	if n := p.AddPhotos([]*ingest.Photo{a}); n != 0 {
		t.Errorf("duplicate added: %d", n)
	}
	p.MarkBursts([]ingest.Burst{{Primary: a, Members: []*ingest.Photo{a, b}}})
	ra, _ := p.PhotoBySHA("a")
	rb, _ := p.PhotoBySHA("b")
	if ra.Hidden || !rb.Hidden || rb.BurstOf != "a" {
		t.Errorf("%+v %+v", ra, rb)
	}
	// Swap primary: b becomes primary, a hidden.
	p.MarkBursts([]ingest.Burst{{Primary: b, Members: []*ingest.Photo{b, a}}})
	if ra.Hidden || !rb.Hidden {
		// pointers may be invalidated only if slice grows; it did not
	}
	ra, _ = p.PhotoBySHA("a")
	rb, _ = p.PhotoBySHA("b")
	if !ra.Hidden || rb.Hidden {
		t.Errorf("swap failed %+v %+v", ra, rb)
	}
}

func TestHistoryUndoRedo(t *testing.T) {
	p := sampleBook(t)
	h := NewHistory(p, 3)
	rename := func(n string) func(*Project) error {
		return func(p *Project) error { p.Name = n; return nil }
	}
	if err := h.Edit("rename 1", rename("one")); err != nil {
		t.Fatal(err)
	}
	if err := h.Edit("rename 2", rename("two")); err != nil {
		t.Fatal(err)
	}
	if h.Project().Name != "two" || p.Name != "Urlaub" {
		t.Errorf("original must stay untouched: %q %q", h.Project().Name, p.Name)
	}
	if name, err := h.Undo(); err != nil || name != "rename 2" || h.Project().Name != "one" {
		t.Errorf("undo: %q %v %q", name, err, h.Project().Name)
	}
	if !h.CanRedo() {
		t.Error("redo expected")
	}
	if _, err := h.Redo(); err != nil || h.Project().Name != "two" {
		t.Error("redo failed")
	}
	// New edit after undo clears redo.
	_, _ = h.Undo()
	_ = h.Edit("rename 3", rename("three"))
	if h.CanRedo() {
		t.Error("redo not cleared")
	}
	// Failing edit leaves state unchanged and records nothing.
	before := h.Project()
	err := h.Edit("bad", func(p *Project) error { p.Name = "zzz"; return os.ErrInvalid })
	if err == nil || h.Project() != before || h.Project().Name != "three" {
		t.Error("failed edit leaked")
	}
	// No-op edits are skipped.
	n := len(h.undo)
	_ = h.Edit("noop", func(*Project) error { return nil })
	if len(h.undo) != n {
		t.Error("no-op recorded")
	}
	// Depth bound.
	for i := 0; i < 10; i++ {
		_ = h.Edit("e", rename(string(rune('a'+i))))
	}
	if len(h.undo) != 3 {
		t.Errorf("undo depth=%d want 3", len(h.undo))
	}
	for h.CanUndo() {
		_, _ = h.Undo()
	}
	if _, err := h.Undo(); err == nil {
		t.Error("expected error at bottom")
	}
	for h.CanRedo() {
		_, _ = h.Redo()
	}
	if _, err := h.Redo(); err == nil {
		t.Error("expected error at top")
	}
}

func TestEffectiveDPI(t *testing.T) {
	// 6000x4000 px into 297x210 mm: width limited => 4000px/210mm? cover uses max(mm/px)
	d := EffectiveDPI(6000, 4000, 297, 210, 1)
	want := 25.4 / (210.0 / 4000.0) // height binds on cover-fit? mm/px: 297/6000=0.0495, 210/4000=0.0525
	if d < want-0.5 || d > want+0.5 {
		t.Errorf("dpi=%v want %v", d, want)
	}
	if d2 := EffectiveDPI(6000, 4000, 297, 210, 2); d2 > d/2+0.5 || d2 < d/2-0.5 {
		t.Errorf("zoom 2 dpi=%v", d2)
	}
	if d3 := EffectiveDPI(6000, 4000, 297, 210, 0.5); d3 != d {
		t.Error("zoom<1 must clamp to 1")
	}
	if !(EffectiveDPI(0, 0, 1, 1, 1) > 1e9) {
		t.Error("degenerate")
	}
	for dpi, want := range map[float64]Severity{300: 0, 250: 0, 249: Warning, 180: Warning, 179.9: Error} {
		if got := DPISeverity(dpi); got != want {
			t.Errorf("DPISeverity(%v)=%v want %v", dpi, got, want)
		}
	}
}

func codes(r Report) map[string]int {
	m := map[string]int{}
	for _, i := range r.Issues {
		m[i.Code]++
	}
	return m
}

func TestPreflightCleanBook(t *testing.T) {
	r := Preflight(sampleBook(t))
	if !r.OK() || r.Warnings != 0 {
		t.Errorf("expected clean: %+v", r.Issues)
	}
}

func TestPreflightPhotoRules(t *testing.T) {
	p := sampleBook(t)
	p.Photos = append(p.Photos, PhotoRef{SHA256: "low", Width: 1200, Height: 800})
	p.Pages[0].Items = []Item{
		{Kind: ItemPhoto, Photo: "low", X: -3, Y: -3, W: 303, H: 216},           // low dpi error
		{Kind: ItemPhoto, Photo: "aa", X: 0, Y: 0, W: 100, H: 100},              // touches trim: left+top missing-bleed
		{Kind: ItemPhoto, Photo: "aa", X: -1, Y: 20, W: 100, H: 100},            // partial bleed left
		{Kind: ItemPhoto, Photo: "aa", X: -5, Y: 20, W: 100, H: 100},            // outside bleed
		{Kind: ItemPhoto, Photo: "zz", X: 20, Y: 20, W: 50, H: 50},              // missing photo
		{Kind: ItemPhoto, Photo: "aa", X: 20, Y: 20, W: 0, H: 50},               // bad frame
		{Kind: ItemPhoto, Photo: "aa", X: -3, Y: -3, W: 303, H: 216, Zoom: 1.2}, // fine
		{Kind: "sticker"},
	}
	r := Preflight(p)
	c := codes(r)
	if c["dpi"] < 1 || c["missing-bleed"] != 1 || c["partial-bleed"] != 1 || c["outside-bleed"] != 1 ||
		c["missing-photo"] != 1 || c["frame-size"] != 1 || c["item-kind"] != 1 {
		t.Errorf("codes=%v issues=%+v", c, r.Issues)
	}
	if r.OK() || r.Errors == 0 {
		t.Error("report must fail")
	}
	if Error.String() != "error" || Warning.String() != "warning" {
		t.Error("severity strings")
	}
}

func TestPreflightDPIBands(t *testing.T) {
	p := sampleBook(t)
	// Frame 100x100mm, image width px chosen to hit each band (square image).
	for _, tc := range []struct {
		px   int
		want string
	}{{600, "error"}, {800, "warning"}, {900, "warning"}, {1000, ""}, {1500, ""}} {
		p.Photos = []PhotoRef{{SHA256: "p", Width: tc.px, Height: tc.px}}
		p.Pages = []Page{{Items: []Item{{Kind: ItemPhoto, Photo: "p", X: 50, Y: 50, W: 100, H: 100}}}, {}}
		r := Preflight(p)
		dpi := float64(tc.px) / (100 / 25.4)
		got := ""
		for _, i := range r.Issues {
			if i.Code == "dpi" {
				got = i.Severity.String()
			}
		}
		if got != tc.want {
			t.Errorf("px=%d dpi=%.0f got %q want %q", tc.px, dpi, got, tc.want)
		}
	}
}

func TestPreflightTextRules(t *testing.T) {
	p := sampleBook(t)
	p.Pages = []Page{
		{Items: []Item{
			{Kind: ItemText, Text: "ok", X: 20, Y: 20, W: 100, H: 20}, // fine on right page (gutter left 10)
			{Kind: ItemText, Text: "gut", X: 7, Y: 20, W: 50, H: 20},  // inside 6..10 on right-hand page: gutter warning
			{Kind: ItemText, Text: "clip", X: 2, Y: 20, W: 50, H: 20}, // outside safe margin
			{Kind: ItemText, Text: "", X: 20, Y: 20, W: 50, H: 20},    // empty
		}},
		{Items: []Item{
			{Kind: ItemText, Text: "gut", X: 200, Y: 20, W: 90, H: 20}, // left-hand page: right edge 290 > 287
		}},
	}
	r := Preflight(p)
	c := codes(r)
	if c["gutter"] != 3 || c["text-clipping"] != 1 || c["empty-text"] != 1 {
		t.Errorf("codes=%v %+v", c, r.Issues)
	}
	// Layflat has no gutter rule.
	p.Binding = Layflat
	if c := codes(Preflight(p)); c["gutter"] != 0 {
		t.Errorf("layflat gutter=%d", c["gutter"])
	}
}

func TestPreflightPageCountAndCalendar(t *testing.T) {
	p := sampleBook(t)
	p.Pages = p.Pages[:1]
	if c := codes(Preflight(p)); c["page-count"] != 1 {
		t.Errorf("odd page count not flagged: %v", c)
	}
	cal, _ := New(Calendar, "c", "a4-portrait")
	cal.Pages = []Page{{Items: []Item{{Kind: ItemText, Text: "Jan", X: 20, Y: 10, W: 100, H: 10}}}}
	c := codes(Preflight(cal))
	if c["punch-zone"] != 1 || c["page-count"] != 1 {
		t.Errorf("calendar codes=%v", c)
	}
	bad := &Project{Format: "weird"}
	if r := Preflight(bad); r.Errors != 1 {
		t.Errorf("unknown format: %+v", r)
	}
}

func TestCloneIsDeep(t *testing.T) {
	p := sampleBook(t)
	c := p.Clone()
	c.Pages[0].Items[0].X = 99
	c.Photos[0].Path = "changed"
	if p.Pages[0].Items[0].X == 99 || p.Photos[0].Path == "changed" {
		t.Error("clone shares memory")
	}
}

func TestCoverCrop(t *testing.T) {
	// 3:2 landscape photo into a square frame: full height, 2/3 of width, centred.
	c := CoverCrop(3000, 2000, 100, 100, 1, 0, 0)
	if c.H != 1 || c.W < 0.666 || c.W > 0.667 || c.X < 0.166 || c.X > 0.167 || c.Y != 0 {
		t.Errorf("%+v", c)
	}
	// Focus fully right slides the window to the right edge.
	if c := CoverCrop(3000, 2000, 100, 100, 1, 0.5, 0); c.X+c.W < 0.9999 {
		t.Errorf("%+v", c)
	}
	// Portrait photo into landscape frame, zoom 2 halves the window.
	c = CoverCrop(2000, 3000, 200, 100, 2, 0, 0)
	if c.W != 0.5 || c.H < 0.1666 || c.H > 0.1667 {
		t.Errorf("%+v", c)
	}
	// Explicit crop wins; DPI uses the window.
	it := Item{W: 100, H: 100, Crop: &Crop{0, 0, 0.5, 0.5}}
	if got := it.ResolveCrop(3000, 2000); got != *it.Crop {
		t.Error("explicit crop ignored")
	}
	if d := CropDPI(3000, 2000, Crop{0, 0, 0.5, 1}, 100, 100); d < 380 || d > 382 { // 1500px/100mm
		t.Errorf("dpi %v", d)
	}
	if CoverCrop(0, 0, 1, 1, 1, 0, 0) != (Crop{0, 0, 1, 1}) {
		t.Error("degenerate")
	}
	// CropDPI agrees with EffectiveDPI for cover-fit.
	cc := CoverCrop(6000, 4000, 297, 210, 1.3, 0.1, -0.2)
	a, b := CropDPI(6000, 4000, cc, 297, 210), EffectiveDPI(6000, 4000, 297, 210, 1.3)
	if a < b-0.01 || a > b+0.01 {
		t.Errorf("CropDPI %v vs EffectiveDPI %v", a, b)
	}
}

func TestPreflightGutterEdgeNeedsNoBleed(t *testing.T) {
	p := sampleBook(t)
	p.Pages = []Page{
		// right-hand page: left edge on the trim line is the binding edge
		{Items: []Item{{Kind: ItemPhoto, Photo: "aa", X: 0, Y: -3, W: 300, H: 216}}},
		// left-hand page: right edge flush with trim is the binding edge
		{Items: []Item{{Kind: ItemPhoto, Photo: "aa", X: -3, Y: -3, W: 300, H: 216}}},
	}
	if r := Preflight(p); !r.OK() || r.Warnings != 0 {
		t.Errorf("gutter edges flagged: %+v", r.Issues)
	}
	// The outer edge on the trim line is still an error.
	p.Pages[0].Items[0].X, p.Pages[0].Items[0].W = 0, 297
	if c := codes(Preflight(p)); c["missing-bleed"] != 1 {
		t.Errorf("outer edge flush with trim should fail: %v", c)
	}
}

func TestCustomSizeAndPrintsType(t *testing.T) {
	p, err := New(Prints, "p", CustomFormat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.TrimSize(); err == nil {
		t.Error("custom without size must fail")
	}
	p.CustomSize = &Size{W: 100, H: 150}
	if s, err := p.TrimSize(); err != nil || s.W != 100 {
		t.Errorf("%v %v", s, err)
	}
	// Odd page counts are fine for prints.
	p.Photos = []PhotoRef{{SHA256: "a", Width: 3000, Height: 2000}}
	p.Pages = []Page{{Items: []Item{{Kind: ItemPhoto, Photo: "a", X: -2.5, Y: -2.5, W: 105, H: 155}}}}
	p.BleedMM = 2.5
	if r := Preflight(p); !r.OK() {
		t.Errorf("%+v", r.Issues)
	}
}

func TestPreflightWarnsWhenFocalPointInPunchZone(t *testing.T) {
	cal, _ := New(Calendar, "c", "a4-portrait")
	cal.Photos = []PhotoRef{
		{SHA256: "hi", Width: 6000, Height: 4000, FocusY: -0.45}, // focus near the top edge
		{SHA256: "mid", Width: 6000, Height: 4000},
	}
	full := func(sha string) Item {
		return Item{Kind: ItemPhoto, Photo: sha, X: -3, Y: -3, W: 216, H: 160, Zoom: 1, FocusY: -0.45}
	}
	cal.Pages = make([]Page, 12)
	cal.Pages[0] = Page{Items: []Item{full("hi")}}
	cal.Pages[1] = Page{Items: []Item{full("mid")}}
	r := Preflight(cal)
	n := 0
	for _, i := range r.Issues {
		if i.Code == "punch-focal" {
			n++
			if i.Page != 0 || i.Severity != Warning {
				t.Errorf("%+v", i)
			}
		}
	}
	if n != 1 || !r.OK() {
		t.Errorf("punch-focal warnings=%d ok=%v issues=%+v", n, r.OK(), r.Issues)
	}
}

func TestSaveResolvesRelativeWorkingDirectoryPaths(t *testing.T) {
	root := t.TempDir()
	photos := filepath.Join(root, "photos")
	proj := filepath.Join(root, "out")
	os.MkdirAll(photos, 0o755)
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(photos, "a.jpg"), []byte("x"), 0o644)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	p, _ := New(Photobook, "x", "a4-portrait")
	p.Photos = []PhotoRef{{Path: "photos/a.jpg", SHA256: "aa"}} // relative to the working directory
	file := filepath.Join("out", "p.fpress.json")
	if err := Save(file, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(wd); err != nil {
		t.Fatal(err)
	}
	got, err := Load(filepath.Join(proj, "p.fpress.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(filepath.Join(photos, "a.jpg")); func() string { g, _ := filepath.EvalSymlinks(got.Photos[0].Path); return g }() != want {
		t.Errorf("path after reload %q does not point at %q", got.Photos[0].Path, want)
	}
}

func TestHistoryCoalescesKeyedEdits(t *testing.T) {
	p := sampleBook(t)
	h := NewHistory(p, 0)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	set := func(n string) func(*Project) error { return func(p *Project) error { p.Name = n; return nil } }
	_ = h.EditKeyed("zoom", "zoom:0:0", t0, time.Second, set("a"))
	_ = h.EditKeyed("zoom", "zoom:0:0", t0.Add(500*time.Millisecond), time.Second, set("b"))
	_ = h.EditKeyed("zoom", "zoom:0:0", t0.Add(900*time.Millisecond), time.Second, set("c")) // window slides with each edit
	if len(h.undo) != 1 || h.Project().Name != "c" {
		t.Fatalf("expected one coalesced step, have %d (%q)", len(h.undo), h.Project().Name)
	}
	// A different key, or a pause, starts a new step.
	_ = h.EditKeyed("zoom", "zoom:0:1", t0.Add(time.Second), time.Second, set("d"))
	_ = h.EditKeyed("zoom", "zoom:0:1", t0.Add(5*time.Second), time.Second, set("e"))
	if len(h.undo) != 3 {
		t.Fatalf("steps=%d want 3", len(h.undo))
	}
	// Undo reverts a whole coalesced gesture to the state before it began.
	_, _ = h.Undo()
	_, _ = h.Undo()
	if h.Project().Name != "c" {
		t.Errorf("after two undos %q", h.Project().Name)
	}
	_, _ = h.Undo()
	if h.Project().Name != "Urlaub" {
		t.Errorf("full undo %q", h.Project().Name)
	}
	// After undo the next keyed edit must not merge into an older step.
	_ = h.EditKeyed("zoom", "zoom:0:0", t0, time.Hour, set("x"))
	if len(h.undo) != 1 || !h.CanUndo() {
		t.Error("post-undo edit must be a fresh step")
	}
	// Plain Edit never coalesces.
	_ = h.Edit("a", set("y"))
	_ = h.Edit("b", set("z"))
	if len(h.undo) != 3 {
		t.Errorf("plain edits merged: %d", len(h.undo))
	}
}
