package providers

import (
	"strings"
	"testing"

	"github.com/shaoyanji/fotopress/internal/config"
)

func cfg() *config.Config {
	c, _ := config.Load("/nonexistent", func(k string) string {
		return map[string]string{"FOTOPRESS_PRODIGI_API_KEY": "p", "FOTOPRESS_GELATO_API_KEY": "g",
			"FOTOPRESS_LULU_CLIENT_KEY": "k", "FOTOPRESS_LULU_CLIENT_SECRET": "s"}[k]
	})
	return c
}

func TestBuildOnlyConfigured(t *testing.T) {
	ps, err := Build(cfg(), Quote, nil)
	if err != nil || len(ps) != 3 {
		t.Fatalf("%d %v", len(ps), err)
	}
	empty, _ := config.Load("/nonexistent", func(string) string { return "" })
	if ps, err := Build(empty, Quote, nil); err != nil || len(ps) != 0 {
		t.Errorf("%d %v", len(ps), err)
	}
	onlyLulu, _ := config.Load("/nonexistent", func(k string) string { return map[string]string{"FOTOPRESS_LULU_CLIENT_KEY": "k"}[k] })
	if ps, _ := Build(onlyLulu, Quote, nil); len(ps) != 0 {
		t.Error("lulu needs key and secret")
	}
}

func TestSandboxModeRefusesLiveConfig(t *testing.T) {
	c := cfg()
	if _, err := Build(c, OrderSandbox, nil); err != nil {
		t.Fatalf("defaults are sandbox: %v", err)
	}
	c.Prodigi.Sandbox, c.Lulu.Sandbox = false, false
	_, err := Build(c, OrderSandbox, nil)
	if err == nil || !strings.Contains(err.Error(), "prodigi") || !strings.Contains(err.Error(), "lulu") || !strings.Contains(err.Error(), "--live") {
		t.Errorf("%v", err)
	}
	// Quotes are read-only and allowed against live APIs.
	if _, err := Build(c, Quote, nil); err != nil {
		t.Error(err)
	}
	if _, err := Build(c, OrderLive, nil); err != nil {
		t.Errorf("live with sandbox=false must work: %v", err)
	}
}

func TestLiveModeNeedsExplicitConfig(t *testing.T) {
	c := cfg() // sandbox = true by default
	if _, err := Build(c, OrderLive, nil); err == nil || !strings.Contains(err.Error(), "sandbox = false") {
		t.Errorf("%v", err)
	}
	// A base-URL override replaces the sandbox flag; for live orders anything goes.
	c.Prodigi.BaseURL, c.Lulu.BaseURL = "http://127.0.0.1:1", "http://127.0.0.1:1"
	if _, err := Build(c, OrderLive, nil); err != nil {
		t.Error(err)
	}
	if _, err := Build(c, OrderSandbox, nil); err != nil {
		t.Errorf("loopback override must be allowed in sandbox mode: %v", err)
	}
	c.Prodigi.BaseURL = "https://api.prodigi.com/v4.0"
	if _, err := Build(c, OrderSandbox, nil); err == nil || !strings.Contains(err.Error(), "neither a sandbox") {
		t.Errorf("production override must be refused in sandbox mode: %v", err)
	}
}
