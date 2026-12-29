// Package checkout holds the order pipeline shared by the CLI and the editor:
// preflight gate, provider selection by landed price, provider-specific print
// files, the confirmation fingerprint and submission. Keeping it in one place
// guarantees that the GUI enforces exactly the rules of `fotopress order`.
package checkout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/layout"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/printapi/providers"
	"github.com/shaoyanji/fotopress/internal/project"
)

// Errors callers can test with errors.Is.
var (
	// ErrPreflight: a live order was requested but preflight reports errors.
	ErrPreflight = errors.New("checkout: preflight reports errors; a live order is refused")
	// ErrNeedsConfirmation: a live order needs the plan's fingerprint.
	ErrNeedsConfirmation = errors.New("checkout: live order needs explicit confirmation of the fingerprint")
	// ErrNoProvider: no provider has credentials.
	ErrNoProvider = errors.New(providers.NoneConfigured)
	// ErrNoQuote: no provider could quote the project.
	ErrNoQuote = errors.New("checkout: no provider can quote this project")
)

// Options configure planning.
type Options struct {
	Config         *config.Config
	HTTP           *http.Client
	Live           bool   // real, paid order; default is sandbox / draft
	Provider       string // "auto" (cheapest) or a provider name
	Quantity       int
	Ship           printapi.Address
	OutDir         string // directory for the PDFs; default a new temp dir
	NoOutputIntent bool
	QuoteTimeout   time.Duration
}

// ValidateShip reports a missing recipient field.
func ValidateShip(a printapi.Address) error {
	if a.Country == "" || a.Name == "" || a.Street1 == "" || a.City == "" || a.Postcode == "" {
		return errors.New("recipient incomplete: name, street, city, postcode and country are required")
	}
	return nil
}

// Quote prices a product across all configured providers (read-only).
func Quote(ctx context.Context, cfg *config.Config, hc *http.Client, spec printapi.ProductSpec, qty int, ship printapi.Address, timeout time.Duration) (printapi.Comparison, error) {
	provs, err := providers.Build(cfg, providers.Quote, hc)
	if err != nil {
		return printapi.Comparison{}, err
	}
	if len(provs) == 0 {
		return printapi.Comparison{}, ErrNoProvider
	}
	cmp := printapi.QuoteRouter{Providers: provs, FX: cfg.FX, Timeout: timeout}.Compare(ctx,
		printapi.QuoteRequest{Spec: spec, Quantity: qty, Ship: ship, Currency: "EUR"})
	return cmp, nil
}

// Plan is everything a user must see before confirming an order.
type Plan struct {
	Project     *project.Project
	Spec        printapi.ProductSpec
	Live        bool
	Quantity    int
	Ship        printapi.Address
	Preflight   project.Report
	Comparison  printapi.Comparison
	Winner      printapi.RankedQuote
	Provider    printapi.PrintProvider
	Cover       *layout.CoverDimensions
	Export      *export.Result
	Fingerprint string
}

// BuildPlan runs the preflight gate, quotes providers, exports the print files
// for the chosen provider and computes the confirmation fingerprint. Nothing
// is uploaded or ordered. When a live plan is refused because of preflight
// errors, the partially filled plan (with its report) is returned with
// ErrPreflight.
func BuildPlan(ctx context.Context, p *project.Project, o Options) (*Plan, error) {
	if err := ValidateShip(o.Ship); err != nil {
		return nil, err
	}
	qty := o.Quantity
	if qty < 1 {
		qty = 1
	}
	pl := &Plan{Project: p, Spec: printapi.SpecFromProject(p), Live: o.Live, Quantity: qty, Ship: o.Ship, Preflight: project.Preflight(p)}
	if o.Live && pl.Preflight.Errors > 0 {
		return pl, fmt.Errorf("%w (%d error(s))", ErrPreflight, pl.Preflight.Errors)
	}

	mode := providers.OrderSandbox
	if o.Live {
		mode = providers.OrderLive
	}
	provs, err := providers.Build(o.Config, mode, o.HTTP)
	if err != nil {
		return pl, err
	}
	if len(provs) == 0 {
		return pl, ErrNoProvider
	}
	if o.Provider != "" && o.Provider != "auto" {
		var one []printapi.PrintProvider
		for _, pr := range provs {
			if pr.Name() == o.Provider {
				one = append(one, pr)
			}
		}
		if len(one) == 0 {
			return pl, fmt.Errorf("provider %q is not configured", o.Provider)
		}
		provs = one
	}
	pl.Comparison = printapi.QuoteRouter{Providers: provs, FX: o.Config.FX, Timeout: o.QuoteTimeout}.Compare(ctx,
		printapi.QuoteRequest{Spec: pl.Spec, Quantity: qty, Ship: o.Ship, Currency: "EUR"})
	winner, ok := pl.Comparison.Cheapest()
	if !ok {
		return pl, ErrNoQuote
	}
	pl.Winner = winner
	for _, pr := range provs {
		if pr.Name() == winner.Provider {
			pl.Provider = pr
		}
	}

	dir := o.OutDir
	if dir == "" {
		if dir, err = os.MkdirTemp("", "fotopress-order-*"); err != nil {
			return pl, err
		}
	} else if err := os.MkdirAll(dir, 0o755); err != nil {
		return pl, err
	}
	as := pl.Provider.AssetSpec(pl.Spec)
	opt := export.Options{Mode: as.Mode, BleedMode: as.BleedMode, BleedMM: as.BleedMM, NoOutputIntent: o.NoOutputIntent}
	if cd, ok := pl.Provider.(printapi.CoverDimensioner); ok && p.Type == project.Photobook {
		dims, err := cd.CoverDimensions(ctx, pl.Spec)
		if err != nil {
			return pl, fmt.Errorf("%s did not return cover dimensions (needed for an exact spine): %w", pl.Provider.Name(), err)
		}
		pl.Cover, opt.Cover = &dims, &dims
	}
	if pl.Export, err = export.Export(p, dir, "order-"+pl.Provider.Name(), opt); err != nil {
		return pl, err
	}
	pl.Fingerprint = Fingerprint(winner, o.Ship, pl.Export.Files)
	return pl, nil
}

// Fingerprint binds a confirmation to the exact provider, SKU, price,
// address and print files.
func Fingerprint(q printapi.RankedQuote, ship printapi.Address, files []export.File) string {
	var b strings.Builder
	fmt.Fprintf(&b, "provider=%s\nsku=%s\nlanded=%s %s\neur=%s\n", q.Provider, q.SKU, q.Landed(), q.Currency, q.EUR)
	fmt.Fprintf(&b, "ship=%s|%s|%s|%s|%s|%s\n", ship.Name, ship.Street1, ship.Street2, ship.Postcode, ship.City, strings.ToUpper(ship.Country))
	for _, f := range files {
		fmt.Fprintf(&b, "file=%s|%s|%d\n", f.Role, f.SHA256, f.Pages)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Mode describes the plan for display.
func (pl *Plan) Mode() string {
	if pl.Live {
		return "LIVE - THIS WILL BE PRODUCED AND CHARGED"
	}
	return "SANDBOX / DRAFT (nothing is produced or charged)"
}

// Summary lists provider, SKU, price, address and file hashes.
func (pl *Plan) Summary() string {
	var b strings.Builder
	w := pl.Winner
	fmt.Fprintf(&b, "provider  %s\nsku       %s\nprice     %s %s  (print %s + shipping %s + tax %s) = %s EUR\n",
		w.Provider, w.SKU, w.Landed(), w.Currency, w.Items, w.Shipping, w.Tax, w.EUR)
	fmt.Fprintf(&b, "ship to   %s, %s, %s %s, %s\n", pl.Ship.Name, pl.Ship.Street1, pl.Ship.Postcode, pl.Ship.City, strings.ToUpper(pl.Ship.Country))
	for _, f := range pl.Export.Files {
		fmt.Fprintf(&b, "file      %-8s %s\n          sha256 %s\n", f.Role, f.Path, f.SHA256)
	}
	fmt.Fprintf(&b, "fingerprint %s\n", pl.Fingerprint)
	return b.String()
}

// Submit uploads the print files and places the order. A live plan needs
// zero preflight errors and confirm equal to the plan's fingerprint.
func (pl *Plan) Submit(ctx context.Context, confirm string, up printapi.AssetUploader) (printapi.OrderReceipt, error) {
	if pl.Fingerprint == "" || pl.Export == nil || pl.Provider == nil {
		return printapi.OrderReceipt{}, errors.New("checkout: plan is incomplete")
	}
	if pl.Live {
		if pl.Preflight.Errors > 0 {
			return printapi.OrderReceipt{}, ErrPreflight
		}
		if !strings.EqualFold(strings.TrimSpace(confirm), pl.Fingerprint) {
			return printapi.OrderReceipt{}, ErrNeedsConfirmation
		}
	}
	assets, err := printapi.UploadAssets(ctx, up, "orders", pl.Export.Files)
	if err != nil {
		return printapi.OrderReceipt{}, fmt.Errorf("uploading print files: %w", err)
	}
	rc, err := pl.Provider.SubmitOrder(ctx, printapi.OrderRequest{Spec: pl.Spec, Quantity: pl.Quantity, Ship: pl.Ship, Assets: assets, Reference: "fp-" + pl.Fingerprint[:12]})
	if err != nil {
		return printapi.OrderReceipt{}, fmt.Errorf("order failed: %w", err)
	}
	return rc, nil
}
