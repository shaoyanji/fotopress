// Package config loads fotopress settings from ~/.config/fotopress/config.toml
// and FOTOPRESS_* environment variables. Secrets may live in either; a config
// file that contains secrets must not be readable by group or others.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrInsecurePermissions is returned when a config file holding secrets is
// readable by group or others.
var ErrInsecurePermissions = errors.New("config: file with secrets must be mode 0600")

// Prodigi settings.
type Prodigi struct {
	APIKey         string
	BaseURL        string // overrides the sandbox/live choice (tests, proxies)
	Sandbox        bool   // default true
	ShippingMethod string // default "Budget"
	// PageCountExcludesCover makes photobook pageCount the interior pages
	// only; by default the combined PDF's cover page is counted too.
	PageCountExcludesCover bool
	SKUs                   map[string]string
}

// Gelato settings.
type Gelato struct {
	APIKey      string
	OrdersURL   string // default https://order.gelatoapis.com
	ProductsURL string // default https://product.gelatoapis.com
	OrderType   string // "draft" (default) or "order"
	// VATPercent is added as tax to quotes: Gelato's quote carries no tax
	// breakdown, so without it the landed total would not be comparable.
	VATPercent float64
	SKUs       map[string]string
}

// Lulu settings.
type Lulu struct {
	ClientKey, ClientSecret string
	BaseURL                 string // overrides the sandbox/live choice
	Sandbox                 bool   // default true
	ShippingLevel           string // default "MAIL"
	PodPackages             map[string]string
}

// Uploader settings for S3-compatible object storage.
type Uploader struct {
	Endpoint      string // e.g. https://<account>.r2.cloudflarestorage.com or http://localhost:9000
	Region        string // "auto" for R2, default "us-east-1"
	Bucket        string
	AccessKey     string
	SecretKey     string
	PathStyle     bool   // default true for custom endpoints
	PublicBaseURL string // if set, objects are served from here instead of presigned URLs
	PresignTTL    int    // seconds, default 86400
}

// Recipient is the default shipping address.
type Recipient struct {
	Name, Street1, Street2, City, State, Postcode, Country, Email, Phone string
}

// LocalPrint settings.
type LocalPrint struct {
	Printer          string
	MediaTypes       map[string]string
	BorderlessSuffix string
}

// Config is the full configuration.
type Config struct {
	Prodigi    Prodigi
	Gelato     Gelato
	Lulu       Lulu
	Uploader   Uploader
	Recipient  Recipient
	LocalPrint LocalPrint
	FX         map[string]float64 // units of EUR per 1 unit of currency
	Path       string             // file the settings were read from, if any
}

// DefaultPath returns $XDG_CONFIG_HOME/fotopress/config.toml or
// ~/.config/fotopress/config.toml.
func DefaultPath() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "fotopress", "config.toml")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".config", "fotopress", "config.toml")
}

func defaults() Config {
	return Config{
		Prodigi:    Prodigi{Sandbox: true, ShippingMethod: "Budget", SKUs: map[string]string{}},
		Gelato:     Gelato{OrdersURL: "https://order.gelatoapis.com", ProductsURL: "https://product.gelatoapis.com", OrderType: "draft", SKUs: map[string]string{}},
		Lulu:       Lulu{Sandbox: true, ShippingLevel: "MAIL", PodPackages: map[string]string{}},
		Uploader:   Uploader{Region: "us-east-1", PathStyle: true, PresignTTL: 86400},
		Recipient:  Recipient{},
		LocalPrint: LocalPrint{MediaTypes: map[string]string{}},
		FX:         map[string]float64{},
	}
}

// Load reads path (default DefaultPath when empty); a missing file is not an
// error. env supplies overrides (pass os.Getenv).
func Load(path string, env func(string) string) (*Config, error) {
	if env == nil {
		env = os.Getenv
	}
	c := defaults()
	if path == "" {
		path = DefaultPath()
	}
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		default:
			tree, err := parseTOML(string(data))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if err := c.apply(tree); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			c.Path = path
			if c.hasFileSecrets() {
				st, err := os.Stat(path)
				if err != nil {
					return nil, err
				}
				if st.Mode().Perm()&0o077 != 0 {
					return nil, fmt.Errorf("%w: %s is %#o (run: chmod 600 %s)", ErrInsecurePermissions, path, st.Mode().Perm(), path)
				}
			}
		}
	}
	c.applyEnv(env)
	return &c, nil
}

func (c *Config) hasFileSecrets() bool {
	for _, s := range []string{c.Prodigi.APIKey, c.Gelato.APIKey, c.Lulu.ClientKey, c.Lulu.ClientSecret, c.Uploader.AccessKey, c.Uploader.SecretKey} {
		if s != "" {
			return true
		}
	}
	return false
}

func (c *Config) applyEnv(env func(string) string) {
	set := func(dst *string, name string) {
		if v := env(name); v != "" {
			*dst = v
		}
	}
	set(&c.Prodigi.APIKey, "FOTOPRESS_PRODIGI_API_KEY")
	set(&c.Gelato.APIKey, "FOTOPRESS_GELATO_API_KEY")
	set(&c.Lulu.ClientKey, "FOTOPRESS_LULU_CLIENT_KEY")
	set(&c.Lulu.ClientSecret, "FOTOPRESS_LULU_CLIENT_SECRET")
	set(&c.Uploader.AccessKey, "FOTOPRESS_S3_ACCESS_KEY")
	set(&c.Uploader.SecretKey, "FOTOPRESS_S3_SECRET_KEY")
	set(&c.Uploader.Endpoint, "FOTOPRESS_S3_ENDPOINT")
	set(&c.Uploader.Bucket, "FOTOPRESS_S3_BUCKET")
	set(&c.Uploader.Region, "FOTOPRESS_S3_REGION")
	set(&c.Uploader.PublicBaseURL, "FOTOPRESS_PUBLIC_BASE_URL")
}

type tbl map[string]any

func (t tbl) str(key string, dst *string) error {
	v, ok := t[key]
	if !ok {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("%s must be a string", key)
	}
	*dst = s
	return nil
}

func (t tbl) boolean(key string, dst *bool) error {
	v, ok := t[key]
	if !ok {
		return nil
	}
	b, ok := v.(bool)
	if !ok {
		return fmt.Errorf("%s must be true or false", key)
	}
	*dst = b
	return nil
}

func (t tbl) integer(key string, dst *int) error {
	v, ok := t[key]
	if !ok {
		return nil
	}
	i, ok := v.(int64)
	if !ok {
		return fmt.Errorf("%s must be an integer", key)
	}
	*dst = int(i)
	return nil
}

func (t tbl) strMap(key string, dst map[string]string) error {
	v, ok := t[key]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("%s must be a table", key)
	}
	for k, x := range m {
		s, ok := x.(string)
		if !ok {
			return fmt.Errorf("%s.%s must be a string", key, k)
		}
		dst[k] = s
	}
	return nil
}

func sub(root tbl, name string) (tbl, error) {
	v, ok := root[name]
	if !ok {
		return tbl{}, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("[%s] must be a table", name)
	}
	return tbl(m), nil
}

func (c *Config) apply(tree map[string]any) error {
	known := map[string]bool{"prodigi": true, "gelato": true, "lulu": true, "uploader": true, "recipient": true, "localprint": true, "fx": true}
	for k := range tree {
		if !known[k] {
			return fmt.Errorf("unknown section [%s]", k)
		}
	}
	root := tbl(tree)
	check := func(name string, t tbl, keys ...string) error {
		ok := map[string]bool{}
		for _, k := range keys {
			ok[k] = true
		}
		var bad []string
		for k := range t {
			if !ok[k] {
				bad = append(bad, k)
			}
		}
		sort.Strings(bad)
		if len(bad) > 0 {
			return fmt.Errorf("[%s]: unknown key(s) %s", name, strings.Join(bad, ", "))
		}
		return nil
	}
	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	t, err := sub(root, "prodigi")
	if err != nil {
		return err
	}
	collect(check("prodigi", t, "api_key", "base_url", "sandbox", "shipping_method", "page_count_excludes_cover", "skus"))
	collect(t.str("api_key", &c.Prodigi.APIKey))
	collect(t.str("base_url", &c.Prodigi.BaseURL))
	collect(t.boolean("sandbox", &c.Prodigi.Sandbox))
	collect(t.str("shipping_method", &c.Prodigi.ShippingMethod))
	collect(t.boolean("page_count_excludes_cover", &c.Prodigi.PageCountExcludesCover))
	collect(t.strMap("skus", c.Prodigi.SKUs))

	if t, err = sub(root, "gelato"); err != nil {
		return err
	}
	collect(check("gelato", t, "api_key", "orders_url", "products_url", "order_type", "vat_percent", "skus"))
	collect(t.str("api_key", &c.Gelato.APIKey))
	collect(t.str("orders_url", &c.Gelato.OrdersURL))
	collect(t.str("products_url", &c.Gelato.ProductsURL))
	collect(t.str("order_type", &c.Gelato.OrderType))
	if v, ok := t["vat_percent"]; ok {
		switch n := v.(type) {
		case float64:
			c.Gelato.VATPercent = n
		case int64:
			c.Gelato.VATPercent = float64(n)
		default:
			collect(fmt.Errorf("vat_percent must be a number"))
		}
		if c.Gelato.VATPercent < 0 || c.Gelato.VATPercent > 50 {
			collect(fmt.Errorf("vat_percent %v out of range", c.Gelato.VATPercent))
		}
	}
	collect(t.strMap("skus", c.Gelato.SKUs))

	if t, err = sub(root, "lulu"); err != nil {
		return err
	}
	collect(check("lulu", t, "client_key", "client_secret", "base_url", "sandbox", "shipping_level", "pod_packages"))
	collect(t.str("client_key", &c.Lulu.ClientKey))
	collect(t.str("client_secret", &c.Lulu.ClientSecret))
	collect(t.str("base_url", &c.Lulu.BaseURL))
	collect(t.boolean("sandbox", &c.Lulu.Sandbox))
	collect(t.str("shipping_level", &c.Lulu.ShippingLevel))
	collect(t.strMap("pod_packages", c.Lulu.PodPackages))

	if t, err = sub(root, "uploader"); err != nil {
		return err
	}
	collect(check("uploader", t, "endpoint", "region", "bucket", "access_key", "secret_key", "path_style", "public_base_url", "presign_ttl"))
	collect(t.str("endpoint", &c.Uploader.Endpoint))
	collect(t.str("region", &c.Uploader.Region))
	collect(t.str("bucket", &c.Uploader.Bucket))
	collect(t.str("access_key", &c.Uploader.AccessKey))
	collect(t.str("secret_key", &c.Uploader.SecretKey))
	collect(t.boolean("path_style", &c.Uploader.PathStyle))
	collect(t.str("public_base_url", &c.Uploader.PublicBaseURL))
	collect(t.integer("presign_ttl", &c.Uploader.PresignTTL))

	if t, err = sub(root, "recipient"); err != nil {
		return err
	}
	r := &c.Recipient
	collect(check("recipient", t, "name", "street1", "street2", "city", "state", "postcode", "country", "email", "phone"))
	for k, d := range map[string]*string{"name": &r.Name, "street1": &r.Street1, "street2": &r.Street2, "city": &r.City, "state": &r.State,
		"postcode": &r.Postcode, "country": &r.Country, "email": &r.Email, "phone": &r.Phone} {
		collect(t.str(k, d))
	}

	if t, err = sub(root, "localprint"); err != nil {
		return err
	}
	collect(check("localprint", t, "printer", "mediatype", "borderless_suffix"))
	collect(t.str("printer", &c.LocalPrint.Printer))
	collect(t.str("borderless_suffix", &c.LocalPrint.BorderlessSuffix))
	collect(t.strMap("mediatype", c.LocalPrint.MediaTypes))

	if t, err = sub(root, "fx"); err != nil {
		return err
	}
	for cur, v := range t {
		switch n := v.(type) {
		case float64:
			c.FX[strings.ToUpper(cur)] = n
		case int64:
			c.FX[strings.ToUpper(cur)] = float64(n)
		default:
			collect(fmt.Errorf("[fx] %s must be a number", cur))
		}
	}
	return errors.Join(errs...)
}
