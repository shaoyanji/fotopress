package checkout

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/printapi"
	"github.com/shaoyanji/fotopress/internal/project"
)

type noUpload struct{ called bool }

func (n *noUpload) Upload(context.Context, string, string) (printapi.Uploaded, error) {
	n.called = true
	return printapi.Uploaded{}, errors.New("must not be reached")
}

type stubProvider struct{ printapi.PrintProvider }

func plan(live bool, errs int) *Plan {
	return &Plan{
		Live: live, Fingerprint: strings.Repeat("ab", 32), Provider: stubProvider{},
		Export:    &export.Result{Files: []export.File{{Role: export.RoleCombined, Path: "/x.pdf", SHA256: "s"}}},
		Preflight: project.Report{Errors: errs},
	}
}

func TestSubmitGateRunsBeforeAnyUpload(t *testing.T) {
	up := &noUpload{}
	if _, err := plan(true, 2).Submit(context.Background(), strings.Repeat("ab", 32), up); !errors.Is(err, ErrPreflight) {
		t.Errorf("preflight errors must refuse a live order, got %v", err)
	}
	if _, err := plan(true, 0).Submit(context.Background(), "", up); !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("missing confirmation: %v", err)
	}
	if _, err := plan(true, 0).Submit(context.Background(), strings.Repeat("00", 32), up); !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("wrong confirmation: %v", err)
	}
	if _, err := (&Plan{}).Submit(context.Background(), "", up); err == nil {
		t.Error("incomplete plan accepted")
	}
	if up.called {
		t.Fatal("nothing may be uploaded before the gates pass")
	}
	// Sandbox plans need no confirmation: the first thing that happens is the upload.
	if _, err := plan(false, 3).Submit(context.Background(), "", up); err == nil || !up.called {
		t.Errorf("sandbox plan should proceed to the upload step: %v called=%v", err, up.called)
	}
}

func TestFingerprintBindsEverythingTheUserSees(t *testing.T) {
	q := printapi.RankedQuote{Quote: printapi.Quote{Provider: "gelato", SKU: "S", Currency: "EUR", Items: 700, Shipping: 350}, EUR: 1050}
	ship := printapi.Address{Name: "A", Street1: "B", City: "C", Postcode: "1", Country: "de"}
	files := []export.File{{Role: export.RoleCombined, SHA256: "aa", Pages: 13}}
	base := Fingerprint(q, ship, files)
	if len(base) != 64 || base != Fingerprint(q, ship, files) {
		t.Fatal("fingerprint must be a stable sha256")
	}
	variants := map[string]string{}
	q2 := q
	q2.Items++
	variants["price"] = Fingerprint(q2, ship, files)
	q3 := q
	q3.SKU = "T"
	variants["sku"] = Fingerprint(q3, ship, files)
	s2 := ship
	s2.Street1 = "other"
	variants["address"] = Fingerprint(q, s2, files)
	variants["file"] = Fingerprint(q, ship, []export.File{{Role: export.RoleCombined, SHA256: "ab", Pages: 13}})
	variants["pages"] = Fingerprint(q, ship, []export.File{{Role: export.RoleCombined, SHA256: "aa", Pages: 14}})
	q4 := q
	q4.Provider = "prodigi"
	variants["provider"] = Fingerprint(q4, ship, files)
	for what, fp := range variants {
		if fp == base {
			t.Errorf("changing the %s must change the fingerprint", what)
		}
	}
	if ValidateShip(ship) != nil || ValidateShip(printapi.Address{Name: "x"}) == nil {
		t.Error("ValidateShip")
	}
}
