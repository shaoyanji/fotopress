package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/shaoyanji/fotopress/internal/checkout"
	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/printapi"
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
	ship := printapi.PlaceholderAddress(*country)
	if r := cfg.Recipient; r.Country != "" && strings.EqualFold(r.Country, *country) && r.Postcode != "" {
		ship = recipientAddress(cfg)
	}
	cmp, err := checkout.Quote(ctx, cfg, httpClient(env), spec, *qty, ship, *timeout)
	if err != nil {
		return err
	}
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
	if checkout.ValidateShip(ship) != nil {
		return usageErr("recipient incomplete: set [recipient] in the config or pass --name --street1 --city --postcode --country")
	}

	pl, err := checkout.BuildPlan(ctx, p, checkout.Options{Config: cfg, HTTP: httpClient(env), Live: *live, Provider: *provName,
		Quantity: *qty, Ship: ship, OutDir: *outDir, NoOutputIntent: *noOI})
	if pl != nil {
		printPreflight(env, pl.Preflight)
		if len(pl.Comparison.Ranked) > 0 || len(pl.Comparison.Errors) > 0 {
			printComparison(env, pl.Comparison)
		}
		if pl.Cover != nil {
			fmt.Fprintf(env.Stdout, "cover     %s reports %.2f x %.2f mm, spine %.2f mm\n", pl.Provider.Name(), pl.Cover.TotalW, pl.Cover.TotalH, pl.Cover.SpineMM)
		}
	}
	switch {
	case errors.Is(err, checkout.ErrPreflight):
		return &exitError{ExitPreflight, "refusing a live order: " + err.Error()}
	case errors.Is(err, checkout.ErrNoQuote):
		return &exitError{ExitError, err.Error()}
	case errors.Is(err, checkout.ErrNoProvider):
		return err
	case err != nil && strings.Contains(err.Error(), "is not configured") && *provName != "auto":
		return usageErr("provider %q is not configured", *provName)
	case err != nil:
		return err
	}

	fmt.Fprintf(env.Stdout, "\norder     %s\n%s", pl.Mode(), pl.Summary())
	if *live && !strings.EqualFold(strings.TrimSpace(*confirm), pl.Fingerprint) {
		return &exitError{ExitNeedsOK, "live order not placed. To confirm exactly this provider, SKU, price, address and files, re-run with:\n  --live --confirm-sha256 " + pl.Fingerprint}
	}
	if *dryRun {
		fmt.Fprintln(env.Stdout, "dry run   nothing uploaded or submitted")
		return nil
	}
	var up printapi.AssetUploader = &printapi.S3Uploader{Cfg: cfg.Uploader, HTTP: env.HTTP}
	if env.Uploader != nil {
		up = env.Uploader
	}
	rc, err := pl.Submit(ctx, *confirm, up)
	if err != nil {
		return err
	}
	kind := "ORDER PLACED"
	if rc.Draft {
		kind = "sandbox/draft order created"
	}
	fmt.Fprintf(env.Stdout, "%s: %s order %s (status %s)\n", kind, rc.Provider, rc.ID, rc.Status)
	return nil
}

// skuSection names the config table that maps products to SKUs.
func skuSection(provider string) string {
	if provider == "lulu" {
		return "lulu.pod_packages"
	}
	return provider + ".skus"
}
