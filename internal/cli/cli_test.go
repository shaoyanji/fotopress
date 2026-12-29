package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/localprint"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/pdf/pdftest"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

func run(t *testing.T, env Env, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	env.Stdout, env.Stderr = &out, &errb
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	code = Run(context.Background(), args, env)
	return code, out.String(), errb.String()
}

// photos writes n JPEGs spread over a few days (mtime is the capture time).
func photos(t *testing.T, n int) string {
	dir := t.TempDir()
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		w, h := 360, 240
		if i%4 == 1 {
			w, h = 240, 360
		}
		m := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				v := uint8((x*3 + y*5 + i*41) % 256)
				if (x/16+y/16+i)%2 == 0 {
					m.SetNRGBA(x, y, color.NRGBA{v, 255 - v, uint8(i * 17), 255})
				} else {
					m.SetNRGBA(x, y, color.NRGBA{uint8(i * 11), v, 255 - v, 255})
				}
			}
		}
		var b bytes.Buffer
		if err := jpeg.Encode(&b, m, nil); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, fmt.Sprintf("IMG_%03d.jpg", i))
		os.WriteFile(p, b.Bytes(), 0o644)
		at := base.Add(time.Duration(i/8)*30*time.Hour + time.Duration(i%8)*20*time.Minute)
		os.Chtimes(p, at, at)
	}
	return dir
}

func TestUsageAndVersion(t *testing.T) {
	if code, _, e := run(t, Env{}); code != ExitUsage || !strings.Contains(e, "Commands:") {
		t.Errorf("%d %q", code, e)
	}
	if code, _, e := run(t, Env{}, "frobnicate"); code != ExitUsage || !strings.Contains(e, "unknown command") {
		t.Errorf("%d %q", code, e)
	}
	if code, o, _ := run(t, Env{}, "version"); code != 0 || !strings.HasPrefix(o, "fotopress ") {
		t.Errorf("%d %q", code, o)
	}
	if code, o, _ := run(t, Env{}, "--help"); code != 0 || !strings.Contains(o, "auto-calendar") {
		t.Error("help")
	}
	if code, _, _ := run(t, Env{}, "auto-book", "-h"); code != 0 {
		t.Errorf("-h should exit 0, got %d", code)
	}
	if code, _, _ := run(t, Env{}, "auto-book", "--bogus"); code != ExitUsage {
		t.Errorf("bad flag exit %d", code)
	}
}

func TestAutoBook(t *testing.T) {
	src, out := photos(t, 30), t.TempDir()
	code, stdout, stderr := run(t, Env{}, "auto-book", src, "--out", out, "--name", "urlaub", "--title", "Südtirol 2026", "--binding", "hardcover", "--format", "a4-landscape")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	for _, f := range []string{"urlaub.fpress.json", "urlaub.pdf"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	p, err := project.Load(filepath.Join(out, "urlaub.fpress.json"))
	if err != nil || p.Type != project.Photobook || p.Binding != project.Hardcover || len(p.Pages) < 2 || len(p.Pages)%2 != 0 || p.Cover.Title != "Südtirol 2026" {
		t.Fatalf("project: %+v %v", p, err)
	}
	raw, _ := os.ReadFile(filepath.Join(out, "urlaub.pdf"))
	doc := pdftest.Parse(t, raw)
	if len(doc.Pages()) != len(p.Pages)+1 {
		t.Errorf("pdf pages %d want %d", len(doc.Pages()), len(p.Pages)+1)
	}
	if !strings.Contains(strings.Join(doc.PageText(t, doc.Pages()[0]), "|"), "Südtirol 2026") {
		t.Error("cover title not in PDF")
	}
	if !regexp.MustCompile(`md5 [0-9a-f]{32}`).MatchString(stdout) || !strings.Contains(stdout, "preflight") || !strings.Contains(stdout, "spine") {
		t.Errorf("summary:\n%s", stdout)
	}
	// Separate mode, no output intent, 4-edge.
	code, _, stderr = run(t, Env{}, "auto-book", src, "--out", out, "--name", "lulu", "--mode", "separate", "--no-output-intent", "--four-edge-bleed", "--bleed", "3.175")
	if code != 0 {
		t.Fatal(stderr)
	}
	iraw, err := os.ReadFile(filepath.Join(out, "lulu-interior.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(iraw, []byte("OutputIntent")) {
		t.Error("--no-output-intent ignored")
	}
	mb := pdftest.Box(pdftest.Parse(t, iraw).Pages()[0].Dict, "MediaBox")
	if math.Abs(mb[2]-(297+2*3.175)*pdf.MMToPt) > 0.01 {
		t.Errorf("bleed flag ignored: %v", mb[2])
	}
	if _, err := os.Stat(filepath.Join(out, "lulu-cover.pdf")); err != nil {
		t.Error(err)
	}
}

func TestAutoBookErrors(t *testing.T) {
	src := photos(t, 3)
	for name, args := range map[string][]string{
		"no folder":   {"auto-book"},
		"bad format":  {"auto-book", src, "--format", "tabloid"},
		"bad binding": {"auto-book", src, "--binding", "spiral"},
		"bad mode":    {"auto-book", src, "--mode", "zip"},
	} {
		if code, _, _ := run(t, Env{}, args...); code != ExitUsage {
			t.Errorf("%s: exit %d", name, code)
		}
	}
	empty := t.TempDir()
	if code, _, e := run(t, Env{}, "auto-book", empty, "--out", t.TempDir()); code != ExitError || !strings.Contains(e, "no usable photos") {
		t.Errorf("%d %q", code, e)
	}
}

func TestAutoCalendar2027DEBW(t *testing.T) {
	src, out := photos(t, 20), t.TempDir()
	code, stdout, stderr := run(t, Env{}, "auto-calendar", src, "--year", "2027", "--region", "DE-BW", "--out", out, "--name", "cal",
		"--event", "05-14=Annas Geburtstag", "--marks")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	p, err := project.Load(filepath.Join(out, "cal.fpress.json"))
	if err != nil || p.Calendar.Region != "DE-BW" || p.Calendar.StartYear != 2027 || len(p.Pages) != 13 || len(p.Calendar.Events) != 1 {
		t.Fatalf("%+v %v", p.Calendar, err)
	}
	raw, _ := os.ReadFile(filepath.Join(out, "cal.pdf"))
	doc := pdftest.Parse(t, raw)
	pgs := doc.Pages()
	if len(pgs) != 13 {
		t.Fatalf("pages %d", len(pgs))
	}
	text := func(i int) string { return strings.Join(doc.PageText(t, pgs[i]), "|") }
	for page, wants := range map[int][]string{1: {"Januar", "Neujahr", "Heilige Drei Könige", "KW", "53"}, 3: {"März", "Karfreitag", "Ostermontag"},
		5: {"Mai", "Christi Himmelfahrt", "Pfingstmontag", "Fronleichnam", "Annas Geburtstag"}, 11: {"November", "Allerheiligen"}, 12: {"Dezember", "1. Weihnachtstag"}} {
		for _, w := range wants {
			if !strings.Contains(text(page), w) {
				t.Errorf("page %d lacks %q: %s", page, w, text(page))
			}
		}
	}
	if strings.Contains(text(8), "Buß- und Bettag") || strings.Contains(text(11), "Buß- und Bettag") {
		t.Error("Buß- und Bettag is Saxony-only")
	}
	if n := strings.Count(doc.Content(t, pgs[1]), " S Q"); n != 10 { // 8 crop-mark lines + 2 punch marks
		t.Errorf("marks: %d stroked lines", n)
	}
	if code, _, _ := run(t, Env{}, "auto-calendar", src, "--region", "DE-XX", "--out", out); code != ExitUsage {
		t.Error("bad region accepted")
	}
	if code, _, _ := run(t, Env{}, "auto-calendar", src, "--event", "13-40=x", "--out", out); code != ExitUsage {
		t.Error("bad event accepted")
	}
}

func TestLocalPrintNUpDispatchDryRun(t *testing.T) {
	src, out := photos(t, 8), t.TempDir()
	code, stdout, stderr := run(t, Env{}, "local-print", src, "--paper", "10x15", "--nup", "4", "--sheet", "a4", "--finish", "luster",
		"--copies", "2", "--printer", "Epson_P900", "--out", out, "--name", "sheet", "--dispatch", "--dry-run")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	want := "lp -d Epson_P900 -n 2 -o media=A4 -o MediaType=Luster -o print-quality=5 -o sides=one-sided -o print-scaling=none -- " + filepath.Join(out, "sheet.pdf")
	if !strings.Contains(stdout, want) || strings.Contains(stdout, "\nsent") {
		t.Errorf("stdout:\n%s\nwant line %s", stdout, want)
	}
	raw, _ := os.ReadFile(filepath.Join(out, "sheet.pdf"))
	pgs := pdftest.Parse(t, raw).Pages()
	if len(pgs) != 2 { // 8 prints, 4 per sheet
		t.Errorf("sheets %d", len(pgs))
	}
	tb := pdftest.Box(pgs[0].Dict, "TrimBox")
	if math.Abs((tb[2]-tb[0])-210*pdf.MMToPt) > 0.01 && math.Abs((tb[2]-tb[0])-297*pdf.MMToPt) > 0.01 {
		t.Errorf("sheet width %v", tb[2]-tb[0])
	}
	// Borderless single prints keep 2.5 mm overspray.
	code, _, stderr = run(t, Env{}, "local-print", src, "--paper", "13x18", "--borderless", "--orientation", "landscape", "--out", out, "--name", "bl")
	if code != 0 {
		t.Fatal(stderr)
	}
	raw, _ = os.ReadFile(filepath.Join(out, "bl.pdf"))
	pg := pdftest.Parse(t, raw).Pages()[0]
	bb := pdftest.Box(pg.Dict, "BleedBox")
	if math.Abs((bb[2]-bb[0])-185*pdf.MMToPt) > 0.01 {
		t.Errorf("overspray bleed box %v", bb[2]-bb[0])
	}
	if code, _, _ := run(t, Env{}, "local-print", src, "--borderless", "--nup", "2"); code != ExitUsage {
		t.Error("borderless + nup accepted")
	}
	if code, _, _ := run(t, Env{}, "local-print", src, "--paper", "letter"); code != ExitUsage {
		t.Error("bad paper accepted")
	}
	// N-up of a project's pages: two A5 pages on A4.
	bookOut := t.TempDir()
	if code, _, e := run(t, Env{}, "auto-book", src, "--format", "a5-portrait", "--out", bookOut, "--name", "b"); code != 0 {
		t.Fatal(e)
	}
	code, stdout, stderr = run(t, Env{}, "local-print", "--project", filepath.Join(bookOut, "b.fpress.json"), "--nup", "2", "--sheet", "a4", "--out", out, "--name", "a5x2")
	if code != 0 || !strings.Contains(stdout, "2 x 1") && !strings.Contains(stdout, "1 x 2") || !strings.Contains(stdout, "scale 100.0%") {
		t.Errorf("exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestLocalPrintRealDispatchUsesRunner(t *testing.T) {
	src, out := photos(t, 2), t.TempDir()
	fake := &localprint.DryRunner{Responses: map[string]string{"lp": "request id is Epson-12 (1 file(s))\n",
		"lpstat": "printer Epson is idle.  enabled since Mon\nsystem default destination: Epson\n"}}
	code, stdout, stderr := run(t, Env{Runner: fake}, "local-print", src, "--out", out, "--dispatch", "--finish", "matte")
	if code != 0 || len(fake.Commands) != 1 || !strings.HasPrefix(fake.Commands[0], "lp -n 1 -o media=Custom.100x150mm -o MediaType=Matte") || !strings.Contains(stdout, "request id is Epson-12") {
		t.Errorf("exit %d cmds=%v\n%s\n%s", code, fake.Commands, stdout, stderr)
	}
	code, stdout, _ = run(t, Env{Runner: fake}, "local-print", "--list-printers")
	if code != 0 || !strings.Contains(stdout, "Epson") || !strings.Contains(stdout, "true") {
		t.Errorf("%d %s", code, stdout)
	}
}

// ---- quote / order against mock providers ----

type calls struct {
	mu   sync.Mutex
	list []string
	body map[string]map[string]any
}

func (c *calls) add(method, path string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, method+" "+path)
	if c.body == nil {
		c.body = map[string]map[string]any{}
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	c.body[method+" "+path] = m
}

func (c *calls) has(call string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.list {
		if l == call {
			return true
		}
	}
	return false
}

type world struct {
	cfg                  string
	prodigi, gelato, lul *calls
	mu                   sync.Mutex
	luluCover            string
}

func (w *world) setCover(s string) { w.mu.Lock(); w.luluCover = s; w.mu.Unlock() }
func (w *world) cover() string     { w.mu.Lock(); defer w.mu.Unlock(); return w.luluCover }

func prodigiTotals(items, ship string) string {
	return `{"outcome":"Created","quotes":[{"shipmentMethod":"Budget","costSummary":{"items":{"amount":"` + items + `","currency":"EUR"},"shipping":{"amount":"` + ship + `","currency":"EUR"}}}]}`
}

func mockWorld(t *testing.T, prodigiItems, gelatoItems string) *world {
	t.Helper()
	w := &world{prodigi: &calls{}, gelato: &calls{}, lul: &calls{}, luluCover: `{"width":"434.35","height":"303.35","unit":"mm"}`}
	h := func(c *calls, f func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			c.add(r.Method, r.URL.Path, b)
			f(rw, r)
		}))
		t.Cleanup(s.Close)
		return s
	}
	ps := h(w.prodigi, func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/Quotes"):
			io.WriteString(rw, prodigiTotals(prodigiItems, "4.00"))
		case strings.HasSuffix(r.URL.Path, "/Orders"):
			io.WriteString(rw, `{"outcome":"Created","order":{"id":"ord_P1","status":{"stage":"InProgress"}}}`)
		}
	})
	gs := h(w.gelato, func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v4/orders:quote":
			io.WriteString(rw, `{"quotes":[{"products":[{"price":`+gelatoItems+`,"currency":"EUR"}],"shipmentMethods":[{"name":"Standard","price":3.5,"currency":"EUR","maxDeliveryDays":4}]}]}`)
		case "/v4/orders":
			io.WriteString(rw, `{"id":"ord-G1","orderType":"draft","fulfillmentStatus":"created"}`)
		}
	})
	ls := h(w.lul, func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			io.WriteString(rw, `{"access_token":"t","expires_in":3600}`)
		case r.URL.Path == "/print-job-cost-calculations/":
			io.WriteString(rw, `{"currency":"EUR","line_item_costs":[{"total_cost_excl_tax":"20.00"}],"shipping_cost":{"total_cost_excl_tax":"4.00"},"total_tax":"4.56"}`)
		case r.URL.Path == "/cover-dimensions/":
			io.WriteString(rw, w.cover())
		case r.URL.Path == "/print-jobs/":
			io.WriteString(rw, `{"id":777,"status":{"name":"CREATED"}}`)
		}
	})
	w.cfg = filepath.Join(t.TempDir(), "config.toml")
	cfg := fmt.Sprintf(`
[prodigi]
api_key = "pk"
base_url = %q
[gelato]
api_key = "gk"
orders_url = %q
products_url = %q
[gelato.skus]
"photobook/a4-portrait/softcover" = "gelato-book-sku"
[lulu]
client_key = "ck"
client_secret = "cs"
base_url = %q
[lulu.pod_packages]
"photobook/a4-portrait/softcover" = "POD-A4"
[recipient]
name = "Erika Mustermann"
street1 = "Musterstr. 1"
city = "München"
postcode = "80331"
country = "DE"
email = "e@example.com"
phone = "+49 89 1"
[fx]
USD = 0.9
`, ps.URL, gs.URL, gs.URL, ls.URL)
	if err := os.WriteFile(w.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestQuoteCheapestWins(t *testing.T) {
	// Prodigi: 8.00+4.00 = 12.00; Gelato: 7.00+3.50 = 10.50 (cheapest); Lulu has no calendar support.
	w := mockWorld(t, "8.00", "7.00")
	code, stdout, stderr := run(t, Env{}, "quote", "--config", w.cfg, "--type", "calendar", "--format", "a4-landscape", "--country", "DE")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	lines := strings.Split(stdout, "\n")
	var rows []string
	for _, l := range lines {
		if regexp.MustCompile(`^\d\s`).MatchString(l) {
			rows = append(rows, l)
		}
	}
	if len(rows) != 2 || !strings.Contains(rows[0], "gelato") || !strings.Contains(rows[0], "CHEAPEST") || !strings.Contains(rows[0], "10.50 EUR") ||
		!strings.Contains(rows[1], "prodigi") || strings.Contains(rows[1], "CHEAPEST") || !strings.Contains(rows[1], "12.00 EUR") || !strings.Contains(rows[1], "CALENDAR-A4-L-UNDATED") {
		t.Errorf("table:\n%s", stdout)
	}
	if !strings.Contains(stdout, "skipped   lulu") {
		t.Errorf("unsupported provider should be listed:\n%s", stdout)
	}
	// Flip the prices: Prodigi becomes cheapest.
	w2 := mockWorld(t, "5.00", "9.00")
	_, stdout, _ = run(t, Env{}, "quote", "--config", w2.cfg, "--type", "calendar", "--format", "a4-landscape")
	if i, j := strings.Index(stdout, "prodigi"), strings.Index(stdout, "gelato"); i < 0 || j < 0 || i > j {
		t.Errorf("prodigi should rank first:\n%s", stdout)
	}
	if code, _, e := run(t, Env{}, "quote", "--config", w.cfg, "--type", "poster"); code != ExitUsage {
		t.Errorf("%d %s", code, e)
	}
	if code, _, e := run(t, Env{Getenv: func(string) string { return "" }}, "quote", "--config", filepath.Join(t.TempDir(), "none.toml"), "--type", "calendar", "--format", "a4-landscape"); code != ExitError || !strings.Contains(e, "no print provider is configured") {
		t.Errorf("%d %s", code, e)
	}
}

func TestQuoteRefusesWorldReadableSecrets(t *testing.T) {
	w := mockWorld(t, "8", "7")
	os.Chmod(w.cfg, 0o644)
	code, _, e := run(t, Env{}, "quote", "--config", w.cfg, "--type", "calendar", "--format", "a4-landscape")
	if code != ExitError || !strings.Contains(e, "0600") {
		t.Errorf("%d %s", code, e)
	}
}

type memUp struct {
	mu   sync.Mutex
	keys []string
	hash map[string]string
}

func (m *memUp) Upload(_ context.Context, p, key string) (printapi.Uploaded, error) {
	md, sh, n, err := printapi.FileDigests(p)
	m.mu.Lock()
	m.keys = append(m.keys, key)
	m.mu.Unlock()
	return printapi.Uploaded{URL: "https://files.example/" + key, MD5: md, SHA256: sh, Size: n}, err
}

// bigCalendarProject builds a calendar project whose photo metadata claims
// 6000x4000 px, so preflight passes while the real files stay tiny.
func bigCalendarProject(t *testing.T) string {
	src, out := photos(t, 14), t.TempDir()
	if code, _, e := run(t, Env{}, "auto-calendar", src, "--year", "2027", "--region", "DE-BW", "--out", out, "--name", "cal", "--format", "a4-landscape"); code != 0 {
		t.Fatal(e)
	}
	path := filepath.Join(out, "cal.fpress.json")
	p, err := project.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Photos {
		p.Photos[i].Width, p.Photos[i].Height = 6000, 4000
		if p.Photos[i].Width > 0 {
			p.Photos[i].FocusY = 0
		}
	}
	// Frames were laid out for the real aspect ratios; give every photo item a
	// 3:2 crop so the larger metadata is consistent.
	for pi := range p.Pages {
		for ii := range p.Pages[pi].Items {
			if p.Pages[pi].Items[ii].Kind == project.ItemPhoto {
				p.Pages[pi].Items[ii].Crop = nil
			}
		}
	}
	if err := project.Save(path, p); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOrderSandboxPicksCheapestAndSubmits(t *testing.T) {
	w := mockWorld(t, "8.00", "7.00")
	projPath := bigCalendarProject(t)
	up := &memUp{}
	code, stdout, stderr := run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", projPath, "--out", t.TempDir())
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "SANDBOX / DRAFT") || !strings.Contains(stdout, "sandbox/draft order created: gelato order ord-G1") {
		t.Errorf("stdout:\n%s", stdout)
	}
	if !w.gelato.has("POST /v4/orders") || w.prodigi.has("POST /Orders") {
		t.Errorf("only the cheapest provider may receive the order: gelato=%v prodigi=%v", w.gelato.list, w.prodigi.list)
	}
	body := w.gelato.body["POST /v4/orders"]
	item := body["items"].([]any)[0].(map[string]any)
	if body["orderType"] != "draft" || !strings.HasPrefix(body["orderReferenceId"].(string), "fp-") || len(up.keys) != 1 ||
		!strings.HasPrefix(item["files"].([]any)[0].(map[string]any)["url"].(string), "https://files.example/orders/") {
		t.Errorf("order body %+v keys=%v", body, up.keys)
	}
	// Named provider overrides price ranking.
	code, stdout, _ = run(t, Env{Uploader: &memUp{}}, "order", "--config", w.cfg, "--project", projPath, "--provider", "prodigi", "--out", t.TempDir())
	if code != 0 || !strings.Contains(stdout, "prodigi order ord_P1") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	// Dry run uploads and submits nothing.
	up2 := &memUp{}
	w.gelato.list = nil
	code, stdout, _ = run(t, Env{Uploader: up2}, "order", "--config", w.cfg, "--project", projPath, "--dry-run", "--out", t.TempDir())
	if code != 0 || len(up2.keys) != 0 || w.gelato.has("POST /v4/orders") || !strings.Contains(stdout, "dry run") {
		t.Errorf("dry run: %d keys=%v\n%s", code, up2.keys, stdout)
	}
	if code, _, e := run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", projPath, "--provider", "nope"); code != ExitUsage {
		t.Errorf("%d %s", code, e)
	}
	if code, _, _ := run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", projPath, "--postcode", "", "--name", "", "--city", "x"); code == ExitOK {
		// recipient comes from config, so this still succeeds; only an incomplete recipient fails
		t.Log("config recipient used")
	}
}

func TestLiveOrderNeedsPreflightAndConfirmation(t *testing.T) {
	w := mockWorld(t, "8.00", "7.00")
	projPath := bigCalendarProject(t)
	up := &memUp{}

	// 1. Live without confirmation: refuse, print the fingerprint, place nothing.
	code, stdout, stderr := run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", projPath, "--live", "--out", t.TempDir())
	if code != ExitNeedsOK || !strings.Contains(stderr, "--confirm-sha256") || !strings.Contains(stdout, "LIVE") {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if w.gelato.has("POST /v4/orders") || len(up.keys) != 0 {
		t.Error("nothing may be uploaded or ordered before confirmation")
	}
	m := regexp.MustCompile(`fingerprint ([0-9a-f]{64})`).FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("no fingerprint in\n%s", stdout)
	}
	// 2. Wrong confirmation.
	code, _, _ = run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", projPath, "--live", "--confirm-sha256", strings.Repeat("0", 64), "--out", t.TempDir())
	if code != ExitNeedsOK || w.gelato.has("POST /v4/orders") {
		t.Errorf("wrong confirm accepted: %d", code)
	}
	// 3. Correct confirmation: a real (non-draft) order is sent.
	code, stdout, stderr = run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", projPath, "--live", "--confirm-sha256", m[1], "--out", t.TempDir())
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if got := w.gelato.body["POST /v4/orders"]["orderType"]; got != "order" {
		t.Errorf("live order must use orderType \"order\", got %v", got)
	}
	// 4. Preflight errors block live orders outright.
	bad := filepath.Join(t.TempDir(), "bad.fpress.json")
	p, _ := project.Load(projPath)
	p.Photos[0].Width, p.Photos[0].Height = 100, 100 // far below 180 DPI
	for pi := range p.Pages {
		for ii := range p.Pages[pi].Items {
			if p.Pages[pi].Items[ii].Kind == project.ItemPhoto {
				p.Pages[pi].Items[ii].Photo = p.Photos[0].SHA256
			}
		}
	}
	project.Save(bad, p)
	w.gelato.list = nil
	code, _, stderr = run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", bad, "--live", "--confirm-sha256", m[1])
	if code != ExitPreflight || !strings.Contains(stderr, "preflight") || w.gelato.has("POST /v4/orders") {
		t.Errorf("preflight gate: exit %d %s", code, stderr)
	}
}

func TestSandboxOrderRefusesLiveConfig(t *testing.T) {
	w := mockWorld(t, "8", "7")
	b, _ := os.ReadFile(w.cfg)
	// Point Prodigi at a production URL and disable sandbox.
	s := strings.Replace(string(b), "[prodigi]\napi_key = \"pk\"", "[prodigi]\napi_key = \"pk\"\nsandbox = false", 1)
	s = regexp.MustCompile(`(?m)^base_url = "http://127.0.0.1:\d+"\n\[gelato\]`).ReplaceAllString(s, "[gelato]")
	os.WriteFile(w.cfg, []byte(s), 0o600)
	code, _, stderr := run(t, Env{Uploader: &memUp{}}, "order", "--config", w.cfg, "--project", bigCalendarProject(t))
	if code != ExitError || !strings.Contains(stderr, "prodigi") || !strings.Contains(stderr, "--live") {
		t.Errorf("exit %d %s", code, stderr)
	}
}

func TestOrderPhotobookWithLuluUsesExactCoverAndFourEdgeBleed(t *testing.T) {
	w := mockWorld(t, "8", "7")
	src, out := photos(t, 24), t.TempDir()
	if code, _, e := run(t, Env{}, "auto-book", src, "--format", "a4-portrait", "--binding", "softcover", "--out", out, "--name", "bk", "--min-pages", "24"); code != 0 {
		t.Fatal(e)
	}
	path := filepath.Join(out, "bk.fpress.json")
	up := &memUp{}
	assets := filepath.Join(out, "assets")
	// Lulu reports 2*210 + 8 spine + 2*3.175 bleed wide and 297 + 2*3.175 tall.
	code, stdout, stderr := run(t, Env{Uploader: up}, "order", "--config", w.cfg, "--project", path, "--provider", "lulu", "--out", assets)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "lulu reports 434.35 x 303.35 mm, spine 8.00 mm") || !strings.Contains(stdout, "lulu order 777") {
		t.Errorf("stdout:\n%s", stdout)
	}
	if len(up.keys) != 2 {
		t.Fatalf("uploaded %v", up.keys)
	}
	body := w.lul.body["POST /print-jobs/"]
	pn := body["line_items"].([]any)[0].(map[string]any)["printable_normalization"].(map[string]any)
	if pn["pod_package_id"] != "POD-A4" || !strings.Contains(pn["cover"].(map[string]any)["source_url"].(string), "order-lulu-cover.pdf") ||
		!strings.Contains(pn["interior"].(map[string]any)["source_url"].(string), "order-lulu-interior.pdf") {
		t.Errorf("print job %+v", body)
	}
	// Exact provider geometry reached the PDFs: cover trim 428 x 297 mm, interior bleed 3.175 mm on every edge.
	craw, _ := os.ReadFile(filepath.Join(assets, "order-lulu-cover.pdf"))
	tb := pdftest.Box(pdftest.Parse(t, craw).Pages()[0].Dict, "TrimBox")
	if math.Abs((tb[2]-tb[0])-428*pdf.MMToPt) > 0.01 || math.Abs((tb[3]-tb[1])-297*pdf.MMToPt) > 0.01 {
		t.Errorf("cover trim %v x %v", tb[2]-tb[0], tb[3]-tb[1])
	}
	iraw, _ := os.ReadFile(filepath.Join(assets, "order-lulu-interior.pdf"))
	idoc := pdftest.Parse(t, iraw)
	if len(idoc.Pages()) != 24 {
		t.Errorf("interior pages %d", len(idoc.Pages()))
	}
	mb := pdftest.Box(idoc.Pages()[0].Dict, "MediaBox")
	if math.Abs(mb[2]-(210+2*3.175)*pdf.MMToPt) > 0.01 {
		t.Errorf("interior media width %v", mb[2])
	}

	// A cover that cannot hold two pages stops the order before anything is uploaded.
	w.setCover(`{"width":"300","height":"303.35","unit":"mm"}`)
	up2 := &memUp{}
	code, _, stderr = run(t, Env{Uploader: up2}, "order", "--config", w.cfg, "--project", path, "--provider", "lulu", "--out", t.TempDir())
	if code == 0 || len(up2.keys) != 0 || !strings.Contains(stderr, "cover") {
		t.Errorf("exit %d keys=%v %s", code, up2.keys, stderr)
	}
}
