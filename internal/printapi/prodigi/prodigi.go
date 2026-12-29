// Package prodigi is the Prodigi Print API v4 adapter.
package prodigi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Base URLs. The sandbox is the default; orders there cost nothing.
const (
	SandboxURL = "https://api.sandbox.prodigi.com/v4.0"
	LiveURL    = "https://api.prodigi.com/v4.0"
)

// DefaultSKUs maps product keys to Prodigi SKUs. The calendar SKUs are the
// undated A4/A5 products (fotopress prints its own German dates).
// TODO(verify-sku): confirm every entry against GET /v4.0/Products/{sku} or
// the Prodigi catalogue; override them in config.toml under [prodigi.skus].
var DefaultSKUs = map[string]string{
	"calendar/a4-landscape": "CALENDAR-A4-L-UNDATED",
	"calendar/a5-landscape": "CALENDAR-A5-L-UNDATED",
	"calendar/a4-portrait":  "CALENDAR-A4-P-UNDATED", // TODO(verify-sku)
	"calendar/a5-portrait":  "CALENDAR-A5-P-UNDATED", // TODO(verify-sku)

	"photobook/a4-landscape/softcover": "BOOK-FE-A4-L-SOFT-G", // TODO(verify-sku)
	"photobook/a4-landscape/hardcover": "BOOK-FE-A4-L-HARD-G",
	"photobook/a4-landscape/layflat":   "BOOK-FE-A4-L-LF-G",
	"photobook/a4-portrait/softcover":  "BOOK-FE-A4-P-SOFT-G", // TODO(verify-sku)
	"photobook/a4-portrait/hardcover":  "BOOK-FE-A4-P-HARD-G",
	"photobook/a4-portrait/layflat":    "BOOK-FE-A4-P-LF-G",   // TODO(verify-sku)
	"photobook/a5-portrait/softcover":  "BOOK-FE-A5-P-SOFT-G", // TODO(verify-sku)
	"photobook/a5-portrait/hardcover":  "BOOK-FE-A5-P-HARD-G", // TODO(verify-sku)
}

// Config configures the adapter.
type Config struct {
	APIKey         string
	BaseURL        string // overrides Sandbox
	Sandbox        bool
	ShippingMethod string // default "Budget"
	// PageCountExcludesCover: when false (default) the pageCount of a combined
	// photobook PDF is interior pages + 1 (the cover page is part of the file).
	PageCountExcludesCover bool
	SKUs                   map[string]string
	HTTP                   *http.Client
	Client                 *printapi.Client // optional, for tests (retry delay)
}

// Provider implements printapi.PrintProvider.
type Provider struct {
	cfg  Config
	base string
	c    *printapi.Client
	skus printapi.SKUTable
}

// New creates the provider.
func New(cfg Config) *Provider {
	base := cfg.BaseURL
	if base == "" {
		base = LiveURL
		if cfg.Sandbox {
			base = SandboxURL
		}
	}
	if cfg.ShippingMethod == "" {
		cfg.ShippingMethod = "Budget"
	}
	c := cfg.Client
	if c == nil {
		c = &printapi.Client{HTTP: cfg.HTTP}
	}
	c.Provider = "prodigi"
	return &Provider{cfg: cfg, base: strings.TrimRight(base, "/"), c: c, skus: printapi.SKUTable{Defaults: DefaultSKUs, Overrides: cfg.SKUs}}
}

// Name implements printapi.PrintProvider.
func (p *Provider) Name() string { return "prodigi" }

// Sandbox reports whether the adapter targets the sandbox.
func (p *Provider) Sandbox() bool { return strings.Contains(p.base, "sandbox") || p.cfg.Sandbox }

// Supports implements printapi.PrintProvider.
func (p *Provider) Supports(spec printapi.ProductSpec) (string, bool) { return p.skus.Lookup(spec) }

// AssetSpec: one combined PDF, bleed on the outer three edges.
func (p *Provider) AssetSpec(printapi.ProductSpec) printapi.AssetSpec {
	return printapi.AssetSpec{Mode: export.Combined, BleedMode: pdf.ThreeEdge}
}

func (p *Provider) header() http.Header {
	h := http.Header{}
	h.Set("X-API-Key", p.cfg.APIKey)
	return h
}

type amount struct {
	Amount   any    `json:"amount"`
	Currency string `json:"currency"`
}

func (a *amount) money() (printapi.Money, error) {
	if a == nil {
		return 0, nil
	}
	return printapi.ParseMoney(a.Amount)
}

type quoteResp struct {
	Outcome string `json:"outcome"`
	Quotes  []struct {
		ShipmentMethod string `json:"shipmentMethod"`
		CostSummary    struct {
			Items     *amount `json:"items"`
			Shipping  *amount `json:"shipping"`
			TotalTax  *amount `json:"totalTax"`
			TotalCost *amount `json:"totalCost"`
		} `json:"costSummary"`
	} `json:"quotes"`
}

// Quote implements printapi.PrintProvider via POST /v4.0/Quotes.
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
		"shippingMethod":         p.cfg.ShippingMethod,
		"destinationCountryCode": strings.ToUpper(req.Ship.Country),
		"currencyCode":           cur,
		"items": []any{map[string]any{
			"sku": sku, "copies": qty(req.Quantity), "attributes": map[string]any{},
			"assets": []any{map[string]any{"printArea": "default"}},
		}},
	}
	if req.Spec.Type == project.Photobook {
		// Without pageCount Prodigi quotes the base-page minimum.
		area := body["items"].([]any)[0].(map[string]any)["assets"].([]any)[0].(map[string]any)
		area["pageCount"] = p.bookPageCount(req.Spec)
	}
	var resp quoteResp
	if err := p.c.Do(ctx, http.MethodPost, p.base+"/Quotes", p.header(), body, &resp, true); err != nil {
		return printapi.Quote{}, err
	}
	if len(resp.Quotes) == 0 {
		return printapi.Quote{}, fmt.Errorf("prodigi: quote outcome %q contained no quotes", resp.Outcome)
	}
	var best *printapi.Quote
	for _, rq := range resp.Quotes {
		cs := rq.CostSummary
		items, err := cs.Items.money()
		if err != nil {
			return printapi.Quote{}, err
		}
		ship, err := cs.Shipping.money()
		if err != nil {
			return printapi.Quote{}, err
		}
		tax, err := cs.TotalTax.money()
		if err != nil {
			return printapi.Quote{}, err
		}
		cc := cur
		for _, a := range []*amount{cs.Items, cs.Shipping, cs.TotalCost} {
			if a != nil && a.Currency != "" {
				cc = a.Currency
				break
			}
		}
		if cs.TotalCost != nil { // trust the provider's total; derive tax if it was not itemised
			total, err := cs.TotalCost.money()
			if err != nil {
				return printapi.Quote{}, err
			}
			if tax == 0 && total > items+ship {
				tax = total - items - ship
			}
		}
		q := printapi.Quote{Provider: p.Name(), SKU: sku, Currency: cc, Items: items, Shipping: ship, Tax: tax, ShippingMethod: rq.ShipmentMethod}
		if best == nil || q.Landed() < best.Landed() {
			c := q
			best = &c
		}
	}
	return *best, nil
}

// bookPageCount is the page count of the combined PDF for a photobook spec.
func (p *Provider) bookPageCount(spec printapi.ProductSpec) int {
	if p.cfg.PageCountExcludesCover {
		return spec.Pages
	}
	return spec.Pages + 1
}

func qty(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

type orderResp struct {
	Outcome string `json:"outcome"`
	Order   struct {
		ID     string `json:"id"`
		Status struct {
			Stage   string `json:"stage"`
			Details any    `json:"details"`
		} `json:"status"`
	} `json:"order"`
}

// SubmitOrder implements printapi.PrintProvider via POST /v4.0/Orders. The
// request is never retried automatically; the reference doubles as the
// provider-side idempotency key.
func (p *Provider) SubmitOrder(ctx context.Context, req printapi.OrderRequest) (printapi.OrderReceipt, error) {
	sku, ok := p.Supports(req.Spec)
	if !ok {
		return printapi.OrderReceipt{}, printapi.ErrUnsupported
	}
	if len(req.Assets) != 1 {
		return printapi.OrderReceipt{}, errors.New("prodigi: exactly one combined PDF asset is required")
	}
	a := req.Assets[0]
	if err := printapi.CheckMD5(a.MD5); err != nil {
		return printapi.OrderReceipt{}, err
	}
	asset := map[string]any{"printArea": "default", "url": a.URL, "md5Hash": a.MD5}
	if req.Spec.Type == project.Photobook {
		// pageCount must equal the page count of the PDF sent on this print area.
		if a.Pages > 0 {
			asset["pageCount"] = a.Pages
		} else {
			asset["pageCount"] = p.bookPageCount(req.Spec)
		}
	}
	if req.Ship.Name == "" || req.Ship.Street1 == "" || req.Ship.City == "" || req.Ship.Postcode == "" || req.Ship.Country == "" {
		return printapi.OrderReceipt{}, errors.New("prodigi: shipping name, street, city, postcode and country are required")
	}
	body := map[string]any{
		"merchantReference": req.Reference,
		"idempotencyKey":    req.Reference,
		"shippingMethod":    p.cfg.ShippingMethod,
		"recipient": map[string]any{
			"name": req.Ship.Name, "email": req.Ship.Email, "phoneNumber": req.Ship.Phone,
			"address": map[string]any{
				"line1": req.Ship.Street1, "line2": req.Ship.Street2, "postalOrZipCode": req.Ship.Postcode,
				"countryCode": strings.ToUpper(req.Ship.Country), "townOrCity": req.Ship.City, "stateOrCounty": req.Ship.State,
			},
		},
		"items": []any{map[string]any{
			"merchantReference": req.Reference + "-1", "sku": sku, "copies": qty(req.Quantity),
			"sizing": "fillPrintArea", "attributes": map[string]any{}, "assets": []any{asset},
		}},
	}
	var resp orderResp
	if err := p.c.Do(ctx, http.MethodPost, p.base+"/Orders", p.header(), body, &resp, false); err != nil {
		return printapi.OrderReceipt{}, err
	}
	if resp.Order.ID == "" {
		return printapi.OrderReceipt{}, fmt.Errorf("prodigi: order outcome %q returned no order id", resp.Outcome)
	}
	return printapi.OrderReceipt{Provider: p.Name(), ID: resp.Order.ID, Status: resp.Order.Status.Stage, Draft: p.Sandbox()}, nil
}

// GetOrderStatus implements printapi.PrintProvider via GET /v4.0/Orders/{id}.
func (p *Provider) GetOrderStatus(ctx context.Context, id string) (printapi.OrderStatus, error) {
	var resp orderResp
	if err := p.c.Do(ctx, http.MethodGet, p.base+"/Orders/"+url.PathEscape(id), p.header(), nil, &resp, true); err != nil {
		return printapi.OrderStatus{}, err
	}
	return printapi.OrderStatus{ID: resp.Order.ID, Status: resp.Order.Status.Stage, Detail: fmt.Sprint(resp.Order.Status.Details)}, nil
}

// CancelOrder implements printapi.PrintProvider via
// POST /v4.0/Orders/{id}/actions/cancel.
func (p *Provider) CancelOrder(ctx context.Context, id string) error {
	var resp struct {
		Outcome string `json:"outcome"`
	}
	if err := p.c.Do(ctx, http.MethodPost, p.base+"/Orders/"+url.PathEscape(id)+"/actions/cancel", p.header(), nil, &resp, false); err != nil {
		return err
	}
	if resp.Outcome != "" && !strings.EqualFold(resp.Outcome, "Cancelled") {
		return fmt.Errorf("prodigi: cancel outcome %q", resp.Outcome)
	}
	return nil
}

// Product is the catalogue entry returned by GET /v4.0/Products/{sku}.
type Product struct {
	SKU         string
	Description string
	Raw         map[string]any
}

// Product fetches a SKU's catalogue entry, e.g. to verify a configured SKU.
func (p *Provider) Product(ctx context.Context, sku string) (Product, error) {
	var resp struct {
		Outcome string         `json:"outcome"`
		Product map[string]any `json:"product"`
	}
	if err := p.c.Do(ctx, http.MethodGet, p.base+"/Products/"+url.PathEscape(sku), p.header(), nil, &resp, true); err != nil {
		return Product{}, err
	}
	if resp.Product == nil {
		return Product{}, fmt.Errorf("prodigi: product %q: outcome %q", sku, resp.Outcome)
	}
	d, _ := resp.Product["description"].(string)
	return Product{SKU: sku, Description: d, Raw: resp.Product}, nil
}
