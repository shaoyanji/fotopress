package printapi

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

// DefaultQuoteTimeout bounds a whole comparison.
const DefaultQuoteTimeout = 10 * time.Second

// QuoteRouter fans a quote request out to all providers and ranks the
// answers by landed total in EUR.
type QuoteRouter struct {
	Providers []PrintProvider
	// FX gives EUR per unit of a foreign currency (e.g. "USD": 0.92). Quotes
	// in EUR need no entry. Quotes in a currency without a rate are rejected.
	FX      map[string]float64
	Timeout time.Duration
}

// RankedQuote is a quote with its EUR landed total.
type RankedQuote struct {
	Quote
	EUR      Money // landed total (print + shipping + tax) in EUR
	Cheapest bool
}

// Comparison is the router's result.
type Comparison struct {
	Ranked []RankedQuote
	// Errors holds one entry per provider that could not quote, including
	// providers that do not support the product.
	Errors map[string]error
}

// Cheapest returns the winning quote.
func (c Comparison) Cheapest() (RankedQuote, bool) {
	if len(c.Ranked) == 0 {
		return RankedQuote{}, false
	}
	return c.Ranked[0], true
}

// ToEUR converts an amount using the FX table.
func ToEUR(m Money, currency string, fx map[string]float64) (Money, error) {
	if currency == "" || currency == "EUR" {
		return m, nil
	}
	rate, ok := fx[currency]
	if !ok || rate <= 0 {
		return 0, fmt.Errorf("no EUR exchange rate configured for %s", currency)
	}
	return Money(math.Round(float64(m) * rate)), nil
}

// Compare queries every provider concurrently under the router's timeout.
func (r QuoteRouter) Compare(ctx context.Context, req QuoteRequest) Comparison {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultQuoteTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if req.Currency == "" {
		req.Currency = "EUR"
	}

	type result struct {
		name string
		q    RankedQuote
		err  error
	}
	results := make(chan result, len(r.Providers))
	var wg sync.WaitGroup
	for _, p := range r.Providers {
		wg.Add(1)
		go func(p PrintProvider) {
			defer wg.Done()
			res := result{name: p.Name()}
			defer func() {
				if rec := recover(); rec != nil {
					res.err = fmt.Errorf("provider panicked: %v", rec)
				}
				results <- res
			}()
			sku, ok := p.Supports(req.Spec)
			if !ok {
				res.err = ErrUnsupported
				return
			}
			q, err := p.Quote(ctx, req)
			if err != nil {
				res.err = err
				return
			}
			if q.Provider == "" {
				q.Provider = p.Name()
			}
			if q.SKU == "" {
				q.SKU = sku
			}
			total, err := ToEUR(q.Landed(), q.Currency, r.FX)
			if err != nil {
				res.err = err
				return
			}
			if total <= 0 {
				res.err = fmt.Errorf("provider returned a non-positive total %s", q.Landed())
				return
			}
			res.q = RankedQuote{Quote: q, EUR: total}
		}(p)
	}
	wg.Wait()
	close(results)

	cmp := Comparison{Errors: map[string]error{}}
	for res := range results {
		if res.err != nil {
			cmp.Errors[res.name] = res.err
			continue
		}
		cmp.Ranked = append(cmp.Ranked, res.q)
	}
	sort.SliceStable(cmp.Ranked, func(i, j int) bool {
		a, b := cmp.Ranked[i], cmp.Ranked[j]
		if a.EUR != b.EUR {
			return a.EUR < b.EUR
		}
		if (a.Days == 0) != (b.Days == 0) {
			return b.Days == 0 // known delivery time wins a tie
		}
		if a.Days != b.Days {
			return a.Days < b.Days
		}
		return a.Provider < b.Provider
	})
	if len(cmp.Ranked) > 0 {
		cmp.Ranked[0].Cheapest = true
	}
	return cmp
}
