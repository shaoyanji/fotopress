package editor

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/shaoyanji/fotopress/internal/checkout"
	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/printapi"
)

// CheckoutPhase is the step of the order dialog.
type CheckoutPhase int

const (
	CheckoutIdle CheckoutPhase = iota
	CheckoutQuoting
	CheckoutQuoted
	CheckoutPlanning
	CheckoutPlanned // files exported; summary shown; waiting for confirmation
	CheckoutSubmitting
	CheckoutDone
	CheckoutFailed
)

// Checkout is the state of the "Order Cheapest API" dialog.
type Checkout struct {
	Phase        CheckoutPhase
	Comparison   printapi.Comparison
	Plan         *checkout.Plan
	Receipt      printapi.OrderReceipt
	Err          error
	Ship         printapi.Address
	Qty          int
	Provider     string // "auto" or a provider name
	Live         bool
	Acknowledged bool
	planVersion  int
}

func recipientFromConfig(c *config.Config) printapi.Address {
	r := c.Recipient
	return printapi.Address{Name: r.Name, Street1: r.Street1, Street2: r.Street2, City: r.City, State: r.State,
		Postcode: r.Postcode, Country: r.Country, Email: r.Email, Phone: r.Phone}
}

// Checkout returns a copy of the order dialog state.
func (e *Editor) Checkout() Checkout { return e.co }

// SetShipTo, SetQuantity and SetProvider edit the order form. Changing any of
// them discards an existing plan and its confirmation.
func (e *Editor) SetShipTo(a printapi.Address) { e.co.Ship = a; e.resetPlan() }

// SetQuantity sets the number of copies.
func (e *Editor) SetQuantity(n int) {
	if n < 1 {
		n = 1
	}
	e.co.Qty = n
	e.resetPlan()
}

// SetProvider selects "auto" (cheapest) or a provider.
func (e *Editor) SetProvider(name string) {
	if name == "" {
		name = "auto"
	}
	e.co.Provider = name
	e.resetPlan()
}

func (e *Editor) resetPlan() {
	if e.co.Phase == CheckoutPlanned || e.co.Phase == CheckoutFailed || e.co.Phase == CheckoutDone {
		e.co.Phase, e.co.Plan, e.co.Acknowledged, e.co.Err = CheckoutQuoted, nil, false, nil
		if len(e.co.Comparison.Ranked) == 0 {
			e.co.Phase = CheckoutIdle
		}
	}
}

// ResetCheckout closes the dialog state.
func (e *Editor) ResetCheckout() {
	ship, qty, prov := e.co.Ship, e.co.Qty, e.co.Provider
	e.co = Checkout{Ship: ship, Qty: qty, Provider: prov}
}

// StartQuote runs the QuoteRouter against all configured providers in the
// background (read-only; nothing is ordered).
func (e *Editor) StartQuote() error {
	if e.co.Phase == CheckoutQuoting || e.co.Phase == CheckoutPlanning || e.co.Phase == CheckoutSubmitting {
		return errors.New("editor: another checkout step is running")
	}
	spec := printapi.SpecFromProject(e.Project())
	ship := e.co.Ship
	if ship.Country == "" {
		ship.Country = "DE"
	}
	if ship.Postcode == "" {
		ship = printapi.PlaceholderAddress(ship.Country)
	}
	cfg, qty := e.env.Config, e.co.Qty
	e.co.Phase, e.co.Err, e.co.Plan, e.co.Acknowledged = CheckoutQuoting, nil, nil, false
	e.spawn(func() func(*Editor) {
		cmp, err := checkout.Quote(context.Background(), cfg, nil, spec, qty, ship, printapi.DefaultQuoteTimeout)
		return func(e *Editor) {
			if err != nil {
				e.co.Phase, e.co.Err = CheckoutFailed, err
				return
			}
			e.co.Comparison, e.co.Phase = cmp, CheckoutQuoted
			if len(cmp.Ranked) == 0 {
				e.co.Phase, e.co.Err = CheckoutFailed, checkout.ErrNoQuote
			}
		}
	})
	return nil
}

// StartPlan quotes again for the chosen provider, exports the provider's print
// files and computes the confirmation fingerprint. Live plans are refused
// outright while preflight reports errors. Nothing is uploaded yet.
func (e *Editor) StartPlan(live bool) error {
	if e.co.Phase == CheckoutQuoting || e.co.Phase == CheckoutPlanning || e.co.Phase == CheckoutSubmitting {
		return errors.New("editor: another checkout step is running")
	}
	if err := checkout.ValidateShip(e.co.Ship); err != nil {
		return err
	}
	if live && e.Preflight().Errors > 0 {
		e.co.Phase, e.co.Err = CheckoutFailed, checkout.ErrPreflight
		return checkout.ErrPreflight
	}
	dir, err := tempOutDir(e, "order")
	if err != nil {
		return err
	}
	snap := e.Project().Clone()
	opt := checkout.Options{Config: e.env.Config, Live: live, Provider: e.co.Provider, Quantity: e.co.Qty, Ship: e.co.Ship, OutDir: dir}
	ver := e.ver
	e.co.Phase, e.co.Err, e.co.Plan, e.co.Acknowledged, e.co.Live = CheckoutPlanning, nil, nil, false, live
	e.spawn(func() func(*Editor) {
		pl, err := checkout.BuildPlan(context.Background(), snap, opt)
		return func(e *Editor) {
			if err != nil {
				e.co.Phase, e.co.Err = CheckoutFailed, err
				if pl != nil {
					e.co.Comparison = pl.Comparison
				}
				return
			}
			e.co.Plan, e.co.Comparison, e.co.Phase, e.co.planVersion = pl, pl.Comparison, CheckoutPlanned, ver
		}
	})
	return nil
}

// Acknowledge records the user's explicit confirmation of the displayed plan
// (provider, SKU, landed total, address and file hashes). It is only possible
// while a plan is shown for an unchanged project.
func (e *Editor) Acknowledge(ok bool) error {
	if e.co.Phase != CheckoutPlanned || e.co.Plan == nil {
		return errors.New("editor: there is no order plan to confirm")
	}
	if ok && e.co.planVersion != e.ver {
		return errors.New("editor: the project changed after the plan was made; plan again")
	}
	e.co.Acknowledged = ok
	return nil
}

// CanSubmit reports whether Submit would be accepted now, and why not.
func (e *Editor) CanSubmit() (bool, string) {
	co := e.co
	switch {
	case co.Phase != CheckoutPlanned || co.Plan == nil:
		return false, "make a plan first"
	case co.planVersion != e.ver:
		return false, "the project changed after the plan was made; plan again"
	case co.Plan.Live && co.Plan.Preflight.Errors > 0:
		return false, "preflight reports errors"
	case co.Plan.Live && !co.Acknowledged:
		return false, "confirm provider, SKU, price, address and files first"
	}
	return true, ""
}

// Submit uploads the print files and places the order. Live orders are held
// to the same rules as `fotopress order --live`: zero preflight errors, and
// the plan's fingerprint (shown to the user, and acknowledged) as
// confirmation.
func (e *Editor) Submit() error {
	if ok, why := e.CanSubmit(); !ok {
		switch {
		case strings.Contains(why, "preflight"):
			return checkout.ErrPreflight
		case strings.Contains(why, "confirm"):
			return checkout.ErrNeedsConfirmation
		}
		return errors.New("editor: " + why)
	}
	pl := e.co.Plan
	var up printapi.AssetUploader = e.env.Uploader
	if up == nil {
		up = &printapi.S3Uploader{Cfg: e.env.Config.Uploader}
	}
	e.co.Phase = CheckoutSubmitting
	confirm := ""
	if e.co.Acknowledged {
		confirm = pl.Fingerprint
	}
	e.spawn(func() func(*Editor) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		rc, err := pl.Submit(ctx, confirm, up)
		return func(e *Editor) {
			if err != nil {
				e.co.Phase, e.co.Err = CheckoutFailed, err
				return
			}
			e.co.Phase, e.co.Receipt = CheckoutDone, rc
		}
	})
	return nil
}
