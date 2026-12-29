package gelato

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

var cal = printapi.ProductSpec{Type: project.Calendar, Format: "a4-landscape", Pages: 12}
var book = printapi.ProductSpec{Type: project.Photobook, Format: "a4-landscape", Binding: project.Hardcover, Pages: 40}
var ship = printapi.Address{Name: "Erika Maria Mustermann", Street1: "Musterstr. 1", City: "Köln", Postcode: "50667", Country: "de", Email: "e@example.com", Phone: "+49 221 1"}

type rec struct {
	method, path, rawQuery, key string
	body                        map[string]any
}

func server(t *testing.T, h func(rec, http.ResponseWriter)) (*httptest.Server, *[]rec) {
	var log []rec
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		x := rec{method: r.Method, path: r.URL.Path, rawQuery: r.URL.RawQuery, key: r.Header.Get("X-API-KEY")}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &x.body); err != nil {
				t.Errorf("body not JSON: %v", err)
			}
		}
		log = append(log, x)
		h(x, w)
	}))
	t.Cleanup(srv.Close)
	return srv, &log
}

func newP(orders, products, orderType string) *Provider {
	return New(Config{APIKey: "gk", OrdersURL: orders, ProductsURL: products, OrderType: orderType, Client: &printapi.Client{Backoff: time.Nanosecond}})
}

func TestDefaultsAreSafe(t *testing.T) {
	p := New(Config{})
	if p.orders != OrdersURL || p.products != ProductsURL || !p.Draft() {
		t.Errorf("%+v", p)
	}
	if !New(Config{OrderType: "bogus"}).Draft() || New(Config{OrderType: "order"}).Draft() {
		t.Error("only an explicit \"order\" may leave draft mode")
	}
	if OrdersURL != "https://order.gelatoapis.com" || ProductsURL != "https://product.gelatoapis.com" {
		t.Error("hosts")
	}
}

func TestQuote(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"orderReferenceId":"quote","quotes":[{"id":"q1","fulfillmentCountry":"DE",
		 "products":[{"itemReferenceId":"item-1","productUid":"x","quantity":1,"price":12.9,"currency":"EUR"}],
		 "shipmentMethods":[
		   {"name":"Express","shipmentMethodUid":"express","price":"12.00","currency":"EUR","minDeliveryDays":1,"maxDeliveryDays":2},
		   {"name":"Standard","shipmentMethodUid":"normal","price":4.9,"currency":"EUR","minDeliveryDays":2,"maxDeliveryDays":5}]}]}`)
	})
	q, err := newP(srv.URL, srv.URL, "").Quote(context.Background(), printapi.QuoteRequest{Spec: book, Ship: ship, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	r := (*log)[0]
	prod := r.body["products"].([]any)[0].(map[string]any)
	rcp := r.body["recipient"].(map[string]any)
	if r.method != "POST" || r.path != "/v4/orders:quote" || r.key != "gk" || r.body["currency"] != "EUR" ||
		prod["pageCount"] != float64(40) || prod["quantity"] != float64(1) || !strings.HasPrefix(prod["productUid"].(string), "photobooks-hardcover_pf_a4-landscape") ||
		rcp["country"] != "DE" || rcp["postCode"] != "50667" || rcp["firstName"] != "Erika" || rcp["lastName"] != "Maria Mustermann" {
		t.Errorf("request %+v", r)
	}
	if q.Items != 1290 || q.Shipping != 490 || q.Days != 5 || q.ShippingMethod != "Standard" || q.Currency != "EUR" || q.Landed() != 1780 || len(q.Notes) == 0 {
		t.Errorf("%+v", q)
	}
	// Calendars carry no pageCount.
	srv2, log2 := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"quotes":[{"products":[{"price":9,"currency":"EUR"}],"shipmentMethods":[{"name":"n","price":3,"currency":"EUR"}]}]}`)
	})
	if _, err := newP(srv2.URL, srv2.URL, "").Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship}); err != nil {
		t.Fatal(err)
	}
	if _, has := (*log2)[0].body["products"].([]any)[0].(map[string]any)["pageCount"]; has {
		t.Error("calendar must not send pageCount")
	}
}

func TestQuoteMalformed(t *testing.T) {
	for name, body := range map[string]string{
		"no quotes":   `{"quotes":[]}`,
		"no shipping": `{"quotes":[{"products":[{"price":1,"currency":"EUR"}],"shipmentMethods":[]}]}`,
		"mixed":       `{"quotes":[{"products":[{"price":1,"currency":"EUR"}],"shipmentMethods":[{"price":1,"currency":"USD"}]}]}`,
		"bad price":   `{"quotes":[{"products":[{"price":"abc","currency":"EUR"}],"shipmentMethods":[{"price":1,"currency":"EUR"}]}]}`,
	} {
		srv, _ := server(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, body) })
		if _, err := newP(srv.URL, srv.URL, "").Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestOrderDraftByDefault(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"id":"ord-1","orderType":"draft","fulfillmentStatus":"created","financialStatus":"draft"}`)
	})
	md5 := strings.Repeat("c", 32)
	req := printapi.OrderRequest{Spec: book, Ship: ship, Reference: "fp-7", Assets: []printapi.Asset{{Role: export.RoleCombined, URL: "https://files/b.pdf", MD5: md5}}}
	rc, err := newP(srv.URL, srv.URL, "").SubmitOrder(context.Background(), req)
	if err != nil || rc.ID != "ord-1" || !rc.Draft || rc.Status != "created" {
		t.Fatalf("%+v %v", rc, err)
	}
	b := (*log)[0].body
	item := b["items"].([]any)[0].(map[string]any)
	file := item["files"].([]any)[0].(map[string]any)
	if (*log)[0].path != "/v4/orders" || b["orderType"] != "draft" || b["orderReferenceId"] != "fp-7" || item["pageCount"] != float64(40) ||
		file["type"] != "default" || file["url"] != "https://files/b.pdf" || b["shippingAddress"].(map[string]any)["postCode"] != "50667" {
		t.Errorf("%+v", b)
	}
	// Explicit live mode.
	rc, err = newP(srv.URL, srv.URL, "order").SubmitOrder(context.Background(), req)
	if err != nil || rc.Draft || (*log)[1].body["orderType"] != "order" {
		t.Errorf("live: %+v %v body=%v", rc, err, (*log)[1].body["orderType"])
	}
}

func TestOrderValidation(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(500) })
	p := newP(srv.URL, srv.URL, "")
	a := printapi.Asset{URL: "u", MD5: strings.Repeat("0", 32)}
	for _, req := range []printapi.OrderRequest{
		{Spec: book, Ship: ship, Assets: []printapi.Asset{{URL: "u", MD5: "bad"}}},
		{Spec: book, Ship: ship},
		{Spec: book, Assets: []printapi.Asset{a}},
	} {
		if _, err := p.SubmitOrder(context.Background(), req); err == nil {
			t.Errorf("accepted %+v", req)
		}
	}
	if len(*log) != 0 {
		t.Error("invalid orders reached the network")
	}
	if _, err := p.SubmitOrder(context.Background(), printapi.OrderRequest{Spec: book, Ship: ship, Assets: []printapi.Asset{a}}); err == nil || len(*log) != 1 {
		t.Errorf("order must not be retried: %v %d", err, len(*log))
	}
}

func TestStatusAndCancel(t *testing.T) {
	srv, log := server(t, func(r rec, w http.ResponseWriter) {
		if r.method == "GET" {
			io.WriteString(w, `{"id":"ord-1","fulfillmentStatus":"printed","financialStatus":"paid","orderType":"order"}`)
			return
		}
		w.WriteHeader(204)
	})
	p := newP(srv.URL, srv.URL, "")
	st, err := p.GetOrderStatus(context.Background(), "ord-1")
	if err != nil || st.Status != "printed" || !strings.Contains(st.Detail, "paid") {
		t.Errorf("%+v %v", st, err)
	}
	if err := p.CancelOrder(context.Background(), "ord-1"); err != nil {
		t.Error(err)
	}
	if (*log)[0].path != "/v4/orders/ord-1" || (*log)[1].method != "POST" || (*log)[1].path != "/v4/orders/ord-1:cancel" {
		t.Errorf("%+v", *log)
	}
}

// The nested bounding-box format Gelato actually returns.
const realCoverResponse = `{"productUid":"x","pageCount":40,"measureUnit":"mm",
 "wraparoundInsideSize":{"width":468.0,"height":325.0,"left":0,"top":0,"thickness":17},
 "wraparoundEdgeSize":{"width":474.0,"height":331.0,"left":0,"top":0,"thickness":20},
 "spineSize":{"width":6,"height":285.0,"left":231.0,"top":20}}`

func TestCoverDimensionsUseProductsHost(t *testing.T) {
	products, plog := server(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, realCoverResponse) })
	orders, olog := server(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(500) })
	d, err := newP(orders.URL, products.URL, "").CoverDimensions(context.Background(), book)
	if err != nil {
		t.Fatal(err)
	}
	r := (*plog)[0]
	if r.method != "GET" || !strings.HasPrefix(r.path, "/v3/products/photobooks-hardcover") || !strings.HasSuffix(r.path, "/cover-dimensions") ||
		r.key != "gk" {
		t.Errorf("request %+v", r)
	}
	q, _ := url.ParseQuery(r.rawQuery)
	if q.Get("pageCount") != "40" || q.Get("measureUnit") != "mm" || q.Has("pagesCount") {
		t.Errorf("query %v: the parameter is pageCount (singular)", q)
	}
	if len(*olog) != 0 {
		t.Error("cover dimensions must not hit the orders host")
	}
	if d.TotalW != 468 || d.TotalH != 325 || d.SpineMM != 6 {
		t.Errorf("%+v", d)
	}
	if _, err := newP(orders.URL, products.URL, "").CoverDimensions(context.Background(), printapi.ProductSpec{Type: project.Calendar, Format: "zz"}); err == nil {
		t.Error("unsupported spec accepted")
	}
}

func TestParseCoverDimensionsFormats(t *testing.T) {
	parse := func(js string) (layout.CoverDimensions, error) {
		var m map[string]any
		if err := json.Unmarshal([]byte(js), &m); err != nil {
			t.Fatal(err)
		}
		return ParseCoverDimensions(m)
	}
	if d, err := parse(realCoverResponse); err != nil || d.TotalW != 468 || d.TotalH != 325 || d.SpineMM != 6 {
		t.Errorf("nested: %+v %v", d, err)
	}
	// Edge size is used when the inside size is missing; numbers may be strings.
	if d, err := parse(`{"wraparoundEdgeSize":{"width":"474","height":"331"},"spineSize":{"width":"6"}}`); err != nil || d.TotalW != 474 || d.SpineMM != 6 {
		t.Errorf("edge fallback: %+v %v", d, err)
	}
	// Flat fields remain a fallback.
	if d, err := parse(`{"contentWidth":"620.5","contentHeight":"246","bleed":3,"spineWidth":12.4}`); err != nil || d.TotalW != 626.5 || d.TotalH != 252 || d.SpineMM != 12.4 {
		t.Errorf("flat: %+v %v", d, err)
	}
	// Nested wins over flat when both are present.
	if d, _ := parse(`{"wraparoundInsideSize":{"width":468,"height":325},"spineSize":{"width":6},"contentWidth":1,"contentHeight":1,"spineWidth":1}`); d.TotalW != 468 {
		t.Errorf("nested must win: %+v", d)
	}
	for _, bad := range []string{`{}`, `{"spineWidth":3}`, `{"wraparoundInsideSize":{"width":468,"height":325}}`, `{"wraparoundInsideSize":{"width":0,"height":325},"spineSize":{"width":6}}`, `{"wraparoundInsideSize":{"width":468,"height":325},"spineSize":{"width":-1}}`} {
		if _, err := parse(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestSKUOverride(t *testing.T) {
	p := New(Config{SKUs: map[string]string{"calendar/a4-landscape": "mine"}})
	if s, _ := p.Supports(cal); s != "mine" {
		t.Error(s)
	}
}

func TestVATEstimate(t *testing.T) {
	srv, _ := server(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"quotes":[{"products":[{"price":10.00,"currency":"EUR"}],"shipmentMethods":[{"name":"s","price":5.00,"currency":"EUR"}]}]}`)
	})
	p := New(Config{APIKey: "k", OrdersURL: srv.URL, ProductsURL: srv.URL, VATPercent: 19, Client: &printapi.Client{Backoff: time.Nanosecond}})
	q, err := p.Quote(context.Background(), printapi.QuoteRequest{Spec: cal, Ship: ship})
	if err != nil || q.Tax != 285 || q.Landed() != 1785 || !strings.Contains(q.Notes[0], "estimate") {
		t.Errorf("%+v %v", q, err)
	}
}
