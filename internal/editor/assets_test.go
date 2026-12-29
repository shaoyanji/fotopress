package editor

import (
	"fmt"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/project"
)

func TestAssetFilters(t *testing.T) {
	e := bookEditor(t)
	e.edit("setup", func(p *project.Project) error {
		p.Photos[5].Hidden, p.Photos[5].BurstOf = true, "sha004"
		p.Photos[4].Score = 100 // clear best shot
		return nil
	})
	names := func(as []Asset) (s []string) {
		for _, a := range as {
			s = append(s, a.Ref.SHA256)
		}
		return
	}
	e.SetFilter(FilterAll)
	if got := names(e.Assets()); len(got) != 7 { // 8 minus the hidden one
		t.Errorf("all: %v", got)
	}
	e.SetFilter(FilterUnused)
	got := names(e.Assets())
	for _, g := range got {
		if g == "sha000" || g == "sha001" || g == "sha002" || g == "sha003" || g == "sha005" {
			t.Errorf("unused list contains %s", g)
		}
	}
	if len(got) != 3 { // sha004, sha006, sha007
		t.Errorf("unused: %v", got)
	}
	e.SetFilter(FilterBest)
	best := names(e.Assets())
	if len(best) == 0 || len(best) > 4 {
		t.Errorf("best: %v", best)
	}
	found := false
	for _, b := range best {
		found = found || b == "sha004"
	}
	if !found {
		t.Errorf("burst winner missing from best shots: %v", best)
	}
	e.SetFilter(FilterDuplicates)
	if got := names(e.Assets()); len(got) != 1 || got[0] != "sha005" {
		t.Errorf("duplicates: %v", got)
	}
	// Name and date filters.
	e.SetFilter(FilterAll)
	e.SetQuery("003")
	if got := names(e.Assets()); len(got) != 1 || got[0] != "sha003" {
		t.Errorf("name query: %v", got)
	}
	e.SetQuery("2026-06-01 10:02")
	if got := names(e.Assets()); len(got) != 1 || got[0] != "sha002" {
		t.Errorf("date query: %v", got)
	}
	e.SetQuery("2027")
	if got := names(e.Assets()); len(got) != 0 {
		t.Errorf("no match expected: %v", got)
	}
	e.SetQuery("")
	as := e.Assets()
	for i := 1; i < len(as); i++ {
		if as[i].Ref.Taken.Before(as[i-1].Ref.Taken) {
			t.Fatal("tray must be ordered by capture time")
		}
	}
	for _, a := range as {
		if a.Ref.SHA256 == "sha000" && !a.Used || a.Ref.SHA256 == "sha007" && a.Used {
			t.Errorf("used flag wrong for %s", a.Ref.SHA256)
		}
	}
}

func TestSwapDuplicate(t *testing.T) {
	e := bookEditor(t)
	e.edit("setup", func(p *project.Project) error {
		// sha000 is the primary shown on page 0; sha006 and sha007 are hidden alternatives.
		p.Photos[6].Hidden, p.Photos[6].BurstOf = true, "sha000"
		p.Photos[7].Hidden, p.Photos[7].BurstOf = true, "sha000"
		return nil
	})
	if err := e.SwapDuplicate("sha006"); err != nil {
		t.Fatal(err)
	}
	p := e.Project()
	r0, _ := p.PhotoBySHA("sha000")
	r6, _ := p.PhotoBySHA("sha006")
	r7, _ := p.PhotoBySHA("sha007")
	if r6.Hidden || r6.BurstOf != "" || !r0.Hidden || r0.BurstOf != "sha006" || r7.BurstOf != "sha006" || !r7.Hidden {
		t.Errorf("roles: %+v %+v %+v", r0, r6, r7)
	}
	if marker(e, 0) != "sha006" {
		t.Errorf("the frame should show the new primary, shows %s", marker(e, 0))
	}
	// Calling it on a primary cycles to an alternative.
	if err := e.SwapDuplicate("sha006"); err != nil {
		t.Fatal(err)
	}
	if marker(e, 0) == "sha006" {
		t.Error("cycling did not change the shown photo")
	}
	if e.SwapDuplicate("sha003") == nil || e.SwapDuplicate("nope") == nil {
		t.Error("photos without duplicates must be rejected")
	}
	// One undo reverts one swap.
	e.Undo()
	if marker(e, 0) != "sha006" {
		t.Error("undo")
	}
}

func TestDropSwapAndDropAsset(t *testing.T) {
	e := bookEditor(t)
	// Swap the two frames of page 1: sha001 <-> sha002.
	if err := e.DropSwap(1, 0, 1, 200, 20); err != nil {
		t.Fatal(err)
	}
	it := e.Project().Pages[1].Items
	if it[0].Photo != "sha002" || it[1].Photo != "sha001" {
		t.Errorf("%s %s", it[0].Photo, it[1].Photo)
	}
	// Swap across pages (1 -> 2).
	if err := e.DropSwap(1, 0, 2, 30, 20); err != nil {
		t.Fatal(err)
	}
	if e.Project().Pages[1].Items[0].Photo != "sha003" || e.Project().Pages[2].Items[0].Photo != "sha002" {
		t.Error("cross-page swap")
	}
	// Dropping on empty space or on itself does nothing.
	v := e.Version()
	e.DropSwap(1, 0, 1, 145, 20)
	e.DropSwap(1, 0, 1, 20, 20)
	if e.Version() != v {
		t.Error("no-op drops must not create history")
	}
	// Swapping resets zoom.
	e.ZoomAt(2, 0, 50, 50, 2)
	e.DropSwap(2, 0, 1, 20, 20)
	if z := e.Project().Pages[1].Items[0].Zoom; z != 1 {
		t.Errorf("zoom after swap %v", z)
	}
	// Tray photo into an existing frame.
	if err := e.DropAsset("sha007", 1, 20, 20); err != nil {
		t.Fatal(err)
	}
	if e.Project().Pages[1].Items[0].Photo != "sha007" {
		t.Error("asset not placed")
	}
	// Onto an empty page: a frame filling the usable area is created.
	if err := e.DropAsset("sha006", 3, 50, 50); err != nil {
		t.Fatal(err)
	}
	pg := e.Project().Pages[3].Items
	if len(pg) != 1 || pg[0].Photo != "sha006" || pg[0].W < 200 {
		t.Errorf("%+v", pg)
	}
	// Onto a page that has frames but missing them: refused.
	if e.DropAsset("sha006", 1, 145, 20) == nil {
		t.Error("miss accepted")
	}
	if e.DropAsset("ghost", 1, 20, 20) == nil || e.DropAsset("sha006", 99, 0, 0) == nil {
		t.Error("bad arguments accepted")
	}
	if r := e.Preflight(); r.Errors != 0 {
		t.Errorf("preflight %+v", r.Issues)
	}
}

func TestTextLayers(t *testing.T) {
	e := bookEditor(t)
	idx, err := e.AddText(3, 20, 30)
	if err != nil {
		t.Fatal(err)
	}
	if pg, it, ok := e.Selected(); !ok || pg != 3 || it != idx {
		t.Error("new text should be selected")
	}
	err = e.SetText(3, idx, TextStyle{Text: "Südtirol – März", SizePt: 500, Tracking: 99, Align: "diagonal", Opacity: 7, Shadow: true, Color: "#112233", Font: "sans-bold"})
	if err != nil {
		t.Fatal(err)
	}
	it := e.Project().Pages[3].Items[idx]
	if it.Text != "Südtirol – März" || it.SizePt != 200 || it.Tracking != 50 || it.Align != "" || it.Opacity != 1 || !it.Shadow || it.Color != "#112233" || it.Font != "sans-bold" {
		t.Errorf("%+v", it)
	}
	if e.SetText(3, idx, TextStyle{Text: "x", Font: "comic"}) == nil || e.SetText(3, idx, TextStyle{Text: "a\x00b"}) == nil {
		t.Error("invalid text style accepted")
	}
	if e.SetText(1, 0, TextStyle{Text: "x"}) == nil {
		t.Error("photo frame treated as text")
	}
	// Text outside the safe margin shows up in preflight.
	e.SetFrame(3, idx, 1, 1, 60, 10)
	found := false
	for _, i := range e.Preflight().Issues {
		found = found || i.Code == "text-clipping"
	}
	if !found {
		t.Error("preflight should flag clipped text")
	}
	if _, err := e.AddText(40, 0, 0); err == nil {
		t.Error("bad page")
	}
}

func putProxy(t *testing.T, e *Editor, sha string, img image.Image) {
	t.Helper()
	if err := e.env.Cache.StoreImage(sha, img); err != nil {
		t.Fatal(err)
	}
}

func TestEyedropperSamplesProxyAndAppliesColours(t *testing.T) {
	e := bookEditor(t)
	// 1600x1067 proxy: left half red, right half blue.
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 1067))
	for y := 0; y < 1067; y++ {
		for x := 0; x < 1600; x++ {
			if x < 800 {
				img.SetNRGBA(x, y, color.NRGBA{250, 10, 10, 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{10, 10, 250, 255})
			}
		}
	}
	putProxy(t, e, "sha000", img)
	// Frame (20,10,100,80) cover-fits a 3:2 photo: the visible window is 83% wide, centred,
	// so the left edge of the frame samples x = 0.083 of the image (red) and the right edge x = 0.917 (blue).
	s, ok := e.SampleAt(0, 25, 50)
	if !ok || s.Source != "photo" || !hexNear(s.Hex, "#fa0a0a") {
		t.Errorf("left sample %+v ok=%v", s, ok)
	}
	if s, _ = e.SampleAt(0, 115, 50); !hexNear(s.Hex, "#0a0afa") {
		t.Errorf("right sample %+v", s)
	}
	// Zooming changes which pixel is under the cursor.
	e.ZoomAt(0, 0, 25, 50, 4)
	if s, _ = e.SampleAt(0, 115, 50); !hexNear(s.Hex, "#fa0a0a") {
		t.Errorf("after zoom the right edge shows the red half: %+v", s)
	}
	// Outside every frame: the page background.
	if s, ok = e.SampleAt(0, 200, 150); !ok || s.Source != "background" || s.Hex != "#ffffff" {
		t.Errorf("background sample %+v", s)
	}
	// Missing proxy: not ready; loading is attempted (file does not exist -> failure recorded).
	if _, ok := e.SampleAt(1, 20, 20); ok {
		t.Error("sample without a cached proxy")
	}
	e.Wait()
	if e.ImageError("sha001") == nil {
		t.Error("load failure should be recorded")
	}
	// Apply to the page background and to a text colour.
	if err := e.ApplyColor(0, TargetPageBackground, "#AABBCC"); err != nil || e.PageBackground(0) != "#aabbcc" {
		t.Errorf("background %q %v", e.PageBackground(0), err)
	}
	idx, _ := e.AddText(0, 130, 30)
	e.SetEyedropper(true)
	if !e.Eyedropper() {
		t.Fatal("eyedropper off")
	}
	if _, err := e.PickColor(0, 25, 50, TargetItemColor); err != nil {
		t.Fatal(err)
	}
	if e.Eyedropper() {
		t.Error("tool should switch off after a pick")
	}
	if c := e.Project().Pages[0].Items[idx].Color; !hexNear(c, "#fa0a0a") {
		t.Errorf("text colour %q", c)
	}
	// Border colour on a photo frame.
	e.Select(0, 0)
	if _, err := e.PickColor(0, 115, 50, TargetItemBorder); err != nil {
		t.Fatal(err)
	}
	if it := e.Project().Pages[0].Items[0]; it.BorderColor == "" || it.BorderMM <= 0 {
		t.Errorf("border %+v", it)
	}
	e.ClearSelection()
	if e.ApplyColor(0, TargetItemColor, "#fff") == nil {
		t.Error("colouring without a selection accepted")
	}
}

func (e *Editor) ClearSelection() { e.Select(0, -1) }

func TestThumbnailsLoadInBackground(t *testing.T) {
	dir := writePhotos(t, 3)
	e := bookEditor(t)
	e.edit("paths", func(p *project.Project) error { p.Photos = nil; return nil })
	var notified int
	e.env.Notify = func() { notified++ }
	// Register real files.
	e.AutoBuild([]string{dir})
	e.Wait()
	if e.Build().Phase != PhaseDone {
		t.Fatalf("build: %+v", e.Build())
	}
	for _, a := range e.Assets() {
		if _, ok := e.Thumb(a.Ref.SHA256); !ok {
			t.Errorf("thumb of %s not ready after the build stored it", a.Name)
		}
	}
	// A photo whose thumbnail is missing is loaded on demand.
	sha := e.Project().Photos[0].SHA256
	e.env.Cache.Put("thumb-"+sha, []byte("garbage")) // corrupt entry => treated as a miss after decode failure
	e.images = newImageStore()
	e.env.Cache = freshCache(t)
	if _, ok := e.Thumb(sha); ok {
		t.Fatal("empty cache should miss")
	}
	if e.ThumbsPending() != 1 {
		t.Errorf("pending %d", e.ThumbsPending())
	}
	e.Wait()
	img, ok := e.Thumb(sha)
	if !ok || img.Bounds().Dx() > 320 || img.Bounds().Dy() > 320 {
		t.Errorf("thumb %v %v", ok, img)
	}
	if px, ok := e.Proxy(sha); !ok || px.Bounds().Dx() < 320 {
		t.Error("proxy missing")
	}
	if notified == 0 {
		t.Error("Notify was never called")
	}
	_ = time.Second
}

// hexNear compares colours with a tolerance for JPEG round trips.
func hexNear(a, b string) bool {
	var ar, ag, ab, br, bg, bb int
	if _, err := fmt.Sscanf(a, "#%02x%02x%02x", &ar, &ag, &ab); err != nil {
		return false
	}
	if _, err := fmt.Sscanf(b, "#%02x%02x%02x", &br, &bg, &bb); err != nil {
		return false
	}
	d := func(x, y int) int {
		if x > y {
			return x - y
		}
		return y - x
	}
	return d(ar, br) <= 6 && d(ag, bg) <= 6 && d(ab, bb) <= 6
}
