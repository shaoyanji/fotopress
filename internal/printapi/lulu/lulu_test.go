package lulu

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

var book = printapi.ProductSpec{Type: project.Photobook, Format: "a4-portrait", Binding: project.Softcover, Pages: 40}
var hard = printapi.ProductSpec{Type: project.Photobook, Format: "a4-portrait", Binding: project.Hardcover, Pages: 40}
var ship = printapi.Address{Name: "Erika Mustermann", Street1: "Musterstr. 1", City: "Berlin", Postcode: "10115", Country: "de", Email: "e@example.com", Phone: "+49 30 1"}

type rec struct {
	method, path, auth, ctype string
	form                      url.Values
	body                      map[string]any
}

type mock struct {
	t          *testing.T
	mu         sync.Mutex
	log        []rec
	tokenCalls atomic.Int32
	expiresIn  int
	api        func(rec, http.ResponseWriter)
	unauth     atomic.Int32 // number of upcoming API calls to answer with 401
}

func (m *mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	x := rec{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), ctype: r.Header.Get("Content-Type")}
	if r.URL.Path == tokenPath {
		m.tokenCalls.Add(1)
		x.form, _ = url.ParseQuery(string(b))
		m.mu.Lock()
		m.log = append(m.log, x)
		m.mu.Unlock()
		n := m.tokenCalls.Load()
		json.NewEncoder(w).Encode(map[string]any{"access_token": "tok" + string(rune('0'+n)), "expires_in": m.expiresIn, "token_type": "Bearer"})
		return
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &x.body); err != nil {
			m.t.Errorf("not JSON: %v", err)
		}
	}
	m.mu.Lock()
	m.log = append(m.log, x)
	m.mu.Unlock()
	if m.unauth.Load() > 0 {
		m.unauth.Add(-1)
		w.WriteHeader(401)
		io.WriteString(w, `{"detail":"expired"}`)
		return
	}
	m.api(x, w)
}

func setup(t *testing.T, api func(rec, http.ResponseWriter)) (*Provider, *mock, *time.Time) {
	m := &mock{t: t, expiresIn: 300, api: api}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := New(Config{ClientKey: "ck", ClientSecret: "cs", BaseURL: srv.URL, Sandbox: true,
		Client: &printapi.Client{Backoff: time.Nanosecond}, Now: func() time.Time { return now }})
	return p, m, &now
}

func TestDefaults(t *testing.T) {
	if p := New(Config{Sandbox: true}); p.base != SandboxURL || !p.Sandbox() {
		t.Error(p.base)
	}
	if p := New(Config{}); p.base != LiveURL || p.Sandbox() {
		t.Error(p.base)
	}
	as := New(Config{}).AssetSpec(book)
	if as.Mode != export.Separate || as.BleedMode != pdf.FourEdge || as.BleedMM != 3.175 {
		t.Errorf("%+v", as)
	}
	if _, ok := New(Config{}).Supports(printapi.ProductSpec{Type: project.Calendar, Format: "a4-landscape"}); ok {
		t.Error("calendars have no default pod package")
	}
	p := New(Config{PodPackages: map[string]string{"photobook/a4-portrait/softcover": "CUSTOM"}})
	if s, _ := p.Supports(book); s != "CUSTOM" {
		t.Error(s)
	}
}

func TestTokenIsCachedAndRefreshed(t *testing.T) {
	p, m, now := setup(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"id":5,"status":{"name":"CREATED"}}`)
	})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := p.GetOrderStatus(ctx, "5"); err != nil {
			t.Fatal(err)
		}
	}
	if m.tokenCalls.Load() != 1 {
		t.Fatalf("token requested %d times, want 1", m.tokenCalls.Load())
	}
	tok := m.log[0]
	if tok.method != "POST" || tok.ctype != "application/x-www-form-urlencoded" || tok.form.Get("grant_type") != "client_credentials" ||
		tok.auth != "Basic Y2s6Y3M=" {
		t.Errorf("token request %+v", tok)
	}
	if got := m.log[1].auth; got != "Bearer tok1" {
		t.Errorf("auth %q", got)
	}
	*now = now.Add(10 * time.Minute) // token (300 s) has expired
	if _, err := p.GetOrderStatus(ctx, "5"); err != nil || m.tokenCalls.Load() != 2 {
		t.Fatalf("expected refresh: calls=%d err=%v", m.tokenCalls.Load(), err)
	}
	// Refresh slightly before expiry (30 s margin).
	*now = now.Add(280 * time.Second)
	_, _ = p.GetOrderStatus(ctx, "5")
	if m.tokenCalls.Load() != 3 {
		t.Errorf("early refresh missing: %d", m.tokenCalls.Load())
	}
}

func TestUnauthorizedRefreshesOnce(t *testing.T) {
	p, m, _ := setup(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"id":1,"status":{"name":"CREATED"}}`) })
	m.unauth.Store(1)
	if _, err := p.GetOrderStatus(context.Background(), "1"); err != nil || m.tokenCalls.Load() != 2 {
		t.Fatalf("err=%v tokens=%d", err, m.tokenCalls.Load())
	}
	m.unauth.Store(5)
	if _, err := p.GetOrderStatus(context.Background(), "1"); err == nil {
		t.Error("persistent 401 must fail")
	}
	if m.tokenCalls.Load() > 4 {
		t.Errorf("token storm: %d", m.tokenCalls.Load())
	}
	noCreds := New(Config{BaseURL: "http://127.0.0.1:1"})
	if _, err := noCreds.GetOrderStatus(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Error(err)
	}
}

func TestQuote(t *testing.T) {
	p, m, _ := setup(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"currency":"EUR","line_item_costs":[{"total_cost_excl_tax":"7.10"}],"shipping_cost":{"total_cost_excl_tax":"3.85","total_cost_incl_tax":"4.58"},"total_tax":"2.08","total_cost_excl_tax":"10.95","total_cost_incl_tax":"13.03"}`)
	})
	q, err := p.Quote(context.Background(), printapi.QuoteRequest{Spec: book, Ship: ship, Quantity: 3})
	if err != nil {
		t.Fatal(err)
	}
	r := m.log[len(m.log)-1]
	li := r.body["line_items"].([]any)[0].(map[string]any)
	if r.path != "/print-job-cost-calculations/" || r.auth != "Bearer tok1" || li["page_count"] != float64(40) || li["quantity"] != float64(3) ||
		li["pod_package_id"] != "0827X1169FCSTDPB080CW444GXX" || r.body["currency"] != "EUR" || r.body["shipping_option"] != "MAIL" ||
		r.body["shipping_address"].(map[string]any)["country_code"] != "DE" {
		t.Errorf("%+v", r)
	}
	if q.Items != 710 || q.Shipping != 385 || q.Tax != 208 || q.Landed() != 1303 || q.Currency != "EUR" {
		t.Errorf("%+v landed=%v", q, q.Landed())
	}
	if _, err := p.Quote(context.Background(), printapi.QuoteRequest{Spec: book}); err == nil {
		t.Error("missing country accepted")
	}
}

func TestCoverDimensionsSoftAndHard(t *testing.T) {
	var body map[string]any
	var resp string
	p, _, _ := setup(t, func(r rec, w http.ResponseWriter) { body = r.body; io.WriteString(w, resp) })
	// Softcover A4 portrait: 2*210 + spine 8 + 2*3.175 wide, 297 + 2*3.175 tall.
	resp = `{"width":"434.35","height":"303.35","unit":"mm"}`
	d, err := p.CoverDimensions(context.Background(), book)
	if err != nil {
		t.Fatal(err)
	}
	if body["unit"] != "mm" || body["interior_page_count"] != float64(40) || body["pod_package_id"] != "0827X1169FCSTDPB080CW444GXX" {
		t.Errorf("%+v", body)
	}
	if math.Abs(d.SpineMM-8) > 1e-6 || d.TotalW != 434.35 || d.TotalH != 303.35 {
		t.Errorf("%+v", d)
	}
	// Hardcover: wrap 17 mm all round, spine 10.
	resp = `{"width":"470.35","height":"337.35","unit":"mm"}` // 420 + 34 + 10 + 6.35 ; 297 + 34 + 6.35
	d, err = p.CoverDimensions(context.Background(), hard)
	if err != nil || math.Abs(d.SpineMM-10) > 1e-6 {
		t.Errorf("%+v %v", d, err)
	}
	// Points are converted.
	resp = `{"width":"1231.2","height":"859.9","unit":"pt"}` // = 434.35 x 303.35 mm
	d, err = p.CoverDimensions(context.Background(), book)
	if err != nil || math.Abs(d.TotalW-434.35) > 0.05 || math.Abs(d.SpineMM-8) > 0.05 {
		t.Errorf("%+v %v", d, err)
	}
	for _, bad := range []string{`{"width":"x","height":"1"}`, `{"width":"100","height":"303","unit":"mm"}`, `{"width":"434","height":"303","unit":"furlong"}`} {
		resp = bad
		if _, err := p.CoverDimensions(context.Background(), book); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := p.CoverDimensions(context.Background(), printapi.ProductSpec{Type: project.Photobook, Format: "a4-portrait", Binding: project.Layflat}); err == nil {
		t.Error("unsupported spec accepted")
	}
}

func TestSubmitStatusCancel(t *testing.T) {
	p, m, _ := setup(t, func(r rec, w http.ResponseWriter) {
		switch {
		case r.method == "POST":
			io.WriteString(w, `{"id":12345,"status":{"name":"CREATED"}}`)
		case r.method == "GET":
			io.WriteString(w, `{"id":12345,"status":{"name":"IN_PRODUCTION","message":"printing"}}`)
		default:
			io.WriteString(w, `{"name":"CANCELED"}`)
		}
	})
	md := strings.Repeat("e", 32)
	req := printapi.OrderRequest{Spec: book, Quantity: 1, Ship: ship, Reference: "fp-1", Assets: []printapi.Asset{
		{Role: export.RoleInterior, URL: "https://f/i.pdf", MD5: md}, {Role: export.RoleCover, URL: "https://f/c.pdf", MD5: md}}}
	rc, err := p.SubmitOrder(context.Background(), req)
	if err != nil || rc.ID != "12345" || rc.Status != "CREATED" || !rc.Draft {
		t.Fatalf("%+v %v", rc, err)
	}
	r := m.log[len(m.log)-1]
	li := r.body["line_items"].([]any)[0].(map[string]any)
	pn := li["printable_normalization"].(map[string]any)
	if r.path != "/print-jobs/" || r.body["external_id"] != "fp-1" || r.body["shipping_level"] != "MAIL" || r.body["contact_email"] != "e@example.com" ||
		pn["cover"].(map[string]any)["source_url"] != "https://f/c.pdf" || pn["interior"].(map[string]any)["source_url"] != "https://f/i.pdf" ||
		pn["pod_package_id"] != "0827X1169FCSTDPB080CW444GXX" || r.body["shipping_address"].(map[string]any)["postcode"] != "10115" {
		t.Errorf("%+v", r.body)
	}
	st, err := p.GetOrderStatus(context.Background(), "12345")
	if err != nil || st.Status != "IN_PRODUCTION" || st.Detail != "printing" || m.log[len(m.log)-1].path != "/print-jobs/12345/" {
		t.Errorf("%+v %v", st, err)
	}
	if err := p.CancelOrder(context.Background(), "12345"); err != nil {
		t.Fatal(err)
	}
	c := m.log[len(m.log)-1]
	if c.method != "PUT" || c.path != "/print-jobs/12345/status/" || c.body["name"] != "CANCELED" {
		t.Errorf("%+v", c)
	}
}

func TestSubmitValidation(t *testing.T) {
	p, m, _ := setup(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(500) })
	md := strings.Repeat("e", 32)
	cover := printapi.Asset{Role: export.RoleCover, URL: "c", MD5: md}
	interior := printapi.Asset{Role: export.RoleInterior, URL: "i", MD5: md}
	noPhone := ship
	noPhone.Phone = ""
	for name, req := range map[string]printapi.OrderRequest{
		"combined only": {Spec: book, Ship: ship, Assets: []printapi.Asset{{Role: export.RoleCombined, URL: "x", MD5: md}}},
		"no cover":      {Spec: book, Ship: ship, Assets: []printapi.Asset{interior}},
		"no phone":      {Spec: book, Ship: noPhone, Assets: []printapi.Asset{cover, interior}},
		"unsupported":   {Spec: printapi.ProductSpec{Type: project.Calendar, Format: "a4-landscape"}, Ship: ship, Assets: []printapi.Asset{cover, interior}},
	} {
		if _, err := p.SubmitOrder(context.Background(), req); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if len(m.log) != 0 {
		t.Errorf("invalid orders reached the network: %d requests", len(m.log))
	}
	before := len(m.log)
	_, err := p.SubmitOrder(context.Background(), printapi.OrderRequest{Spec: book, Ship: ship, Assets: []printapi.Asset{cover, interior}})
	apiCalls := 0
	for _, r := range m.log[before:] {
		if r.path == "/print-jobs/" {
			apiCalls++
		}
	}
	if err == nil || apiCalls != 1 {
		t.Errorf("print job POST must not be retried: err=%v calls=%d", err, apiCalls)
	}
}
