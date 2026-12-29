// Package providers builds the configured print providers.
package providers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/printapi/gelato"
	"github.com/shaoyanji/fotopress/internal/printapi/lulu"
	"github.com/shaoyanji/fotopress/internal/printapi/prodigi"
)

// Mode says how the providers will be used.
type Mode int

const (
	// Quote only reads prices; it never creates anything.
	Quote Mode = iota
	// OrderSandbox places sandbox/draft orders only.
	OrderSandbox
	// OrderLive places real, paid orders.
	OrderLive
)

// Build returns every provider whose credentials are configured. For order
// modes it enforces the sandbox/live contract:
//   - OrderSandbox refuses configurations that point at live endpoints
//     (Prodigi/Lulu sandbox=false) and always sends Gelato orders as drafts.
//   - OrderLive requires Prodigi/Lulu sandbox=false and sends Gelato orders as
//     real orders.
func Build(cfg *config.Config, mode Mode, hc *http.Client) ([]printapi.PrintProvider, error) {
	var out []printapi.PrintProvider
	var errs []error
	live := mode == OrderLive
	order := mode != Quote
	check := func(name string, sandbox bool, baseOverride string) {
		if !order {
			return
		}
		if baseOverride != "" {
			// A custom base URL is for mocks and proxies. In sandbox mode it must
			// not point at a real production host.
			if !live && !safeOverride(baseOverride) {
				errs = append(errs, fmt.Errorf("%s: base_url %q is neither a sandbox nor a local address; refusing to place sandbox orders there (use --live if it is intended)", name, baseOverride))
			}
			return
		}
		switch {
		case live && sandbox:
			errs = append(errs, fmt.Errorf("%s: --live requested but the config still has sandbox = true; set sandbox = false in [%s] to allow real orders", name, name))
		case !live && !sandbox:
			errs = append(errs, fmt.Errorf("%s: the config targets the live API (sandbox = false); pass --live to place real orders or set sandbox = true", name))
		}
	}

	if cfg.Prodigi.APIKey != "" {
		check("prodigi", cfg.Prodigi.Sandbox, cfg.Prodigi.BaseURL)
		out = append(out, prodigi.New(prodigi.Config{APIKey: cfg.Prodigi.APIKey, BaseURL: cfg.Prodigi.BaseURL, Sandbox: cfg.Prodigi.Sandbox,
			ShippingMethod: cfg.Prodigi.ShippingMethod, PageCountExcludesCover: cfg.Prodigi.PageCountExcludesCover, SKUs: cfg.Prodigi.SKUs, HTTP: hc}))
	}
	if cfg.Gelato.APIKey != "" {
		ot := "draft"
		if live {
			ot = "order"
		}
		if !order { // quoting never creates orders; keep the safe value anyway
			ot = "draft"
		}
		out = append(out, gelato.New(gelato.Config{APIKey: cfg.Gelato.APIKey, OrdersURL: cfg.Gelato.OrdersURL, ProductsURL: cfg.Gelato.ProductsURL,
			OrderType: ot, VATPercent: cfg.Gelato.VATPercent, SKUs: cfg.Gelato.SKUs, HTTP: hc}))
	}
	if cfg.Lulu.ClientKey != "" && cfg.Lulu.ClientSecret != "" {
		check("lulu", cfg.Lulu.Sandbox, cfg.Lulu.BaseURL)
		out = append(out, lulu.New(lulu.Config{ClientKey: cfg.Lulu.ClientKey, ClientSecret: cfg.Lulu.ClientSecret, BaseURL: cfg.Lulu.BaseURL,
			Sandbox: cfg.Lulu.Sandbox, ShippingLevel: cfg.Lulu.ShippingLevel, PodPackages: cfg.Lulu.PodPackages, HTTP: hc}))
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

func safeOverride(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.Contains(h, "sandbox") || strings.HasSuffix(h, ".test") || strings.HasSuffix(h, ".local")
}

// NoneConfigured is the hint shown when no provider has credentials.
const NoneConfigured = "no print provider is configured: set FOTOPRESS_PRODIGI_API_KEY, FOTOPRESS_GELATO_API_KEY or " +
	"FOTOPRESS_LULU_CLIENT_KEY + FOTOPRESS_LULU_CLIENT_SECRET, or add them to ~/.config/fotopress/config.toml (mode 0600)"
