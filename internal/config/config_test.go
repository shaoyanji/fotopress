package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `
# fotopress config
[prodigi]
api_key = "pk_test"        # secret
sandbox = true
shipping_method = 'Standard'

[prodigi.skus]
"calendar/a4-landscape" = "CALENDAR-A4-L-UNDATED"
"photobook/a4-landscape/hardcover" = "MY-BOOK-SKU"

[gelato]
order_type = "order"
vat_percent = 19

[lulu]
client_key = "ck"
client_secret = "cs"
sandbox = false
[lulu.pod_packages]
"photobook/a4-landscape/softcover" = "0827X1169FCSTDPB080CW444GXX"

[uploader]
endpoint = "http://localhost:9000"
bucket = "prints"
presign_ttl = 3_600
path_style = true

[fx]
USD = 0.92
GBP = 1.17
CHF = 1

[localprint]
printer = "Epson_P900"
[localprint.mediatype]
glossy = "Photo Paper Glossy"
`

func write(t *testing.T, content string, mode os.FileMode) string {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func noEnv(string) string { return "" }

func TestLoadSample(t *testing.T) {
	c, err := Load(write(t, sample, 0o600), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if c.Prodigi.APIKey != "pk_test" || !c.Prodigi.Sandbox || c.Prodigi.ShippingMethod != "Standard" ||
		c.Prodigi.SKUs["calendar/a4-landscape"] != "CALENDAR-A4-L-UNDATED" || c.Prodigi.SKUs["photobook/a4-landscape/hardcover"] != "MY-BOOK-SKU" {
		t.Errorf("prodigi %+v", c.Prodigi)
	}
	if c.Gelato.VATPercent != 19 || c.Gelato.OrderType != "order" || c.Gelato.OrdersURL != "https://order.gelatoapis.com" || c.Gelato.ProductsURL != "https://product.gelatoapis.com" {
		t.Errorf("gelato %+v", c.Gelato)
	}
	if c.Lulu.Sandbox || c.Lulu.ClientSecret != "cs" || c.Lulu.PodPackages["photobook/a4-landscape/softcover"] == "" || c.Lulu.ShippingLevel != "MAIL" {
		t.Errorf("lulu %+v", c.Lulu)
	}
	if c.Uploader.PresignTTL != 3600 || c.Uploader.Region != "us-east-1" || !c.Uploader.PathStyle || c.Uploader.Bucket != "prints" {
		t.Errorf("uploader %+v", c.Uploader)
	}
	if c.FX["USD"] != 0.92 || c.FX["CHF"] != 1 || c.LocalPrint.MediaTypes["glossy"] != "Photo Paper Glossy" || c.LocalPrint.Printer != "Epson_P900" {
		t.Errorf("fx/localprint %+v %+v", c.FX, c.LocalPrint)
	}
}

func TestSafeDefaultsWithoutFile(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "missing.toml"), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Prodigi.Sandbox || !c.Lulu.Sandbox || c.Gelato.OrderType != "draft" {
		t.Errorf("defaults must be sandbox/draft: %+v %+v %+v", c.Prodigi, c.Lulu, c.Gelato)
	}
}

func TestPermissionsEnforcedOnlyWhenSecretsPresent(t *testing.T) {
	_, err := Load(write(t, sample, 0o644), noEnv)
	if !errors.Is(err, ErrInsecurePermissions) || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("want ErrInsecurePermissions, got %v", err)
	}
	if _, err := Load(write(t, sample, 0o640), noEnv); !errors.Is(err, ErrInsecurePermissions) {
		t.Errorf("group-readable must fail: %v", err)
	}
	// No secrets in the file: any mode is fine.
	if _, err := Load(write(t, "[uploader]\nbucket = \"b\"\n[fx]\nUSD = 0.9\n", 0o644), noEnv); err != nil {
		t.Errorf("secret-free config rejected: %v", err)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	env := map[string]string{"FOTOPRESS_PRODIGI_API_KEY": "from_env", "FOTOPRESS_S3_SECRET_KEY": "s3secret", "FOTOPRESS_S3_BUCKET": "envbucket"}
	c, err := Load(write(t, sample, 0o600), func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.Prodigi.APIKey != "from_env" || c.Uploader.SecretKey != "s3secret" || c.Uploader.Bucket != "envbucket" {
		t.Errorf("%+v %+v", c.Prodigi, c.Uploader)
	}
	// Secrets supplied only through the environment never trigger the permission check.
	if _, err := Load(write(t, "[uploader]\nbucket='x'\n", 0o644), func(k string) string { return env[k] }); err != nil {
		t.Error(err)
	}
}

func TestInvalidConfigs(t *testing.T) {
	cases := map[string]string{
		"unknown section": "[nope]\na = 1\n",
		"unknown key":     "[prodigi]\napi_kee = \"x\"\n",
		"wrong type":      "[prodigi]\nsandbox = \"yes\"\n",
		"bad toml":        "[prodigi\n",
		"no equals":       "[prodigi]\njust text\n",
		"duplicate key":   "[prodigi]\nsandbox = true\nsandbox = false\n",
		"bad fx":          "[fx]\nUSD = \"x\"\n",
		"array of tables": "[[prodigi]]\n",
		"sku not string":  "[prodigi.skus]\na = 1\n",
	}
	for name, src := range cases {
		if _, err := Load(write(t, src, 0o600), noEnv); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestTOMLValues(t *testing.T) {
	m, err := parseTOML("a = [ \"x,y\", 'z' ]\nb = -2.5\nc = 10_000\nd = \"q\\\"uote # not comment\" # real comment\n[t.\"k.with.dot\"]\ne = true\n")
	if err != nil {
		t.Fatal(err)
	}
	a := m["a"].([]any)
	if len(a) != 2 || a[0] != "x,y" || a[1] != "z" || m["b"] != -2.5 || m["c"] != int64(10000) || m["d"] != `q"uote # not comment` {
		t.Errorf("%#v", m)
	}
	if m["t"].(map[string]any)["k.with.dot"].(map[string]any)["e"] != true {
		t.Errorf("%#v", m["t"])
	}
}
