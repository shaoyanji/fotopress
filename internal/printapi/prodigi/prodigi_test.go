package prodigi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

var cal = printapi.ProductSpec{Type: project.Calendar, Format: "a4-landscape", Pages: 12}
var book = printapi.ProductSpec{Type: project.Photobook, Format: "a4-landscape", Binding: project.Hardcover, Pages: 40}
var ship = printapi.Address{Name: "Erika Mustermann", Street1: "Musterstr. 1", City: "München", Postcode: "80331", Country: "de", Email: "e@example.com", Phone: "+49 89 1"}

type rec struct {
	method, path, key string
	body              map[string]any
}

func server(t *testing.T, handler func(r rec, w http.ResponseWriter)) (*httptest.Server, *[]rec) {
	var log []rec
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r := rec{method: req.Method, path: req.URL.Path, key: req.Header.Get("X-API-Key")}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &r.body); err != nil {
				t.Errorf("request body is not JSON: %v", err)
			}
		}
		log = append(log, r)
		handler(r, w)
	}))
	t.Cleanup(srv.Close)
	return srv, &log
}

func newP(base string) *Provider {
	return New(Config{APIKey: "secret-key", BaseURL: base, Sandbox: true, Client: &printapi.Client{Backoff: time.Nanosecond}})
}

func TestDefaultBaseURLs(t *testing.T) {
	if p := New(Config{Sandbox: true}); p.base != SandboxURL || !p.Sandbox() {
		t.Errorf("sandbox base %s", p.base)
	}
	if p := New(Config{}); p.base != LiveURL || p.Sandbox() {
		t.Errorf("live base %s", p.base)
	}
	if !strings.HasSuffix(SandboxURL, "/v4.0") || !strings.Contains(SandboxURL, "api.sandbox.prodigi.com") {
		t.Error(SandboxURL)
	}
}

func TestSupportsDefaultsAndOverrides(t *testing.T) {
	p := New(Config{SKUs: map[string]string{"photobook/a4-landscape/hardcover": "MY-SKU"}})
	if s, ok := p.Supports(cal); !ok || s != "CALENDAR-A4-L-UNDATED" {
		t.Errorf("%s %v", s, ok)
	}
	if s, ok := p.Supports(printapi.ProductSpec{Type: project.Calendar, Format: "a5-landscape"}); !ok || s != "CALENDAR-A5-L-UNDATED" {
		t.Errorf("%s %v", s, ok)
	}
	if s, _ := p.Supports(book); s != "MY-SKU" {
		t.Errorf("override ignored: %s", s)
	}
	if _, ok := p.Supports(printapi.ProductSpec{Type: project.Calendar, Format: "a3-portrait"}); ok {
		t.Error("unknown product supported")
	}
}

func TestQuote(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"outcome":"Created","quotes":[
		 {"shipmentMethod":"Standard","costSummary":{"items":{"amount":"8.50","currency":"EUR"},"shipping":{"amount":"7.20","currency":"EUR"}}},
		 {"shipmentMethod":"Budget","costSummary":{"items":{"amount":"8.50","currency":"EUR"},"shipping":{"amount":"3.45","currency":"EUR"},"totalTax":{"amount":"2.27","currency":"EUR"},"totalCost":{"amount":"14.22","currency":"EUR"}}}]}`)
	})
	q, err := newP(srv.URL).Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship, Quantity: 2})
	if err != nil {
		t.Fatal(err)
	}
	r := (*log)[0]
	items := r.body["items"].([]any)[0].(map[string]any)
	if r.method != "POST" || r.path != "/Quotes" || r.key != "secret-key" || r.body["destinationCountryCode"] != "DE" || r.body["currencyCode"] != "EUR" ||
		r.body["shippingMethod"] != "Budget" || items["sku"] != "CALENDAR-A4-L-UNDATED" || items["copies"] != float64(2) {
		t.Errorf("request: %+v", r)
	}
	if q.Items != 850 || q.Shipping != 345 || q.Tax != 227 || q.Landed() != 1422 || q.Currency != "EUR" || q.ShippingMethod != "Budget" || q.SKU != "CALENDAR-A4-L-UNDATED" {
		t.Errorf("quote %+v landed %v", q, q.Landed())
	}
}

func TestPhotobookPageCountInQuoteAndOrder(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		if r.path == "/Quotes" {
			io.WriteString(w, prodigiQuote)
			return
		}
		io.WriteString(w, `{"outcome":"Created","order":{"id":"o","status":{"stage":"InProgress"}}}`)
	})
	pageCount := func(r rec) any {
		return r.body["items"].([]any)[0].(map[string]any)["assets"].([]any)[0].(map[string]any)["pageCount"]
	}
	p := newP(srv.URL)
	if _, err := p.Quote(context.Background(), printapi.QuoteRequest{Spec: book, Ship: ship}); err != nil {
		t.Fatal(err)
	}
	if got := pageCount((*log)[0]); got != float64(41) { // 40 interior + cover page
		t.Errorf("quote pageCount %v want 41", got)
	}
	// Calendars never send one.
	_, _ = p.Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship})
	if got := pageCount((*log)[1]); got != nil {
		t.Errorf("calendar quote pageCount %v", got)
	}
	// Configured to count interior pages only.
	p2 := New(Config{APIKey: "k", BaseURL: srv.URL, PageCountExcludesCover: true, Client: &printapi.Client{Backoff: time.Nanosecond}})
	_, _ = p2.Quote(context.Background(), printapi.QuoteRequest{Spec: book, Ship: ship})
	if got := pageCount((*log)[2]); got != float64(40) {
		t.Errorf("configured quote pageCount %v want 40", got)
	}
	// Order: the asset's own page count wins, then the spec fallback.
	md5 := strings.Repeat("a", 32)
	req := printapi.OrderRequest{Spec: book, Ship: ship, Reference: "r", Assets: []printapi.Asset{{URL: "https://x/b.pdf", MD5: md5, Pages: 57}}}
	_, _ = p.SubmitOrder(context.Background(), req)
	if got := pageCount((*log)[3]); got != float64(57) {
		t.Errorf("order pageCount %v want 57", got)
	}
	req.Assets[0].Pages = 0
	_, _ = p.SubmitOrder(context.Background(), req)
	if got := pageCount((*log)[4]); got != float64(41) {
		t.Errorf("fallback pageCount %v want 41", got)
	}
}

func TestConfirmedSKUs(t *testing.T) {
	p := New(Config{})
	for key, want := range map[printapi.ProductSpec]string{
		{Type: project.Calendar, Format: "a4-landscape"}:                              "CALENDAR-A4-L-UNDATED",
		{Type: project.Calendar, Format: "a5-landscape"}:                              "CALENDAR-A5-L-UNDATED",
		{Type: project.Photobook, Format: "a4-landscape", Binding: project.Hardcover}: "BOOK-FE-A4-L-HARD-G",
		{Type: project.Photobook, Format: "a4-portrait", Binding: project.Hardcover}:  "BOOK-FE-A4-P-HARD-G",
		{Type: project.Photobook, Format: "a4-landscape", Binding: project.Layflat}:   "BOOK-FE-A4-L-LF-G",
		{Type: project.Photobook, Format: "a4-portrait", Binding: project.Layflat}:    "BOOK-FE-A4-P-LF-G",
	} {
		if got, ok := p.Supports(key); !ok || got != want {
			t.Errorf("%s: got %q want %q", key.Key(), got, want)
		}
	}
}

const prodigiQuote = `{"outcome":"Created","quotes":[{"shipmentMethod":"Budget","costSummary":{"items":{"amount":"8.50","currency":"EUR"},"shipping":{"amount":"3.45","currency":"EUR"}}}]}`

func TestQuoteDerivesTaxFromTotal(t *testing.T) {
	srv, _ := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"outcome":"Created","quotes":[{"shipmentMethod":"Budget","costSummary":{"items":{"amount":10,"currency":"GBP"},"shipping":{"amount":"2.00","currency":"GBP"},"totalCost":{"amount":"14.40","currency":"GBP"}}}]}`)
	})
	q, err := newP(srv.URL).Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship})
	if err != nil || q.Tax != 240 || q.Landed() != 1440 || q.Currency != "GBP" {
		t.Errorf("%+v %v", q, err)
	}
}

func TestQuoteErrors(t *testing.T) {
	var calls atomic.Int32
	srv, _ := server(t, func(r rec, w http.ResponseWriter) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		io.WriteString(w, `{"outcome":"Created","quotes":[]}`)
	})
	_, err := newP(srv.URL).Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship})
	if err == nil || !strings.Contains(err.Error(), "no quotes") || calls.Load() != 2 {
		t.Errorf("err=%v calls=%d (quotes are retried once after 503)", err, calls.Load())
	}
	if _, err := newP(srv.URL).Quote(context.Background(), printapi.QuoteRequest{Spec: printapi.ProductSpec{Type: project.Calendar, Format: "x"}}); !errors.Is(err, printapi.ErrUnsupported) {
		t.Error(err)
	}
}

func TestSubmitOrderMapsAssetsAndPageCount(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"outcome":"Created","order":{"id":"ord_123","status":{"stage":"InProgress"}}}`)
	})
	md5 := strings.Repeat("ab", 16)
	rc, err := newP(srv.URL).SubmitOrder(context.Background(), printapi.OrderRequest{
		Spec: book, Quantity: 1, Ship: ship, Reference: "fp-001",
		Assets: []printapi.Asset{{Role: export.RoleCombined, URL: "https://files.example/book.pdf", MD5: md5, Pages: 41}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rc.ID != "ord_123" || rc.Status != "InProgress" || !rc.Draft || rc.Provider != "prodigi" {
		t.Errorf("%+v", rc)
	}
	r := (*log)[0]
	item := r.body["items"].([]any)[0].(map[string]any)
	asset := item["assets"].([]any)[0].(map[string]any)
	rcp := r.body["recipient"].(map[string]any)
	addr := rcp["address"].(map[string]any)
	if r.path != "/Orders" || r.body["idempotencyKey"] != "fp-001" || item["sku"] != "BOOK-FE-A4-L-HARD-G" || item["sizing"] != "fillPrintArea" ||
		asset["url"] != "https://files.example/book.pdf" || asset["md5Hash"] != md5 || asset["pageCount"] != float64(41) || asset["printArea"] != "default" ||
		rcp["name"] != "Erika Mustermann" || addr["countryCode"] != "DE" || addr["postalOrZipCode"] != "80331" || addr["townOrCity"] != "München" || addr["line1"] != "Musterstr. 1" {
		t.Errorf("order body: %+v", r.body)
	}
	// Calendars carry no pageCount.
	srv2, log2 := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"outcome":"Created","order":{"id":"o2","status":{"stage":"InProgress"}}}`)
	})
	if _, err := newP(srv2.URL).SubmitOrder(context.Background(), printapi.OrderRequest{Spec: cal, Ship: ship, Reference: "r",
		Assets: []printapi.Asset{{URL: "https://x/c.pdf", MD5: md5}}}); err != nil {
		t.Fatal(err)
	}
	a := (*log2)[0].body["items"].([]any)[0].(map[string]any)["assets"].([]any)[0].(map[string]any)
	if _, has := a["pageCount"]; has {
		t.Error("calendar asset must not carry pageCount")
	}
}

func TestSubmitOrderValidationAndNoRetry(t *testing.T) {
	var calls atomic.Int32
	srv, _ := server(t, func(r rec, w http.ResponseWriter) { calls.Add(1); w.WriteHeader(502) })
	p := newP(srv.URL)
	good := printapi.Asset{URL: "https://x/a.pdf", MD5: strings.Repeat("0", 32)}
	for name, req := range map[string]printapi.OrderRequest{
		"bad md5":   {Spec: cal, Ship: ship, Assets: []printapi.Asset{{URL: "u", MD5: "XYZ"}}},
		"no assets": {Spec: cal, Ship: ship},
		"no ship":   {Spec: cal, Assets: []printapi.Asset{good}},
		"two files": {Spec: cal, Ship: ship, Assets: []printapi.Asset{good, good}},
	} {
		if _, err := p.SubmitOrder(context.Background(), req); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if calls.Load() != 0 {
		t.Error("invalid orders must not reach the network")
	}
	if _, err := p.SubmitOrder(context.Background(), printapi.OrderRequest{Spec: cal, Ship: ship, Assets: []printapi.Asset{good}}); err == nil || calls.Load() != 1 {
		t.Errorf("order POST must not be retried: err=%v calls=%d", err, calls.Load())
	}
}

func TestStatusCancelProduct(t *testing.T) {
	outcome := "Cancelled"
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		switch {
		case strings.HasSuffix(r.path, "/actions/cancel"):
			io.WriteString(w, `{"outcome":"`+outcome+`"}`)
		case strings.HasPrefix(r.path, "/Orders/"):
			io.WriteString(w, `{"outcome":"Ok","order":{"id":"ord_9","status":{"stage":"Complete","details":{"downloads":"Ok"}}}}`)
		case strings.HasPrefix(r.path, "/Products/"):
			io.WriteString(w, `{"outcome":"Ok","product":{"sku":"X","description":"Undated A4 calendar"}}`)
		}
	})
	p := newP(srv.URL)
	st, err := p.GetOrderStatus(context.Background(), "ord_9")
	if err != nil || st.ID != "ord_9" || st.Status != "Complete" {
		t.Errorf("%+v %v", st, err)
	}
	if err := p.CancelOrder(context.Background(), "ord_9"); err != nil {
		t.Error(err)
	}
	outcome = "NotCancellable"
	if err := p.CancelOrder(context.Background(), "ord_9"); err == nil || !strings.Contains(err.Error(), "NotCancellable") {
		t.Errorf("%v", err)
	}
	pr, err := p.Product(context.Background(), "CALENDAR-A4-L-UNDATED")
	if err != nil || pr.Description != "Undated A4 calendar" {
		t.Errorf("%+v %v", pr, err)
	}
	var paths []string
	for _, r := range *log {
		paths = append(paths, r.method+" "+r.path)
	}
	want := "GET /Orders/ord_9|POST /Orders/ord_9/actions/cancel|POST /Orders/ord_9/actions/cancel|GET /Products/CALENDAR-A4-L-UNDATED"
	if strings.Join(paths, "|") != want {
		t.Errorf("paths %v", paths)
	}
}

func TestAssetSpec(t *testing.T) {
	as := New(Config{}).AssetSpec(book)
	if as.Mode != export.Combined || as.BleedMode != pdf.ThreeEdge {
		t.Errorf("%+v", as)
	}
}
