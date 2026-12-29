package editor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/checkout"
	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/localprint"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

func emptyBook(t *testing.T, env Env) *Editor {
	p, _ := project.New(project.Photobook, "Urlaub", "a4-landscape")
	e, err := New(p, "", env)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAutoBuildBookIngestsAsyncAndIsOneUndoStep(t *testing.T) {
	dir := writePhotos(t, 24)
	e := emptyBook(t, testEnv(t))
	var notes int
	var mu sync.Mutex
	e.env.Notify = func() { mu.Lock(); notes++; mu.Unlock() }
	if err := e.AutoBuild([]string{dir}); err != nil {
		t.Fatal(err)
	}
	if st := e.Build(); st.Phase != PhaseRunning || st.Total != 24 {
		t.Fatalf("state %+v", st)
	}
	if err := e.AutoBuild([]string{dir}); err == nil {
		t.Error("second concurrent build accepted")
	}
	if !e.Busy() {
		t.Error("busy while running")
	}
	e.Wait()
	st := e.Build()
	if st.Phase != PhaseDone || st.Done != 24 || e.Busy() {
		t.Fatalf("state %+v", st)
	}
	p := e.Project()
	if len(p.Photos) != 24 || len(p.Pages) < 2 || len(p.Pages)%2 != 0 || p.Cover == nil || p.Cover.Photo == "" {
		t.Fatalf("photos=%d pages=%d cover=%+v", len(p.Photos), len(p.Pages), p.Cover)
	}
	if mu.Lock(); notes == 0 {
		t.Error("Notify never called")
	}
	mu.Unlock()
	// Thumbnails were produced during ingest.
	ready := 0
	for _, a := range e.Assets() {
		if _, ok := e.Thumb(a.Ref.SHA256); ok {
			ready++
		}
	}
	if ready != len(e.Assets()) {
		t.Errorf("%d of %d thumbnails ready", ready, len(e.Assets()))
	}
	if e.Preflight().Errors > 0 {
		// 480 px fixtures are low-res on A4, so errors are expected; the report must simply exist.
		t.Logf("preflight: %d errors, %d warnings", e.Preflight().Errors, e.Preflight().Warnings)
	}
	// Auto-Build is a single undo step back to the empty project.
	if _, err := e.Undo(); err != nil || len(e.Project().Photos) != 0 || len(e.Project().Pages) != 0 {
		t.Errorf("undo: %v photos=%d pages=%d", err, len(e.Project().Photos), len(e.Project().Pages))
	}
	e.Redo()
	if len(e.Project().Pages) < 2 {
		t.Error("redo")
	}
	// Relayout reproduces a valid layout from the same photos.
	n := len(e.Project().Pages)
	if err := e.Relayout(); err != nil || len(e.Project().Pages) != n {
		t.Errorf("relayout: %v %d", err, len(e.Project().Pages))
	}
}

func TestAutoBuildErrorsAndCancel(t *testing.T) {
	e := emptyBook(t, testEnv(t))
	if e.AutoBuild([]string{"/nonexistent/dir"}) == nil {
		t.Error("missing folder accepted")
	}
	if e.AutoBuild([]string{t.TempDir()}) == nil {
		t.Error("folder without photos accepted")
	}
	if e.Relayout() == nil {
		t.Error("relayout without photos accepted")
	}
	dir := writePhotos(t, 40)
	if err := e.AutoBuild([]string{dir}); err != nil {
		t.Fatal(err)
	}
	e.CancelBuild()
	e.Wait()
	st := e.Build()
	if st.Phase != PhaseFailed && st.Phase != PhaseDone { // cancellation may lose the race with a fast ingest
		t.Errorf("phase %v", st.Phase)
	}
	if st.Phase == PhaseFailed && !errors.Is(st.Err, context.Canceled) {
		t.Errorf("err %v", st.Err)
	}
	if st.Phase == PhaseFailed && len(e.Project().Photos) != 0 {
		t.Error("a cancelled build must not change the project")
	}
}

func TestAutoBuildCalendarAndTypeSwitch(t *testing.T) {
	dir := writePhotos(t, 16)
	e := emptyBook(t, testEnv(t))
	e.AutoBuild([]string{dir})
	e.Wait()
	if err := e.SetType(project.Calendar); err != nil {
		t.Fatal(err)
	}
	p := e.Project()
	if p.Type != project.Calendar || p.Calendar == nil || len(p.Pages) != 13 || len(p.Photos) != 16 || p.Cover != nil || p.Binding != "" {
		t.Fatalf("type=%s pages=%d photos=%d", p.Type, len(p.Pages), len(p.Photos))
	}
	cs := *p.Calendar
	cs.StartYear, cs.StartMonth, cs.Region = 2027, 1, "DE-BW"
	if err := e.SetCalendar(cs, true); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range e.Project().Pages[3].Items { // March 2027
		found = found || it.Text == "März"
	}
	if !found {
		t.Error("March sheet missing")
	}
	if err := e.AddEvent(calendar.Event{Month: 5, Day: 14, Label: "Anna"}); err != nil {
		t.Fatal(err)
	}
	if len(e.Project().Calendar.Events) != 1 {
		t.Error("event")
	}
	if e.AddEvent(calendar.Event{Month: 13, Day: 1, Label: "x"}) == nil || e.RemoveEvent(5) == nil {
		t.Error("validation")
	}
	if err := e.RemoveEvent(0); err != nil || len(e.Project().Calendar.Events) != 0 {
		t.Error("remove")
	}
	bad := cs
	bad.Region = "DE-XX"
	if e.SetCalendar(bad, false) == nil {
		t.Error("bad region accepted")
	}
	bad = cs
	bad.StartMonth = 0
	if e.SetCalendar(bad, false) == nil {
		t.Error("bad month accepted")
	}
	ics := t.TempDir() + "/x.ics"
	os.WriteFile(ics, []byte("BEGIN:VEVENT\r\nDTSTART;VALUE=DATE:20270601\r\nSUMMARY:Konzert\r\nEND:VEVENT\r\n"), 0o644)
	if n, err := e.ImportICS(ics); err != nil || n != 1 || len(e.Project().Calendar.Events) != 1 {
		t.Errorf("ics: %d %v", n, err)
	}
	// Back to a book.
	if err := e.SetType(project.Photobook); err != nil || e.Project().Type != project.Photobook || e.Project().Binding != project.Softcover || len(e.Project().Pages)%2 != 0 {
		t.Errorf("switch back: %v", err)
	}
	if e.SetType("poster") == nil {
		t.Error("bad type")
	}
}

func TestLocalPrintDryRunAndPDF(t *testing.T) {
	dir := writePhotos(t, 8)
	env := testEnv(t)
	fake := &localprint.DryRunner{Responses: map[string]string{"lpstat": "printer Epson is idle.  enabled since Mon\nsystem default destination: Epson\n"}}
	env.Runner = fake
	e := emptyBook(t, env)
	e.AutoBuild([]string{dir})
	e.Wait()

	e.RefreshPrinters()
	e.Wait()
	if ps := e.Printers(); len(ps) != 1 || ps[0].Name != "Epson" || !ps[0].Default {
		t.Errorf("printers %+v", ps)
	}

	// Photo prints on 10x15, N-up 4 on A4, dry-run dispatch.
	err := e.LocalPrint(PrintRequest{Paper: "10x15", Finish: "luster", NUp: 4, Sheet: "a4", PhotoPrints: true, Copies: 2, Printer: "Epson", Name: "sheet", Dispatch: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if e.PrintStatus().Phase != PhaseRunning || !e.Busy() {
		t.Error("print should be running")
	}
	if e.LocalPrint(PrintRequest{Paper: "10x15", Finish: "glossy"}) == nil {
		t.Error("concurrent print accepted")
	}
	e.Wait()
	st := e.PrintStatus()
	if st.Phase != PhaseDone || st.Err != nil {
		t.Fatalf("%+v", st)
	}
	if st.File.Pages != 2 || len(st.File.MD5) != 32 || len(st.File.SHA256) != 64 {
		t.Errorf("file %+v", st.File)
	}
	want := "lp -d Epson -n 2 -o media=A4 -o MediaType=Luster -o print-quality=5 -o sides=one-sided -o print-scaling=none -- " + st.File.Path
	if st.Command != want {
		t.Errorf("command\n got %s\nwant %s", st.Command, want)
	}
	if len(fake.Commands) != 1 { // only lpstat was run; the lp command was dry
		t.Errorf("real runner was used for the dry run: %v", fake.Commands)
	}
	if _, err := os.Stat(st.File.Path); err != nil {
		t.Error(err)
	}
	// Real dispatch goes through the runner.
	fake.Responses["lp"] = "request id is Epson-7 (1 file(s))"
	e.LocalPrint(PrintRequest{Paper: "a4", Finish: "matte", Name: "pages", Dispatch: true, Printer: "Epson"})
	e.Wait()
	st = e.PrintStatus()
	if st.Phase != PhaseDone || !strings.Contains(st.Output, "request id is Epson-7") || fake.Commands[len(fake.Commands)-1][:2] != "lp" {
		t.Errorf("%+v cmds=%v", st, fake.Commands)
	}
	// Export only (no dispatch) still shows the command to run.
	e.LocalPrint(PrintRequest{Paper: "a4", Finish: "matte", Name: "only"})
	e.Wait()
	if st = e.PrintStatus(); st.Phase != PhaseDone || !strings.HasPrefix(st.Command, "lp ") {
		t.Errorf("%+v", st)
	}
	// Validation.
	for _, bad := range []PrintRequest{{Paper: "letter", Finish: "glossy"}, {Paper: "a4", Finish: "satin"}, {Paper: "a4", Finish: "glossy", NUp: 2, Sheet: "huge"}} {
		if e.LocalPrint(bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	e.LocalPrint(PrintRequest{Paper: "a4", Finish: "glossy", Borderless: true, NUp: 2, PhotoPrints: true})
	e.Wait()
	if e.PrintStatus().Phase != PhaseFailed {
		t.Error("borderless + N-up must fail")
	}
}

// ---- checkout against mock providers ----

type mocks struct {
	mu     sync.Mutex
	calls  []string
	bodies map[string]string
}

func (m *mocks) record(r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bodies == nil {
		m.bodies = map[string]string{}
	}
	m.calls = append(m.calls, r.Method+" "+r.URL.Path)
	m.bodies[r.Method+" "+r.URL.Path] = string(b)
}

func (m *mocks) has(c string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.calls {
		if x == c {
			return true
		}
	}
	return false
}

func checkoutConfig(t *testing.T) (*config.Config, *mocks) {
	m := &mocks{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.record(r)
		switch r.URL.Path {
		case "/prodigi/Quotes":
			io.WriteString(w, `{"outcome":"Created","quotes":[{"shipmentMethod":"Budget","costSummary":{"items":{"amount":"8.00","currency":"EUR"},"shipping":{"amount":"4.00","currency":"EUR"}}}]}`)
		case "/prodigi/Orders":
			io.WriteString(w, `{"outcome":"Created","order":{"id":"ord_P","status":{"stage":"InProgress"}}}`)
		case "/gelato/v4/orders:quote":
			io.WriteString(w, `{"quotes":[{"products":[{"price":7.00,"currency":"EUR"}],"shipmentMethods":[{"name":"Standard","price":3.50,"currency":"EUR","maxDeliveryDays":4}]}]}`)
		case "/gelato/v4/orders":
			io.WriteString(w, `{"id":"ord-G","orderType":"x","fulfillmentStatus":"created"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	cfg, err := config.Load("/nonexistent/x.toml", func(k string) string {
		return map[string]string{"FOTOPRESS_PRODIGI_API_KEY": "p", "FOTOPRESS_GELATO_API_KEY": "g"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Prodigi.BaseURL = srv.URL + "/prodigi"
	cfg.Gelato.OrdersURL, cfg.Gelato.ProductsURL = srv.URL+"/gelato", srv.URL+"/gelato"
	cfg.Recipient = config.Recipient{Name: "Erika Mustermann", Street1: "Musterstr. 1", City: "Berlin", Postcode: "10115", Country: "DE", Email: "e@x.de", Phone: "+49301"}
	return cfg, m
}

type fakeUp struct {
	mu   sync.Mutex
	keys []string
}

func (f *fakeUp) Upload(_ context.Context, p, key string) (printapi.Uploaded, error) {
	md, sh, n, err := printapi.FileDigests(p)
	f.mu.Lock()
	f.keys = append(f.keys, key)
	f.mu.Unlock()
	return printapi.Uploaded{URL: "https://files.example/" + key, MD5: md, SHA256: sh, Size: n}, err
}

// goodCalendar builds a calendar from real files whose metadata claims 6000x4000 px, so preflight is clean.
func goodCalendar(t *testing.T, env Env) *Editor {
	dir := writePhotos(t, 14)
	e := emptyBook(t, env)
	e.AutoBuild([]string{dir})
	e.Wait()
	e.SetType(project.Calendar)
	e.SetFormat("a4-landscape")
	if err := e.edit("fake dpi", func(p *project.Project) error {
		for i := range p.Photos {
			p.Photos[i].Width, p.Photos[i].Height = 6000, 4000
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := e.Preflight(); r.Errors != 0 {
		t.Fatalf("fixture must pass preflight: %+v", r.Issues)
	}
	return e
}

func TestCheckoutQuoteThenSandboxOrder(t *testing.T) {
	cfg, m := checkoutConfig(t)
	env := testEnv(t)
	env.Config = cfg
	up := &fakeUp{}
	env.Uploader = up
	e := goodCalendar(t, env)
	e.SetShipTo(recipientFromConfig(cfg))

	if err := e.StartQuote(); err != nil {
		t.Fatal(err)
	}
	if e.Checkout().Phase != CheckoutQuoting || e.StartQuote() == nil {
		t.Error("quoting phase")
	}
	e.Wait()
	co := e.Checkout()
	if co.Phase != CheckoutQuoted || len(co.Comparison.Ranked) != 2 {
		t.Fatalf("%+v", co)
	}
	if w, _ := co.Comparison.Cheapest(); w.Provider != "gelato" || w.EUR != 1050 || !w.Cheapest {
		t.Errorf("winner %+v", w)
	}
	// Plan a sandbox order: draft mode, no confirmation needed.
	if err := e.StartPlan(false); err != nil {
		t.Fatal(err)
	}
	e.Wait()
	co = e.Checkout()
	if co.Phase != CheckoutPlanned || co.Plan == nil || len(co.Plan.Fingerprint) != 64 || co.Plan.Winner.Provider != "gelato" || co.Plan.Live {
		t.Fatalf("%+v err=%v", co, co.Err)
	}
	if ok, why := e.CanSubmit(); !ok {
		t.Errorf("sandbox order should be submittable: %s", why)
	}
	if len(up.keys) != 0 || m.has("POST /gelato/v4/orders") {
		t.Error("planning must not upload or order")
	}
	if err := e.Submit(); err != nil {
		t.Fatal(err)
	}
	e.Wait()
	co = e.Checkout()
	if co.Phase != CheckoutDone || co.Receipt.ID != "ord-G" || !co.Receipt.Draft {
		t.Fatalf("%+v err=%v", co, co.Err)
	}
	if !strings.Contains(m.bodies["POST /gelato/v4/orders"], `"orderType":"draft"`) || len(up.keys) != 1 {
		t.Errorf("body %s keys %v", m.bodies["POST /gelato/v4/orders"], up.keys)
	}
	// A named provider overrides the cheapest one.
	e.ResetCheckout()
	e.SetProvider("prodigi")
	e.StartPlan(false)
	e.Wait()
	if co = e.Checkout(); co.Phase != CheckoutPlanned || co.Plan.Winner.Provider != "prodigi" {
		t.Errorf("%+v %v", co.Phase, co.Err)
	}
}

func TestLiveCheckoutNeedsPreflightAcknowledgementAndUnchangedProject(t *testing.T) {
	cfg, m := checkoutConfig(t)
	env := testEnv(t)
	env.Config = cfg
	up := &fakeUp{}
	env.Uploader = up
	e := goodCalendar(t, env)
	e.SetShipTo(recipientFromConfig(cfg))
	e.SetProvider("gelato")

	// No plan yet.
	if e.Submit() == nil || e.Acknowledge(true) == nil {
		t.Error("submit/acknowledge without a plan")
	}
	if err := e.StartPlan(true); err != nil {
		t.Fatal(err)
	}
	e.Wait()
	if e.Checkout().Phase != CheckoutPlanned || !e.Checkout().Plan.Live {
		t.Fatalf("%+v", e.Checkout().Err)
	}
	// Without the user's confirmation nothing is placed.
	if ok, why := e.CanSubmit(); ok || !strings.Contains(why, "confirm") {
		t.Errorf("CanSubmit %v %q", ok, why)
	}
	if err := e.Submit(); !errors.Is(err, checkout.ErrNeedsConfirmation) {
		t.Errorf("err %v", err)
	}
	if len(up.keys) != 0 || m.has("POST /gelato/v4/orders") {
		t.Fatal("nothing may be sent before confirmation")
	}
	// Editing the project invalidates the plan.
	e.Acknowledge(true)
	e.edit("touch", func(p *project.Project) error { p.Name = "changed"; return nil })
	if ok, why := e.CanSubmit(); ok || !strings.Contains(why, "changed") {
		t.Errorf("stale plan accepted: %v %q", ok, why)
	}
	if e.Acknowledge(true) == nil {
		t.Error("acknowledging a stale plan accepted")
	}
	e.Undo()
	// Re-plan, acknowledge, submit: a real order (orderType "order") is placed.
	e.ResetCheckout()
	e.SetProvider("gelato")
	e.StartPlan(true)
	e.Wait()
	if err := e.Acknowledge(true); err != nil {
		t.Fatal(err)
	}
	if err := e.Submit(); err != nil {
		t.Fatal(err)
	}
	e.Wait()
	co := e.Checkout()
	if co.Phase != CheckoutDone || co.Receipt.Draft || !strings.Contains(m.bodies["POST /gelato/v4/orders"], `"orderType":"order"`) {
		t.Fatalf("phase %v err %v body %s", co.Phase, co.Err, m.bodies["POST /gelato/v4/orders"])
	}
	// Withdrawing the confirmation blocks submission again.
	e.ResetCheckout()
	e.StartPlan(true)
	e.Wait()
	e.Acknowledge(true)
	e.Acknowledge(false)
	if ok, _ := e.CanSubmit(); ok {
		t.Error("withdrawn confirmation still submittable")
	}
}

func TestLiveCheckoutRefusedWithPreflightErrors(t *testing.T) {
	cfg, m := checkoutConfig(t)
	env := testEnv(t)
	env.Config = cfg
	e := goodCalendar(t, env)
	e.SetShipTo(recipientFromConfig(cfg))
	e.edit("break", func(p *project.Project) error { p.Photos[0].Width, p.Photos[0].Height = 100, 100; return nil })
	for _, pg := range e.Project().Pages {
		_ = pg
	}
	// Point a frame at the broken photo so the report has an error.
	e.edit("use", func(p *project.Project) error {
		for pi := range p.Pages {
			for ii := range p.Pages[pi].Items {
				if p.Pages[pi].Items[ii].Kind == project.ItemPhoto {
					p.Pages[pi].Items[ii].Photo = p.Photos[0].SHA256
					return nil
				}
			}
		}
		return nil
	})
	if e.Preflight().Errors == 0 {
		t.Fatal("fixture should have a preflight error")
	}
	if err := e.StartPlan(true); !errors.Is(err, checkout.ErrPreflight) {
		t.Fatalf("err %v", err)
	}
	if e.Checkout().Phase != CheckoutFailed || m.has("POST /gelato/v4/orders:quote") {
		t.Error("the live plan must be refused before any provider is contacted")
	}
	// A sandbox plan is still allowed.
	if err := e.StartPlan(false); err != nil {
		t.Errorf("sandbox plan: %v", err)
	}
	e.Wait()
	if e.Checkout().Phase != CheckoutPlanned {
		t.Errorf("%v", e.Checkout().Err)
	}
}

func TestCheckoutValidationAndFailure(t *testing.T) {
	cfg, _ := checkoutConfig(t)
	env := testEnv(t)
	env.Config = cfg
	e := goodCalendar(t, env)
	e.SetShipTo(printapi.Address{Name: "x"})
	if e.StartPlan(false) == nil {
		t.Error("incomplete recipient accepted")
	}
	// No providers configured: the quote fails with a clear error.
	empty, _ := config.Load("/nonexistent/x.toml", func(string) string { return "" })
	env2 := testEnv(t)
	env2.Config = empty
	e2 := goodCalendar(t, env2)
	e2.StartQuote()
	e2.Wait()
	if co := e2.Checkout(); co.Phase != CheckoutFailed || !errors.Is(co.Err, checkout.ErrNoProvider) {
		t.Errorf("%+v", co)
	}
	e2.SetQuantity(0)
	if e2.Checkout().Qty != 1 {
		t.Error("quantity floor")
	}
	_ = time.Second
}
