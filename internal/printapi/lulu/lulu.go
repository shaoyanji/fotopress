// Package lulu is the Lulu Print API adapter (OAuth2 client credentials).
package lulu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Base URLs. The sandbox is the default.
const (
	SandboxURL = "https://api.sandbox.lulu.com"
	LiveURL    = "https://api.lulu.com"
	tokenPath  = "/auth/realms/glasstree/protocol/openid-connect/token"

	// BleedMM is Lulu's required bleed: 0.125 inch on all four edges.
	BleedMM = 3.175
)

// DefaultPodPackages maps product keys to Lulu pod_package_ids.
// TODO(verify-sku): placeholders built from Lulu's naming scheme (trim size,
// colour, quality, binding, paper, finish). Confirm with POST
// /cover-dimensions/ or the Lulu pricing calculator and override in
// config.toml under [lulu.pod_packages].
var DefaultPodPackages = map[string]string{
	"photobook/a4-portrait/softcover": "0827X1169FCSTDPB080CW444GXX", // TODO(verify-sku)
	"photobook/a4-portrait/hardcover": "0827X1169FCSTDCW080CW444GXX", // TODO(verify-sku)
	"photobook/a5-portrait/softcover": "0583X0827FCSTDPB080CW444GXX", // TODO(verify-sku)
	"photobook/a5-portrait/hardcover": "0583X0827FCSTDCW080CW444GXX", // TODO(verify-sku)
}

// Config configures the adapter.
type Config struct {
	ClientKey, ClientSecret string
	BaseURL                 string // overrides Sandbox
	Sandbox                 bool
	ShippingLevel           string // default "MAIL"
	PodPackages             map[string]string
	HTTP                    *http.Client
	Client                  *printapi.Client
	Now                     func() time.Time // for token expiry tests
}

// Provider implements printapi.PrintProvider and printapi.CoverDimensioner.
type Provider struct {
	cfg  Config
	base string
	c    *printapi.Client
	skus printapi.SKUTable

	mu      sync.Mutex
	token   string
	expires time.Time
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
	if cfg.ShippingLevel == "" {
		cfg.ShippingLevel = "MAIL"
	}
	c := cfg.Client
	if c == nil {
		c = &printapi.Client{HTTP: cfg.HTTP}
	}
	c.Provider = "lulu"
	return &Provider{cfg: cfg, base: strings.TrimRight(base, "/"), c: c,
		skus: printapi.SKUTable{Defaults: DefaultPodPackages, Overrides: cfg.PodPackages}}
}

// Name implements printapi.PrintProvider.
func (p *Provider) Name() string { return "lulu" }

// Sandbox reports whether the adapter targets the sandbox.
func (p *Provider) Sandbox() bool { return strings.Contains(p.base, "sandbox") || p.cfg.Sandbox }

// Supports implements printapi.PrintProvider.
// Only photobooks are supported: Lulu needs a separate cover and interior
// file, which calendars do not have.
func (p *Provider) Supports(spec printapi.ProductSpec) (string, bool) {
	if spec.Type != project.Photobook {
		return "", false
	}
	return p.skus.Lookup(spec)
}

// AssetSpec: separate wraparound cover and single-page interior PDFs with
// 3.175 mm bleed on all four edges.
func (p *Provider) AssetSpec(printapi.ProductSpec) printapi.AssetSpec {
	return printapi.AssetSpec{Mode: export.Separate, BleedMode: pdf.FourEdge, BleedMM: BleedMM}
}

func (p *Provider) now() time.Time {
	if p.cfg.Now != nil {
		return p.cfg.Now()
	}
	return time.Now()
}

// accessToken returns a cached bearer token, fetching a new one with the
// client-credentials grant when missing or about to expire.
func (p *Provider) accessToken(ctx context.Context, force bool) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !force && p.token != "" && p.now().Before(p.expires.Add(-30*time.Second)) {
		return p.token, nil
	}
	if p.cfg.ClientKey == "" || p.cfg.ClientSecret == "" {
		return "", errors.New("lulu: client key and secret are not configured")
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	h := http.Header{}
	h.Set("Authorization", "Basic "+basicAuth(p.cfg.ClientKey, p.cfg.ClientSecret))
	var resp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	err := p.c.DoRaw(ctx, http.MethodPost, p.base+tokenPath, h, "application/x-www-form-urlencoded", []byte(form.Encode()), &resp, true)
	if err != nil {
		return "", fmt.Errorf("lulu: token request failed: %w", err)
	}
	if resp.AccessToken == "" {
		return "", errors.New("lulu: token response had no access_token")
	}
	if resp.ExpiresIn <= 0 {
		resp.ExpiresIn = 300
	}
	p.token = resp.AccessToken
	p.expires = p.now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	return p.token, nil
}

func basicAuth(user, pass string) string {
	return base64Std(user + ":" + pass)
}

// call performs an authenticated request, refreshing the token once on 401.
func (p *Provider) call(ctx context.Context, method, path string, in, out any, idempotent bool) error {
	for attempt := 0; ; attempt++ {
		tok, err := p.accessToken(ctx, attempt > 0)
		if err != nil {
			return err
		}
		h := http.Header{}
		h.Set("Authorization", "Bearer "+tok)
		err = p.c.Do(ctx, method, p.base+path, h, in, out, idempotent)
		var ae *printapi.APIError
		if attempt == 0 && errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
			continue
		}
		return err
	}
}

func address(a printapi.Address) map[string]any {
	return map[string]any{
		"name": a.Name, "street1": a.Street1, "street2": a.Street2, "city": a.City, "state_code": a.State,
		"country_code": strings.ToUpper(a.Country), "postcode": a.Postcode, "phone_number": a.Phone, "email": a.Email,
	}
}

func qty(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

type costResp struct {
	Currency      string `json:"currency"`
	TotalTax      any    `json:"total_tax"`
	TotalInclTax  any    `json:"total_cost_incl_tax"`
	TotalExclTax  any    `json:"total_cost_excl_tax"`
	LineItemCosts []struct {
		ExclTax any `json:"total_cost_excl_tax"`
	} `json:"line_item_costs"`
	ShippingCost struct {
		ExclTax any `json:"total_cost_excl_tax"`
	} `json:"shipping_cost"`
}

// Quote implements printapi.PrintProvider via POST /print-job-cost-calculations/.
func (p *Provider) Quote(ctx context.Context, req printapi.QuoteRequest) (printapi.Quote, error) {
	pod, ok := p.Supports(req.Spec)
	if !ok {
		return printapi.Quote{}, printapi.ErrUnsupported
	}
	if req.Ship.Country == "" {
		return printapi.Quote{}, errors.New("lulu: destination country required")
	}
	cur := req.Currency
	if cur == "" {
		cur = "EUR"
	}
	body := map[string]any{
		"line_items":       []any{map[string]any{"page_count": req.Spec.Pages, "pod_package_id": pod, "quantity": qty(req.Quantity)}},
		"shipping_address": address(req.Ship),
		"shipping_option":  p.cfg.ShippingLevel,
		"currency":         cur,
	}
	var r costResp
	if err := p.call(ctx, http.MethodPost, "/print-job-cost-calculations/", body, &r, true); err != nil {
		return printapi.Quote{}, err
	}
	var items printapi.Money
	for _, li := range r.LineItemCosts {
		m, err := printapi.ParseMoney(li.ExclTax)
		if err != nil {
			return printapi.Quote{}, err
		}
		items += m
	}
	ship, err := printapi.ParseMoney(r.ShippingCost.ExclTax)
	if err != nil {
		return printapi.Quote{}, err
	}
	tax, err := printapi.ParseMoney(r.TotalTax)
	if err != nil {
		return printapi.Quote{}, err
	}
	if total, err := printapi.ParseMoney(r.TotalInclTax); err == nil && total > 0 && items == 0 {
		items = total - ship - tax
	}
	qc := r.Currency
	if qc == "" {
		qc = cur
	}
	return printapi.Quote{Provider: p.Name(), SKU: pod, Currency: qc, Items: items, Shipping: ship, Tax: tax, ShippingMethod: p.cfg.ShippingLevel}, nil
}

// CoverDimensions implements printapi.CoverDimensioner via
// POST /cover-dimensions/ (unit "mm"). Lulu returns the flat cover size
// including bleed; the spine is derived from it and the page size.
func (p *Provider) CoverDimensions(ctx context.Context, spec printapi.ProductSpec) (layout.CoverDimensions, error) {
	pod, ok := p.Supports(spec)
	if !ok {
		return layout.CoverDimensions{}, printapi.ErrUnsupported
	}
	size, ok := project.Formats[spec.Format]
	if !ok {
		return layout.CoverDimensions{}, fmt.Errorf("lulu: unknown format %q", spec.Format)
	}
	body := map[string]any{"pod_package_id": pod, "interior_page_count": spec.Pages, "unit": "mm"}
	var r struct {
		Width  json.Number `json:"width"`
		Height json.Number `json:"height"`
		Unit   string      `json:"unit"`
	}
	if err := p.call(ctx, http.MethodPost, "/cover-dimensions/", body, &r, true); err != nil {
		return layout.CoverDimensions{}, err
	}
	w, err1 := strconv.ParseFloat(string(r.Width), 64)
	h, err2 := strconv.ParseFloat(string(r.Height), 64)
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return layout.CoverDimensions{}, fmt.Errorf("lulu: unusable cover-dimensions response %q x %q", r.Width, r.Height)
	}
	switch r.Unit {
	case "", "mm":
	case "pt":
		w, h = w*25.4/72, h*25.4/72
	case "in", "inch":
		w, h = w*25.4, h*25.4
	default:
		return layout.CoverDimensions{}, fmt.Errorf("lulu: unexpected unit %q", r.Unit)
	}
	wrap := (h - 2*BleedMM - size.H) / 2
	if wrap < 0 {
		wrap = 0
	}
	spine := w - 2*BleedMM - 2*size.W - 2*wrap
	if spine < 0 {
		return layout.CoverDimensions{}, fmt.Errorf("lulu: cover %.1f mm wide cannot hold two %.0f mm pages", w, size.W)
	}
	return layout.CoverDimensions{TotalW: w, TotalH: h, SpineMM: spine}, nil
}

type jobResp struct {
	ID     json.Number `json:"id"`
	Status struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	} `json:"status"`
}

// SubmitOrder implements printapi.PrintProvider via POST /print-jobs/. It
// needs separate cover and interior assets and is never retried.
func (p *Provider) SubmitOrder(ctx context.Context, req printapi.OrderRequest) (printapi.OrderReceipt, error) {
	pod, ok := p.Supports(req.Spec)
	if !ok {
		return printapi.OrderReceipt{}, printapi.ErrUnsupported
	}
	var cover, interior *printapi.Asset
	for i := range req.Assets {
		switch req.Assets[i].Role {
		case export.RoleCover:
			cover = &req.Assets[i]
		case export.RoleInterior:
			interior = &req.Assets[i]
		}
	}
	if cover == nil || interior == nil {
		return printapi.OrderReceipt{}, errors.New("lulu: separate cover and interior PDF assets are required")
	}
	if req.Ship.Name == "" || req.Ship.Street1 == "" || req.Ship.City == "" || req.Ship.Postcode == "" || req.Ship.Country == "" || req.Ship.Phone == "" {
		return printapi.OrderReceipt{}, errors.New("lulu: shipping name, street, city, postcode, country and phone are required")
	}
	body := map[string]any{
		"contact_email": req.Ship.Email,
		"external_id":   req.Reference,
		"line_items": []any{map[string]any{
			"external_id": req.Reference + "-1",
			"title":       req.Reference,
			"quantity":    qty(req.Quantity),
			"printable_normalization": map[string]any{
				"pod_package_id": pod,
				"cover":          map[string]any{"source_url": cover.URL},
				"interior":       map[string]any{"source_url": interior.URL},
			},
		}},
		"production_delay": 120,
		"shipping_address": address(req.Ship),
		"shipping_level":   p.cfg.ShippingLevel,
	}
	var r jobResp
	if err := p.call(ctx, http.MethodPost, "/print-jobs/", body, &r, false); err != nil {
		return printapi.OrderReceipt{}, err
	}
	if r.ID == "" {
		return printapi.OrderReceipt{}, errors.New("lulu: print job response had no id")
	}
	return printapi.OrderReceipt{Provider: p.Name(), ID: r.ID.String(), Status: r.Status.Name, Draft: p.Sandbox()}, nil
}

// GetOrderStatus implements printapi.PrintProvider via GET /print-jobs/{id}/.
func (p *Provider) GetOrderStatus(ctx context.Context, id string) (printapi.OrderStatus, error) {
	var r jobResp
	if err := p.call(ctx, http.MethodGet, "/print-jobs/"+url.PathEscape(id)+"/", nil, &r, true); err != nil {
		return printapi.OrderStatus{}, err
	}
	return printapi.OrderStatus{ID: r.ID.String(), Status: r.Status.Name, Detail: r.Status.Message}, nil
}

// CancelOrder cancels a print job via PUT /print-jobs/{id}/status/.
func (p *Provider) CancelOrder(ctx context.Context, id string) error {
	return p.call(ctx, http.MethodPut, "/print-jobs/"+url.PathEscape(id)+"/status/", map[string]any{"name": "CANCELED"}, nil, false)
}
