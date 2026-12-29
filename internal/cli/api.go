package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/printapi/providers"
	"github.com/shaoyanji/fotopress/internal/project"
)

// ---- quote ----

func cmdQuote(ctx context.Context, args []string, env *Env) error {
	fs := newFlags("quote", env)
	cfgPath := fs.String("config", "", "config file")
	projPath := fs.String("project", "", ".fpress.json to price")
	typ := fs.String("type", "", "without --project: photobook or calendar")
	format := fs.String("format", "a4-landscape", "without --project: page format")
	binding := fs.String("binding", "softcover", "without --project: softcover, hardcover, layflat")
	pages := fs.Int("pages", 0, "without --project: interior pages (calendars: 12)")
	gsm := fs.Int("paper-gsm", 170, "paper weight")
	country := fs.String("country", "DE", "destination country (ISO 3166-1 alpha-2)")
	qty := fs.Int("qty", 1, "copies")
	timeout := fs.Duration("timeout", printapi.DefaultQuoteTimeout, "overall timeout")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	spec, err := specFrom(*projPath, *typ, *format, *binding, *pages, *gsm)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(*cfgPath, env)
	if err != nil {
		return err
	}
	provs, err := providers.Build(cfg, providers.Quote, httpClient(env))
	if err != nil {
		return err
	}
	if len(provs) == 0 {
		return errors.New(providers.NoneConfigured)
	}
	ship := printapi.PlaceholderAddress(*country)
	if r := cfg.Recipient; r.Country != "" && strings.EqualFold(r.Country, *country) && r.Postcode != "" {
		ship = recipientAddress(cfg)
	}
	cmp := printapi.QuoteRouter{Providers: provs, FX: cfg.FX, Timeout: *timeout}.Compare(ctx,
		printapi.QuoteRequest{Spec: spec, Quantity: *qty, Ship: ship, Currency: "EUR"})
	fmt.Fprintf(env.Stdout, "product   %s, %d pages, to %s\n", spec.Key(), spec.Pages, strings.ToUpper(*country))
	printComparison(env, cmp)
	if len(cmp.Ranked) == 0 {
		return &exitError{ExitError, "no provider returned a quote"}
	}
	return nil
}

func printComparison(env *Env, cmp printapi.Comparison) {
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "#\tPROVIDER\tSKU\tPRINT\tSHIPPING\tTAX\tLANDED\tEUR TOTAL\tDAYS\t")
	for i, q := range cmp.Ranked {
		badge := ""
		if q.Cheapest {
			badge = "CHEAPEST"
		}
		days := "-"
		if q.Days > 0 {
			days = fmt.Sprint(q.Days)
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s %s\t%s EUR\t%s\t%s\n", i+1, q.Provider, q.SKU, q.Items, q.Shipping, q.Tax, q.Landed(), q.Currency, q.EUR, days, badge)
	}
	tw.Flush()
	for _, q := range cmp.Ranked {
		for _, n := range q.Notes {
			fmt.Fprintf(env.Stdout, "note      %s: %s\n", q.Provider, n)
		}
	}
	names := make([]string, 0, len(cmp.Errors))
	for n := range cmp.Errors {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if errors.Is(cmp.Errors[n], printapi.ErrUnsupported) {
			fmt.Fprintf(env.Stdout, "skipped   %s: product not in its SKU table (add it under [%s] in config.toml)\n", n, skuSection(n))
			continue
		}
		fmt.Fprintf(env.Stdout, "failed    %s: %v\n", n, cmp.Errors[n])
	}
}

func specFrom(projPath, typ, format, binding string, pages, gsm int) (printapi.ProductSpec, error) {
	if projPath != "" {
		p, err := project.Load(projPath)
		if err != nil {
			return printapi.ProductSpec{}, err
		}
		return printapi.SpecFromProject(p), nil
	}
	s := printapi.ProductSpec{Type: project.Type(typ), Format: format, Binding: project.Binding(binding), Pages: pages, PaperGSM: gsm}
	switch s.Type {
	case project.Calendar:
		s.Binding = ""
		if s.Pages == 0 {
			s.Pages = 12
		}
	case project.Photobook:
		if s.Pages < 2 {
			return s, usageErr("--pages is required for a photobook")
		}
	default:
		return s, usageErr("give --project, or --type photobook|calendar")
	}
	if _, ok := project.Formats[s.Format]; !ok {
		return s, usageErr("unknown --format %q", format)
	}
	return s, nil
}

func recipientAddress(cfg *config.Config) printapi.Address {
	r := cfg.Recipient
	return printapi.Address{Name: r.Name, Street1: r.Street1, Street2: r.Street2, City: r.City, State: r.State,
		Postcode: r.Postcode, Country: r.Country, Email: r.Email, Phone: r.Phone}
}

// ---- order ----

func cmdOrder(ctx context.Context, args []string, env *Env) error {
	fs := newFlags("order", env)
	cfgPath := fs.String("config", "", "config file")
	projPath := fs.String("project", "", ".fpress.json to order")
	provName := fs.String("provider", "auto", "auto (cheapest), prodigi, gelato or lulu")
	qty := fs.Int("qty", 1, "copies")
	live := fs.Bool("live", false, "place a REAL, PAID order (default: sandbox / draft)")
	confirm := fs.String("confirm-sha256", "", "order fingerprint printed by a previous run; required with --live")
	dryRun := fs.Bool("dry-run", false, "quote and export, but do not upload or submit")
	outDir := fs.String("out", "", "directory for the generated PDFs (default: a new temp dir)")
	noOI := fs.Bool("no-output-intent", false, "omit the sRGB output intent")
	name := fs.String("name", "", "recipient name")
	street1 := fs.String("street1", "", "recipient street")
	street2 := fs.String("street2", "", "recipient address line 2")
	city := fs.String("city", "", "recipient city")
	state := fs.String("state", "", "recipient state/region")
	postcode := fs.String("postcode", "", "recipient postcode")
	country := fs.String("country", "", "recipient country (ISO alpha-2)")
	email := fs.String("email", "", "recipient e-mail")
	phone := fs.String("phone", "", "recipient phone")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	p, err := loadProject(*projPath)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(*cfgPath, env)
	if err != nil {
		return err
	}
	ship := recipientAddress(cfg)
	for dst, v := range map[*string]string{&ship.Name: *name, &ship.Street1: *street1, &ship.Street2: *street2, &ship.City: *city,
		&ship.State: *state, &ship.Postcode: *postcode, &ship.Country: *country, &ship.Email: *email, &ship.Phone: *phone} {
		if v != "" {
			*dst = v
		}
	}
	if ship.Country == "" || ship.Name == "" || ship.Street1 == "" || ship.City == "" || ship.Postcode == "" {
		return usageErr("recipient incomplete: set [recipient] in the config or pass --name --street1 --city --postcode --country")
	}

	// Preflight gate.
	rep := project.Preflight(p)
	printPreflight(env, rep)
	if *live && rep.Errors > 0 {
		return &exitError{ExitPreflight, fmt.Sprintf("refusing a live order: preflight reports %d error(s)", rep.Errors)}
	}

	mode := providers.OrderSandbox
	if *live {
		mode = providers.OrderLive
	}
	provs, err := providers.Build(cfg, mode, httpClient(env))
	if err != nil {
		return err
	}
	if len(provs) == 0 {
		return errors.New(providers.NoneConfigured)
	}
	if *provName != "auto" {
		var one []printapi.PrintProvider
		for _, pr := range provs {
			if pr.Name() == *provName {
				one = append(one, pr)
			}
		}
		if len(one) == 0 {
			return usageErr("provider %q is not configured", *provName)
		}
		provs = one
	}

	spec := printapi.SpecFromProject(p)
	cmp := printapi.QuoteRouter{Providers: provs, FX: cfg.FX}.Compare(ctx, printapi.QuoteRequest{Spec: spec, Quantity: *qty, Ship: ship, Currency: "EUR"})
	printComparison(env, cmp)
	winner, ok := cmp.Cheapest()
	if !ok {
		return &exitError{ExitError, "no provider can quote this project"}
	}
	var prov printapi.PrintProvider
	for _, pr := range provs {
		if pr.Name() == winner.Provider {
			prov = pr
		}
	}

	// Build the provider-specific print files.
	dir := *outDir
	if dir == "" {
		if dir, err = os.MkdirTemp("", "fotopress-order-*"); err != nil {
			return err
		}
	} else if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	as := prov.AssetSpec(spec)
	opt := export.Options{Mode: as.Mode, BleedMode: as.BleedMode, BleedMM: as.BleedMM, NoOutputIntent: *noOI}
	if cd, ok := prov.(printapi.CoverDimensioner); ok && p.Type == project.Photobook {
		dims, err := cd.CoverDimensions(ctx, spec)
		if err != nil {
			return fmt.Errorf("%s did not return cover dimensions (needed for an exact spine): %w", prov.Name(), err)
		}
		opt.Cover = &dims
		fmt.Fprintf(env.Stdout, "cover     %s reports %.2f x %.2f mm, spine %.2f mm\n", prov.Name(), dims.TotalW, dims.TotalH, dims.SpineMM)
	}
	res, err := export.Export(p, dir, "order-"+prov.Name(), opt)
	if err != nil {
		return err
	}

	fp := fingerprint(winner, ship, res.Files)
	label := "SANDBOX / DRAFT (nothing is produced or charged)"
	if *live {
		label = "LIVE - THIS WILL BE PRODUCED AND CHARGED"
	}
	fmt.Fprintf(env.Stdout, "\norder     %s\n", label)
	fmt.Fprintf(env.Stdout, "provider  %s\nsku       %s\nprice     %s %s  (print %s + shipping %s + tax %s) = %s EUR\n",
		winner.Provider, winner.SKU, winner.Landed(), winner.Currency, winner.Items, winner.Shipping, winner.Tax, winner.EUR)
	fmt.Fprintf(env.Stdout, "ship to   %s, %s, %s %s, %s\n", ship.Name, ship.Street1, ship.Postcode, ship.City, strings.ToUpper(ship.Country))
	for _, f := range res.Files {
		fmt.Fprintf(env.Stdout, "file      %-8s %s\n          sha256 %s\n", f.Role, f.Path, f.SHA256)
	}
	fmt.Fprintf(env.Stdout, "fingerprint %s\n", fp)

	if *live && !strings.EqualFold(strings.TrimSpace(*confirm), fp) {
		return &exitError{ExitNeedsOK, "live order not placed. To confirm exactly this provider, SKU, price, address and files, re-run with:\n  --live --confirm-sha256 " + fp}
	}
	if *dryRun {
		fmt.Fprintln(env.Stdout, "dry run   nothing uploaded or submitted")
		return nil
	}

	var up printapi.AssetUploader = &printapi.S3Uploader{Cfg: cfg.Uploader, HTTP: env.HTTP}
	if env.Uploader != nil {
		up = env.Uploader
	}
	assets, err := printapi.UploadAssets(ctx, up, "orders", res.Files)
	if err != nil {
		return fmt.Errorf("uploading print files: %w", err)
	}
	rc, err := prov.SubmitOrder(ctx, printapi.OrderRequest{Spec: spec, Quantity: *qty, Ship: ship, Assets: assets, Reference: "fp-" + fp[:12]})
	if err != nil {
		return fmt.Errorf("order failed: %w", err)
	}
	kind := "ORDER PLACED"
	if rc.Draft {
		kind = "sandbox/draft order created"
	}
	fmt.Fprintf(env.Stdout, "%s: %s order %s (status %s)\n", kind, rc.Provider, rc.ID, rc.Status)
	return nil
}

// fingerprint binds a confirmation to the exact provider, SKU, price,
// address and print files.
func fingerprint(q printapi.RankedQuote, ship printapi.Address, files []export.File) string {
	var b strings.Builder
	fmt.Fprintf(&b, "provider=%s\nsku=%s\nlanded=%s %s\neur=%s\n", q.Provider, q.SKU, q.Landed(), q.Currency, q.EUR)
	fmt.Fprintf(&b, "ship=%s|%s|%s|%s|%s|%s\n", ship.Name, ship.Street1, ship.Street2, ship.Postcode, ship.City, strings.ToUpper(ship.Country))
	for _, f := range files {
		fmt.Fprintf(&b, "file=%s|%s|%d\n", f.Role, f.SHA256, f.Pages)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// skuSection names the config table that maps products to SKUs.
func skuSection(provider string) string {
	if provider == "lulu" {
		return "lulu.pod_packages"
	}
	return provider + ".skus"
}
