// Package printapi defines the print-provider abstraction: quotes, orders,
// the cheapest-landed-cost router and the S3-compatible asset uploader.
// Provider adapters live in the prodigi, gelato and lulu sub-packages.
package printapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/pdf"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Money is an amount in minor units (cents). Using integers avoids float
// rounding when summing print, shipping and tax.
type Money int64

// ParseMoney accepts "12.34", 12.34, json.Number or an int and rounds to cents.
func ParseMoney(v any) (Money, error) {
	switch x := v.(type) {
	case nil:
		return 0, nil
	case float64:
		return Money(math.Round(x * 100)), nil
	case int:
		return Money(x * 100), nil
	case int64:
		return Money(x * 100), nil
	case json.Number:
		return ParseMoney(string(x))
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, fmt.Errorf("printapi: invalid amount %q", x)
		}
		return Money(math.Round(f * 100)), nil
	}
	return 0, fmt.Errorf("printapi: unsupported amount type %T", v)
}

// String renders the amount with two decimals.
func (m Money) String() string {
	sign := ""
	if m < 0 {
		sign, m = "-", -m
	}
	return fmt.Sprintf("%s%d.%02d", sign, m/100, m%100)
}

// Address is a shipping address.
type Address struct {
	Name, Street1, Street2, City, State, Postcode, Country, Email, Phone string
}

// PlaceholderAddress returns a plausible address in the given country so
// price quotes can be requested before a real recipient is known. It must not
// be used for orders.
func PlaceholderAddress(country string) Address {
	country = strings.ToUpper(country)
	a := Address{Name: "Max Mustermann", Street1: "Hauptstrasse 1", Country: country, Email: "quote@example.com", Phone: "+49 30 123456"}
	switch country {
	case "DE":
		a.City, a.Postcode = "Berlin", "10115"
	case "AT":
		a.City, a.Postcode = "Wien", "1010"
	case "NL":
		a.City, a.Postcode = "Amsterdam", "1011 AB"
	case "FR":
		a.City, a.Postcode = "Paris", "75001"
	case "GB":
		a.City, a.Postcode = "London", "SW1A 1AA"
	case "US":
		a.City, a.State, a.Postcode = "New York", "NY", "10001"
	default:
		a.City, a.Postcode = "Capital", "00000"
	}
	return a
}

// ProductSpec identifies a product independent of any provider.
type ProductSpec struct {
	Type     project.Type
	Format   string // key of project.Formats
	Binding  project.Binding
	Pages    int // interior pages (books) or month sheets (calendars)
	PaperGSM int
}

// Key is the lookup key for SKU tables: "calendar/a4-landscape" or
// "photobook/a4-landscape/hardcover".
func (s ProductSpec) Key() string {
	k := string(s.Type) + "/" + s.Format
	if s.Type == project.Photobook && s.Binding != "" {
		k += "/" + string(s.Binding)
	}
	return k
}

// SpecFromProject derives the product spec of a project.
func SpecFromProject(p *project.Project) ProductSpec {
	s := ProductSpec{Type: p.Type, Format: p.Format, Binding: p.Binding, Pages: len(p.Pages), PaperGSM: p.PaperGSM}
	if p.Type == project.Calendar {
		s.Binding = ""
	}
	return s
}

// QuoteRequest asks a provider for a landed price.
type QuoteRequest struct {
	Spec     ProductSpec
	Quantity int
	Ship     Address
	Currency string // requested currency, default "EUR"
}

func (q QuoteRequest) qty() int {
	if q.Quantity < 1 {
		return 1
	}
	return q.Quantity
}

// Quote is a provider's price in its own currency.
type Quote struct {
	Provider       string
	SKU            string
	Currency       string
	Items          Money // printing
	Shipping       Money
	Tax            Money
	Days           int // estimated delivery in days, 0 if unknown
	ShippingMethod string
	Notes          []string
}

// Landed is the all-in price: print + shipping + tax.
func (q Quote) Landed() Money { return q.Items + q.Shipping + q.Tax }

// Asset is an uploaded print file.
type Asset struct {
	Role   export.Role
	URL    string
	MD5    string // 32 hex characters
	SHA256 string
	Pages  int
}

// OrderRequest places an order.
type OrderRequest struct {
	Spec      ProductSpec
	Quantity  int
	Ship      Address
	Assets    []Asset
	Reference string // idempotency / merchant reference
}

// OrderReceipt is returned when an order was accepted.
type OrderReceipt struct {
	Provider string
	ID       string
	Status   string
	Draft    bool // sandbox / draft: nothing will be produced or charged
}

// OrderStatus is the current state of an order.
type OrderStatus struct {
	ID     string
	Status string
	Detail string
}

// AssetSpec tells the exporter which files a provider expects.
type AssetSpec struct {
	Mode      export.Mode
	BleedMode pdf.BleedMode
	BleedMM   float64 // 0 = project default
}

// PrintProvider is implemented by every adapter.
type PrintProvider interface {
	Name() string
	// Supports reports whether the provider can print the spec and with which SKU.
	Supports(spec ProductSpec) (sku string, ok bool)
	Quote(ctx context.Context, req QuoteRequest) (Quote, error)
	SubmitOrder(ctx context.Context, req OrderRequest) (OrderReceipt, error)
	GetOrderStatus(ctx context.Context, orderID string) (OrderStatus, error)
	CancelOrder(ctx context.Context, orderID string) error
	// AssetSpec describes the print files the provider needs for the spec.
	AssetSpec(spec ProductSpec) AssetSpec
}

// CoverDimensioner is implemented by providers that report exact cover sizes.
type CoverDimensioner interface {
	CoverDimensions(ctx context.Context, spec ProductSpec) (layout.CoverDimensions, error)
}

// SKUTable resolves product keys to provider SKUs: user overrides first,
// then built-in defaults.
type SKUTable struct {
	Defaults  map[string]string
	Overrides map[string]string
}

// Lookup returns the SKU for a spec.
func (t SKUTable) Lookup(spec ProductSpec) (string, bool) {
	k := spec.Key()
	if v := t.Overrides[k]; v != "" {
		return v, true
	}
	v, ok := t.Defaults[k]
	return v, ok && v != ""
}

// ErrUnsupported is returned when a provider cannot print a spec.
var ErrUnsupported = errors.New("printapi: product not supported by this provider")
