// Package gelato is the Gelato Order API v4 / Product API v3 adapter.
package gelato

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Default hosts. Gelato has a single host for orders; safe mode is expressed
// by orderType "draft", which Gelato stores without producing or charging.
const (
	OrdersURL   = "https://order.gelatoapis.com"
	ProductsURL = "https://product.gelatoapis.com"
)

// DefaultSKUs maps product keys to Gelato productUids.
// TODO(verify-sku): these are placeholders. Take real productUids from
// GET /v3/products (catalogue search) and override them in config.toml under
// [gelato.skus].
var DefaultSKUs = map[string]string{
	"calendar/a4-landscape": "calendar_pf_a4-landscape_pt_170-gsm-coated-silk_cl_4-0_ver", // TODO(verify-sku)
	"calendar/a4-portrait":  "calendar_pf_a4-portrait_pt_170-gsm-coated-silk_cl_4-0_ver",  // TODO(verify-sku)

	"photobook/a4-landscape/softcover": "photobooks-softcover_pf_a4-landscape_pt_170-gsm-coated-silk_cl_4-4_ccl_4-0_bt_glued-left_ct_matt-lamination_prt_1-0_ver", // TODO(verify-sku)
	"photobook/a4-landscape/hardcover": "photobooks-hardcover_pf_a4-landscape_pt_170-gsm-coated-silk_cl_4-4_ccl_4-0_bt_glued-left_ct_matt-lamination_prt_1-0_ver", // TODO(verify-sku)
	"photobook/a4-portrait/softcover":  "photobooks-softcover_pf_a4-portrait_pt_170-gsm-coated-silk_cl_4-4_ccl_4-0_bt_glued-left_ct_matt-lamination_prt_1-0_ver",  // TODO(verify-sku)
	"photobook/a4-portrait/hardcover":  "photobooks-hardcover_pf_a4-portrait_pt_170-gsm-coated-silk_cl_4-4_ccl_4-0_bt_glued-left_ct_matt-lamination_prt_1-0_ver",  // TODO(verify-sku)
}

// Config configures the adapter.
type Config struct {
	APIKey      string
	OrdersURL   string
	ProductsURL string
	OrderType   string // "draft" (default, safe) or "order"
	// VATPercent, if > 0, is added to quotes as tax on print + shipping.
	VATPercent float64
	SKUs       map[string]string
	HTTP       *http.Client
	Client     *printapi.Client
}

// Provider implements printapi.PrintProvider and printapi.CoverDimensioner.
type Provider struct {
	cfg      Config
	orders   string
	products string
	c        *printapi.Client
	skus     printapi.SKUTable
}

// New creates the provider. An empty or unknown OrderType means "draft".
func New(cfg Config) *Provider {
	orders, products := cfg.OrdersURL, cfg.ProductsURL
	if orders == "" {
		orders = OrdersURL
	}
	if products == "" {
		products = ProductsURL
	}
	if cfg.OrderType != "order" {
		cfg.OrderType = "draft"
	}
	c := cfg.Client
	if c == nil {
		c = &printapi.Client{HTTP: cfg.HTTP}
	}
	c.Provider = "gelato"
	return &Provider{cfg: cfg, orders: strings.TrimRight(orders, "/"), products: strings.TrimRight(products, "/"), c: c,
		skus: printapi.SKUTable{Defaults: DefaultSKUs, Overrides: cfg.SKUs}}
}

// Name implements printapi.PrintProvider.
func (p *Provider) Name() string { return "gelato" }

// Draft reports whether orders are placed as drafts.
func (p *Provider) Draft() bool { return p.cfg.OrderType != "order" }

// Supports implements printapi.PrintProvider.
func (p *Provider) Supports(spec printapi.ProductSpec) (string, bool) { return p.skus.Lookup(spec) }

// AssetSpec: one combined PDF; Gelato's "default" file holds cover and pages.
func (p *Provider) AssetSpec(printapi.ProductSpec) printapi.AssetSpec {
	return printapi.AssetSpec{Mode: export.Combined, BleedMode: pdf.ThreeEdge}
}

func (p *Provider) header() http.Header {
	h := http.Header{}
	h.Set("X-API-KEY", p.cfg.APIKey)
	return h
}

func splitName(full string) (first, last string) {
	f := strings.Fields(full)
	switch len(f) {
	case 0:
		return "", ""
	case 1:
		return f[0], f[0]
	}
	return f[0], strings.Join(f[1:], " ")
}

func recipient(a printapi.Address) map[string]any {
	first, last := splitName(a.Name)
	return map[string]any{
		"firstName": first, "lastName": last, "addressLine1": a.Street1, "addressLine2": a.Street2,
		"city": a.City, "state": a.State, "postCode": a.Postcode, "country": strings.ToUpper(a.Country), "email": a.Email, "phone": a.Phone,
	}
}

func product(sku string, spec printapi.ProductSpec, qty int, files []any) map[string]any {
	m := map[string]any{"itemReferenceId": "item-1", "productUid": sku, "quantity": qty}
	if spec.Type == project.Photobook {
		m["pageCount"] = spec.Pages
	}
	if files != nil {
		m["files"] = files
	}
	return m
}

func qty(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

type quoteResp struct {
	Quotes []struct {
		Products []struct {
			Price    any    `json:"price"`
			Currency string `json:"currency"`
			Quantity int    `json:"quantity"`
		} `json:"products"`
		ShipmentMethods []struct {
			Name            string `json:"name"`
			UID             string `json:"shipmentMethodUid"`
			Price           any    `json:"price"`
			Currency        string `json:"currency"`
			MinDeliveryDays int    `json:"minDeliveryDays"`
			MaxDeliveryDays int    `json:"maxDeliveryDays"`
		} `json:"shipmentMethods"`
	} `json:"quotes"`
}

// Quote implements printapi.PrintProvider via POST /v4/orders:quote. The
// cheapest shipment method is used.
func (p *Provider) Quote(ctx context.Context, req printapi.QuoteRequest) (printapi.Quote, error) {
	sku, ok := p.Supports(req.Spec)
	if !ok {
		return printapi.Quote{}, printapi.ErrUnsupported
	}
	cur := req.Currency
	if cur == "" {
		cur = "EUR"
	}
	body := map[string]any{
		"orderReferenceId":    "quote",
		"customerReferenceId": "fotopress",
		"currency":            cur,
		"allowMultipleQuotes": false,
		"recipient":           recipient(req.Ship),
		"products":            []any{product(sku, req.Spec, qty(req.Quantity), nil)},
	}
	var resp quoteResp
	if err := p.c.Do(ctx, http.MethodPost, p.orders+"/v4/orders:quote", p.header(), body, &resp, true); err != nil {
		return printapi.Quote{}, err
	}
	if len(resp.Quotes) == 0 {
		return printapi.Quote{}, errors.New("gelato: quote response contained no quotes")
	}
	q := resp.Quotes[0]
	var items printapi.Money
	qc := cur
	for _, pr := range q.Products {
		m, err := printapi.ParseMoney(pr.Price)
		if err != nil {
			return printapi.Quote{}, err
		}
		items += m
		if pr.Currency != "" {
			qc = pr.Currency
		}
	}
	if len(q.ShipmentMethods) == 0 {
		return printapi.Quote{}, errors.New("gelato: quote has no shipment methods")
	}
	best := -1
	var bestPrice printapi.Money
	for i, sm := range q.ShipmentMethods {
		m, err := printapi.ParseMoney(sm.Price)
		if err != nil {
			return printapi.Quote{}, err
		}
		if best < 0 || m < bestPrice {
			best, bestPrice = i, m
		}
	}
	sm := q.ShipmentMethods[best]
	if sm.Currency != "" && sm.Currency != qc {
		return printapi.Quote{}, fmt.Errorf("gelato: mixed currencies %s/%s in one quote", qc, sm.Currency)
	}
	days := sm.MaxDeliveryDays
	if days == 0 {
		days = sm.MinDeliveryDays
	}
	out := printapi.Quote{Provider: p.Name(), SKU: sku, Currency: qc, Items: items, Shipping: bestPrice, Days: days, ShippingMethod: sm.Name}
	if p.cfg.VATPercent > 0 {
		out.Tax = printapi.Money(math.Round(float64(items+bestPrice) * p.cfg.VATPercent / 100))
		out.Notes = []string{fmt.Sprintf("tax is an estimate: %.1f%% (config gelato.vat_percent) of print + shipping", p.cfg.VATPercent)}
	} else {
		// TODO(verify-sku): confirm whether Gelato quote prices include VAT for your destination.
		out.Notes = []string{"Gelato quotes carry no tax breakdown; VAT is not included (set vat_percent under [gelato] for a fair comparison)"}
	}
	return out, nil
}

type orderResp struct {
	ID                string `json:"id"`
	OrderType         string `json:"orderType"`
	FulfillmentStatus string `json:"fulfillmentStatus"`
	FinancialStatus   string `json:"financialStatus"`
}

// SubmitOrder implements printapi.PrintProvider via POST /v4/orders. In the
// default (draft) mode Gelato stores the order without producing it.
func (p *Provider) SubmitOrder(ctx context.Context, req printapi.OrderRequest) (printapi.OrderReceipt, error) {
	sku, ok := p.Supports(req.Spec)
	if !ok {
		return printapi.OrderReceipt{}, printapi.ErrUnsupported
	}
	if len(req.Assets) != 1 {
		return printapi.OrderReceipt{}, errors.New("gelato: exactly one combined PDF asset is required")
	}
	a := req.Assets[0]
	if err := printapi.CheckMD5(a.MD5); err != nil {
		return printapi.OrderReceipt{}, err
	}
	if req.Ship.Name == "" || req.Ship.Street1 == "" || req.Ship.City == "" || req.Ship.Postcode == "" || req.Ship.Country == "" {
		return printapi.OrderReceipt{}, errors.New("gelato: shipping name, street, city, postcode and country are required")
	}
	files := []any{map[string]any{"type": "default", "url": a.URL}}
	body := map[string]any{
		"orderType":           p.cfg.OrderType,
		"orderReferenceId":    req.Reference,
		"customerReferenceId": req.Reference,
		"currency":            "EUR",
		"items":               []any{product(sku, req.Spec, qty(req.Quantity), files)},
		"shippingAddress":     recipient(req.Ship),
	}
	var resp orderResp
	if err := p.c.Do(ctx, http.MethodPost, p.orders+"/v4/orders", p.header(), body, &resp, false); err != nil {
		return printapi.OrderReceipt{}, err
	}
	if resp.ID == "" {
		return printapi.OrderReceipt{}, errors.New("gelato: order response had no id")
	}
	return printapi.OrderReceipt{Provider: p.Name(), ID: resp.ID, Status: orDefault(resp.FulfillmentStatus, resp.OrderType), Draft: p.Draft()}, nil
}

func orDefault(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// GetOrderStatus implements printapi.PrintProvider via GET /v4/orders/{id}.
func (p *Provider) GetOrderStatus(ctx context.Context, id string) (printapi.OrderStatus, error) {
	var resp orderResp
	if err := p.c.Do(ctx, http.MethodGet, p.orders+"/v4/orders/"+url.PathEscape(id), p.header(), nil, &resp, true); err != nil {
		return printapi.OrderStatus{}, err
	}
	return printapi.OrderStatus{ID: resp.ID, Status: resp.FulfillmentStatus, Detail: "financial: " + resp.FinancialStatus + ", type: " + resp.OrderType}, nil
}

// CancelOrder implements printapi.PrintProvider via POST /v4/orders/{id}:cancel.
func (p *Provider) CancelOrder(ctx context.Context, id string) error {
	return p.c.Do(ctx, http.MethodPost, p.orders+"/v4/orders/"+url.PathEscape(id)+":cancel", p.header(), nil, nil, false)
}

// CoverDimensions implements printapi.CoverDimensioner using
// GET /v3/products/{productUid}/cover-dimensions?pageCount=N&measureUnit=mm. See
// ParseCoverDimensions for the response format.
func (p *Provider) CoverDimensions(ctx context.Context, spec printapi.ProductSpec) (layout.CoverDimensions, error) {
	sku, ok := p.Supports(spec)
	if !ok {
		return layout.CoverDimensions{}, printapi.ErrUnsupported
	}
	u := p.products + "/v3/products/" + url.PathEscape(sku) + "/cover-dimensions?pageCount=" + strconv.Itoa(spec.Pages) + "&measureUnit=mm"
	var m map[string]any
	if err := p.c.Do(ctx, http.MethodGet, u, p.header(), nil, &m, true); err != nil {
		return layout.CoverDimensions{}, err
	}
	return ParseCoverDimensions(m)
}

// ParseCoverDimensions converts a cover-dimensions response (mm) into
// layout.CoverDimensions. Gelato returns nested bounding boxes:
//
//	{"wraparoundInsideSize": {"width": 468, "height": 325, "thickness": 17, ...},
//	 "spineSize": {"width": 6, "height": 285, ...}}
//
// The total size is wraparoundInsideSize (falling back to wraparoundEdgeSize)
// and the spine is spineSize.width. Flat fields (contentWidth/contentHeight/
// bleed/spineWidth) are accepted as a fallback.
// TODO(verify-sku): confirm whether wraparoundInsideSize already includes bleed.
func ParseCoverDimensions(m map[string]any) (layout.CoverDimensions, error) {
	toF := func(v any) (float64, bool) {
		switch x := v.(type) {
		case float64:
			return x, true
		case string:
			f, err := strconv.ParseFloat(x, 64)
			return f, err == nil
		}
		return 0, false
	}
	nested := func(box, field string) (float64, bool) {
		b, ok := m[box].(map[string]any)
		if !ok {
			return 0, false
		}
		return toF(b[field])
	}
	valid := func(w, h, spine float64) bool { return w > 0 && h > 0 && spine >= 0 && !math.IsNaN(spine) }

	spine, okS := nested("spineSize", "width")
	for _, box := range []string{"wraparoundInsideSize", "wraparoundEdgeSize"} {
		w, okW := nested(box, "width")
		h, okH := nested(box, "height")
		if okW && okH && okS && valid(w, h, spine) {
			return layout.CoverDimensions{TotalW: w, TotalH: h, SpineMM: spine}, nil
		}
	}

	// Flat fallback.
	flat := func(keys ...string) (float64, bool) {
		for _, k := range keys {
			if f, ok := toF(m[k]); ok {
				return f, true
			}
		}
		return 0, false
	}
	w, okW := flat("contentWidth", "width")
	h, okH := flat("contentHeight", "height")
	spine, okS = flat("spineWidth", "spine")
	bleed, _ := flat("bleed")
	if okW && okH && okS && valid(w, h, spine) {
		return layout.CoverDimensions{TotalW: w + 2*bleed, TotalH: h + 2*bleed, SpineMM: spine}, nil
	}
	return layout.CoverDimensions{}, fmt.Errorf("gelato: unusable cover-dimensions response: %v", m)
}
