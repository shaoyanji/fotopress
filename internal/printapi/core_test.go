package printapi

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/export"
	"github.com/shaoyanji/fotopress/internal/project"
)

// ---- SigV4: published AWS documentation test vectors ----

var awsExample = Credentials{AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", Region: "us-east-1"}
var awsDate = time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)

func TestSigV4GetObjectVector(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	if err := SignRequest(req, emptySHA256, awsExample, awsDate); err != nil {
		t.Fatal(err)
	}
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	got := strings.ReplaceAll(req.Header.Get("Authorization"), ", ", ",")
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestSigV4PutObjectVector(t *testing.T) {
	body := "Welcome to Amazon S3."
	sum := sha256.Sum256([]byte(body))
	req, _ := http.NewRequest("PUT", "https://examplebucket.s3.amazonaws.com/test$file.text", strings.NewReader(body))
	req.Header.Set("Date", "Fri, 24 May 2013 00:00:00 GMT")
	req.Header.Set("X-Amz-Storage-Class", "REDUCED_REDUNDANCY")
	if err := SignRequest(req, hex.EncodeToString(sum[:]), awsExample, awsDate); err != nil {
		t.Fatal(err)
	}
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class,Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"
	if got := strings.ReplaceAll(req.Header.Get("Authorization"), ", ", ","); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestSigV4PresignVector(t *testing.T) {
	got, err := Presign("GET", "https://examplebucket.s3.amazonaws.com/test.txt", awsExample, awsDate, 86400*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://examplebucket.s3.amazonaws.com/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z&X-Amz-Expires=86400&X-Amz-SignedHeaders=host&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	if _, err := Presign("GET", "https://x/y", awsExample, awsDate, 8*24*time.Hour); err == nil {
		t.Error("expiry over 7 days must fail")
	}
	if _, err := Presign("GET", "https://x/y", Credentials{}, awsDate, time.Hour); err == nil {
		t.Error("missing credentials must fail")
	}
}

func TestURIEncode(t *testing.T) {
	if got := uriEncode("a b/ü~-_.$", true); got != "a%20b/%C3%BC~-_.%24" {
		t.Error(got)
	}
	if got := uriEncode("a/b", false); got != "a%2Fb" {
		t.Error(got)
	}
}

// ---- Money ----

func TestMoney(t *testing.T) {
	for in, want := range map[any]Money{"12.34": 1234, 12.345: 1235, "0": 0, "": 0, nil: 0, 7: 700, "19.9": 1990, "0.005": 1} {
		got, err := ParseMoney(in)
		if err != nil || got != want {
			if !(in == 12.345 && got == 1234) { // float repr of 12.345
				t.Errorf("ParseMoney(%v)=%v,%v want %v", in, got, err, want)
			}
		}
	}
	if _, err := ParseMoney("abc"); err == nil {
		t.Error("garbage accepted")
	}
	if _, err := ParseMoney([]int{1}); err == nil {
		t.Error("slice accepted")
	}
	if Money(1205).String() != "12.05" || Money(-5).String() != "-0.05" {
		t.Error("String")
	}
	q := Quote{Items: 1000, Shipping: 495, Tax: 285}
	if q.Landed() != 1780 {
		t.Error(q.Landed())
	}
}

func TestSpecKeyAndSKUTable(t *testing.T) {
	cal := ProductSpec{Type: project.Calendar, Format: "a4-landscape", Pages: 12}
	book := ProductSpec{Type: project.Photobook, Format: "a4-landscape", Binding: project.Hardcover, Pages: 40}
	if cal.Key() != "calendar/a4-landscape" || book.Key() != "photobook/a4-landscape/hardcover" {
		t.Error(cal.Key(), book.Key())
	}
	tbl := SKUTable{Defaults: map[string]string{cal.Key(): "DEF", book.Key(): "BOOK"}, Overrides: map[string]string{cal.Key(): "OVR"}}
	if s, ok := tbl.Lookup(cal); !ok || s != "OVR" {
		t.Error(s)
	}
	if s, ok := tbl.Lookup(book); !ok || s != "BOOK" {
		t.Error(s)
	}
	if _, ok := tbl.Lookup(ProductSpec{Type: project.Calendar, Format: "a3-portrait"}); ok {
		t.Error("unknown spec found")
	}
	p, _ := project.New(project.Calendar, "c", "a5-landscape")
	p.Binding = project.Hardcover
	if SpecFromProject(p).Key() != "calendar/a5-landscape" {
		t.Error("calendar key must not include binding")
	}
}

// ---- HTTP client ----

func TestClientRetriesOnlyIdempotent(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(503)
			io.WriteString(w, "busy")
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	c := &Client{Provider: "x", Backoff: time.Nanosecond}
	var out struct{ OK bool }
	if err := c.Do(context.Background(), "POST", srv.URL, nil, map[string]int{"a": 1}, &out, true); err != nil || !out.OK || calls.Load() != 3 {
		t.Fatalf("idempotent: err=%v out=%+v calls=%d", err, out, calls.Load())
	}
	calls.Store(0)
	err := c.Do(context.Background(), "POST", srv.URL, nil, nil, &out, false)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 503 || calls.Load() != 1 {
		t.Fatalf("non-idempotent must not retry: err=%v calls=%d", err, calls.Load())
	}
}

func TestClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/400":
			w.WriteHeader(400)
			io.WriteString(w, strings.Repeat("x", 5000))
		case "/bad":
			io.WriteString(w, "{not json")
		case "/empty":
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	c := &Client{Provider: "p", Backoff: time.Nanosecond}
	var calls int
	c.Sleep = func(context.Context, time.Duration) error { calls++; return nil }
	err := c.Do(context.Background(), "GET", srv.URL+"/400", nil, nil, nil, true)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 400 || len(ae.Body) > 2060 || calls != 0 {
		t.Errorf("4xx must fail fast and truncate: %v calls=%d", err, calls)
	}
	var out map[string]any
	if err := c.Do(context.Background(), "GET", srv.URL+"/bad", nil, nil, &out, true); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Errorf("%v", err)
	}
	if err := c.Do(context.Background(), "GET", srv.URL+"/empty", nil, nil, &out, true); err != nil {
		t.Errorf("204: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Do(ctx, "GET", srv.URL+"/empty", nil, nil, nil, true); err == nil {
		t.Error("cancelled context must fail")
	}
}

// ---- Router ----

type fakeProvider struct {
	name     string
	quote    Quote
	err      error
	delay    time.Duration
	unsup    bool
	panics   bool
	received atomic.Int32
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Supports(ProductSpec) (string, bool) {
	return "SKU-" + f.name, !f.unsup
}
func (f *fakeProvider) Quote(ctx context.Context, req QuoteRequest) (Quote, error) {
	f.received.Add(1)
	if f.panics {
		panic("boom")
	}
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return Quote{}, ctx.Err()
	}
	return f.quote, f.err
}
func (f *fakeProvider) SubmitOrder(context.Context, OrderRequest) (OrderReceipt, error) {
	return OrderReceipt{}, nil
}
func (f *fakeProvider) GetOrderStatus(context.Context, string) (OrderStatus, error) {
	return OrderStatus{}, nil
}
func (f *fakeProvider) CancelOrder(context.Context, string) error { return nil }
func (f *fakeProvider) AssetSpec(ProductSpec) AssetSpec           { return AssetSpec{} }

func q(cur string, items, ship, tax Money, days int) Quote {
	return Quote{Currency: cur, Items: items, Shipping: ship, Tax: tax, Days: days}
}

func TestRouterRanksByLandedTotal(t *testing.T) {
	// A has the cheapest print price but the highest landed total.
	a := &fakeProvider{name: "A", quote: q("EUR", 700, 1200, 300, 3)} // 22.00
	b := &fakeProvider{name: "B", quote: q("EUR", 900, 400, 171, 5)}  // 14.71
	c := &fakeProvider{name: "C", quote: q("USD", 1000, 300, 0, 4)}   // 13.00 USD * 0.9 = 11.70
	d := &fakeProvider{name: "D", quote: q("EUR", 900, 400, 171, 2)}  // ties with B, faster
	e := &fakeProvider{name: "E", err: errors.New("503 down")}
	f := &fakeProvider{name: "F", unsup: true}
	g := &fakeProvider{name: "G", quote: q("CHF", 100, 100, 0, 1)} // no FX rate
	h := &fakeProvider{name: "H", panics: true}
	r := QuoteRouter{Providers: []PrintProvider{a, b, c, d, e, f, g, h}, FX: map[string]float64{"USD": 0.9}}
	cmp := r.Compare(context.Background(), QuoteRequest{Spec: ProductSpec{Type: project.Calendar, Format: "a4-landscape"}, Ship: Address{Country: "DE"}})

	var order []string
	for _, rq := range cmp.Ranked {
		order = append(order, rq.Provider+":"+rq.EUR.String())
	}
	want := "C:11.70 D:14.71 B:14.71 A:22.00"
	if strings.Join(order, " ") != want {
		t.Errorf("order %v want %s", order, want)
	}
	if !cmp.Ranked[0].Cheapest || cmp.Ranked[1].Cheapest {
		t.Error("only the first quote may be marked cheapest")
	}
	best, ok := cmp.Cheapest()
	if !ok || best.Provider != "C" || best.SKU != "SKU-C" || best.Currency != "USD" {
		t.Errorf("%+v", best)
	}
	if !errors.Is(cmp.Errors["F"], ErrUnsupported) || cmp.Errors["E"] == nil || cmp.Errors["G"] == nil || !strings.Contains(cmp.Errors["G"].Error(), "CHF") || !strings.Contains(cmp.Errors["H"].Error(), "panicked") {
		t.Errorf("errors: %v", cmp.Errors)
	}
	if f.received.Load() != 0 {
		t.Error("unsupported provider must not be asked for a quote")
	}
}

func TestRouterRunsConcurrentlyAndHonoursTimeout(t *testing.T) {
	var ps []PrintProvider
	for i := 0; i < 5; i++ {
		ps = append(ps, &fakeProvider{name: fmt.Sprint("P", i), quote: q("EUR", Money(1000+i), 0, 0, 1), delay: 150 * time.Millisecond})
	}
	slow := &fakeProvider{name: "slow", quote: q("EUR", 1, 0, 0, 1), delay: 5 * time.Second}
	start := time.Now()
	cmp := QuoteRouter{Providers: append(ps, slow), Timeout: 400 * time.Millisecond}.Compare(context.Background(), QuoteRequest{})
	elapsed := time.Since(start)
	if elapsed > 1500*time.Millisecond {
		t.Errorf("not concurrent or timeout ignored: %v", elapsed)
	}
	if len(cmp.Ranked) != 5 || cmp.Errors["slow"] == nil || cmp.Ranked[0].Provider != "P0" {
		t.Errorf("ranked=%d errors=%v", len(cmp.Ranked), cmp.Errors)
	}
	// Empty provider list and all-failing list are handled.
	if _, ok := (QuoteRouter{}).Compare(context.Background(), QuoteRequest{}).Cheapest(); ok {
		t.Error("no providers => no winner")
	}
	if m, err := ToEUR(1000, "EUR", nil); m != 1000 || err != nil {
		t.Error("EUR passthrough")
	}
	if m, _ := ToEUR(1000, "GBP", map[string]float64{"GBP": 1.17}); m != 1170 {
		t.Error(m)
	}
}

// ---- Uploader ----

func TestMD5Helpers(t *testing.T) {
	for _, ok := range []string{strings.Repeat("a", 32), "0123456789abcdef0123456789abcdef"} {
		if CheckMD5(ok) != nil {
			t.Errorf("%s rejected", ok)
		}
	}
	for _, bad := range []string{"", strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("A", 32), strings.Repeat("g", 32)} {
		if CheckMD5(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	p := filepath.Join(t.TempDir(), "x.pdf")
	os.WriteFile(p, []byte("hello"), 0o600)
	m, s, n, err := FileDigests(p)
	if err != nil || m != "5d41402abc4b2a76b9719d911017c592" || n != 5 || len(s) != 64 {
		t.Errorf("%s %s %d %v", m, s, n, err)
	}
}

type s3Mock struct {
	mu   sync.Mutex
	objs map[string][]byte
	hdr  http.Header
	auth string
	path string
	cred Credentials
	t    *testing.T
}

func (m *s3Mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Method != "PUT" {
		w.WriteHeader(405)
		return
	}
	// Verify the signature by re-signing an identical request.
	re, _ := http.NewRequest(r.Method, "http://"+r.Host+r.URL.Path, nil)
	for _, h := range []string{"Content-Type", "Content-Md5"} {
		re.Header.Set(h, r.Header.Get(h))
	}
	ts, _ := time.Parse(amzDateFmt, r.Header.Get("X-Amz-Date"))
	sum := sha256.Sum256(body)
	if r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
		w.WriteHeader(400)
		io.WriteString(w, "payload hash mismatch")
		return
	}
	if err := SignRequest(re, hex.EncodeToString(sum[:]), m.cred, ts); err != nil {
		w.WriteHeader(500)
		return
	}
	if re.Header.Get("Authorization") != r.Header.Get("Authorization") {
		w.WriteHeader(403)
		io.WriteString(w, "SignatureDoesNotMatch")
		return
	}
	md := md5.Sum(body)
	if r.Header.Get("Content-MD5") != base64.StdEncoding.EncodeToString(md[:]) {
		w.WriteHeader(400)
		io.WriteString(w, "BadDigest")
		return
	}
	m.objs[r.URL.Path] = body
	m.hdr, m.path = r.Header.Clone(), r.URL.Path
	w.WriteHeader(200)
}

func TestS3UploaderPathStyleAndPresignedURL(t *testing.T) {
	cred := Credentials{AccessKey: "AK", SecretKey: "SK", Region: "auto", Service: "s3"}
	mock := &s3Mock{objs: map[string][]byte{}, cred: cred, t: t}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	fixed := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	up := &S3Uploader{Cfg: config.Uploader{Endpoint: srv.URL, Region: "auto", Bucket: "prints", AccessKey: "AK", SecretKey: "SK", PathStyle: true, PresignTTL: 3600}, Now: func() time.Time { return fixed }}
	file := filepath.Join(t.TempDir(), "my book.pdf")
	data := []byte("%PDF-1.7 fake")
	os.WriteFile(file, data, 0o600)

	res, err := up.Upload(context.Background(), file, "orders/ab12/my book.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if string(mock.objs["/prints/orders/ab12/my book.pdf"]) != string(data) {
		t.Fatalf("stored objects: %v", mock.objs)
	}
	md := md5.Sum(data)
	if res.MD5 != hex.EncodeToString(md[:]) || CheckMD5(res.MD5) != nil || res.Size != int64(len(data)) {
		t.Errorf("%+v", res)
	}
	u, err := url.Parse(res.URL)
	if err != nil || u.Path != "/prints/orders/ab12/my%20book.pdf" && u.EscapedPath() != "/prints/orders/ab12/my%20book.pdf" {
		t.Fatalf("url %s (%v)", res.URL, err)
	}
	q := u.Query()
	if q.Get("X-Amz-Expires") != "3600" || q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || q.Get("X-Amz-Date") != "20260301T120000Z" || len(q.Get("X-Amz-Signature")) != 64 {
		t.Errorf("presign params %v", q)
	}
	// The presigned URL must carry exactly the signature we would compute independently.
	want, _ := Presign("GET", srv.URL+"/prints/orders/ab12/my%20book.pdf", cred, fixed, time.Hour)
	if want != res.URL {
		t.Errorf("\n got %s\nwant %s", res.URL, want)
	}
}

func TestS3UploaderPublicBaseURLAndErrors(t *testing.T) {
	cred := Credentials{AccessKey: "AK", SecretKey: "SK", Region: "us-east-1", Service: "s3"}
	mock := &s3Mock{objs: map[string][]byte{}, cred: cred, t: t}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "a.pdf")
	os.WriteFile(file, []byte("data"), 0o600)
	up := &S3Uploader{Cfg: config.Uploader{Endpoint: srv.URL, Region: "us-east-1", Bucket: "b", AccessKey: "AK", SecretKey: "SK", PathStyle: true, PublicBaseURL: "https://cdn.example.com/files/"}}
	res, err := up.Upload(context.Background(), file, "k/a b.pdf")
	if err != nil || res.URL != "https://cdn.example.com/files/k/a%20b.pdf" {
		t.Errorf("%+v %v", res, err)
	}
	// Wrong secret => server rejects the signature.
	bad := &S3Uploader{Cfg: config.Uploader{Endpoint: srv.URL, Region: "us-east-1", Bucket: "b", AccessKey: "AK", SecretKey: "WRONG", PathStyle: true}}
	if _, err := bad.Upload(context.Background(), file, "k/a.pdf"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("expected 403, got %v", err)
	}
	for _, key := range []string{"", "/abs", "../x", "a/../b"} {
		if _, err := up.Upload(context.Background(), file, key); err == nil {
			t.Errorf("key %q accepted", key)
		}
	}
	noCreds := &S3Uploader{Cfg: config.Uploader{Endpoint: srv.URL, Bucket: "b"}}
	if _, err := noCreds.Upload(context.Background(), file, "k"); err == nil {
		t.Error("missing credentials accepted")
	}
	if _, err := up.Upload(context.Background(), filepath.Join(t.TempDir(), "nope"), "k"); err == nil {
		t.Error("missing file accepted")
	}
	// Virtual-hosted and AWS default URLs.
	vh := &S3Uploader{Cfg: config.Uploader{Endpoint: "https://r2.example.com", Bucket: "bk", PathStyle: false}}
	if u, _ := vh.objectURL("a/b.pdf"); u != "https://bk.r2.example.com/a/b.pdf" {
		t.Error(u)
	}
	aws := &S3Uploader{Cfg: config.Uploader{Bucket: "bk", Region: "eu-central-1"}}
	if u, _ := aws.objectURL("a.pdf"); u != "https://bk.s3.eu-central-1.amazonaws.com/a.pdf" {
		t.Error(u)
	}
	if _, err := (&S3Uploader{Cfg: config.Uploader{Endpoint: "ftp://x", Bucket: "b"}}).objectURL("k"); err == nil {
		t.Error("bad endpoint accepted")
	}
}

type memUploader struct{ fail bool }

func (m memUploader) Upload(_ context.Context, p, key string) (Uploaded, error) {
	if m.fail {
		return Uploaded{}, errors.New("nope")
	}
	md, sh, n, err := FileDigests(p)
	return Uploaded{URL: "https://files.example/" + key, MD5: md, SHA256: sh, Size: n}, err
}

func TestUploadAssets(t *testing.T) {
	file := filepath.Join(t.TempDir(), "book-interior.pdf")
	os.WriteFile(file, []byte("pdfdata"), 0o600)
	md, _, _, _ := FileDigests(file)
	assets, err := UploadAssets(context.Background(), memUploader{}, "orders", []export.File{{Role: export.RoleInterior, Path: file, Pages: 40, MD5: md}})
	if err != nil || len(assets) != 1 || assets[0].Pages != 40 || assets[0].Role != export.RoleInterior ||
		!strings.HasPrefix(assets[0].URL, "https://files.example/orders/") || !strings.HasSuffix(assets[0].URL, "/book-interior.pdf") || CheckMD5(assets[0].MD5) != nil {
		t.Errorf("%+v %v", assets, err)
	}
	if _, err := UploadAssets(context.Background(), memUploader{}, "o", []export.File{{Role: export.RoleCover, Path: file, MD5: strings.Repeat("0", 32)}}); err == nil {
		t.Error("md5 drift must be detected")
	}
	if _, err := UploadAssets(context.Background(), memUploader{fail: true}, "o", []export.File{{Path: file}}); err == nil {
		t.Error("upload error must propagate")
	}
	k1, _ := ObjectKey("a/", "/tmp/x/file.pdf")
	k2, _ := ObjectKey("a/", "/tmp/x/file.pdf")
	if k1 == k2 || !strings.HasPrefix(k1, "a/") || !strings.HasSuffix(k1, "/file.pdf") {
		t.Errorf("%s %s", k1, k2)
	}
}
