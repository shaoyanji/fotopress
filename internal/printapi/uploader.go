package printapi

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/shaoyanji/fotopress/internal/config"
	"github.com/shaoyanji/fotopress/internal/export"
)

var reMD5 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// CheckMD5 verifies that s is a 32-character lowercase hex MD5 digest.
func CheckMD5(s string) error {
	if !reMD5.MatchString(s) {
		return fmt.Errorf("printapi: %q is not a 32-character hex MD5", s)
	}
	return nil
}

// FileDigests streams a file once and returns its MD5 and SHA-256 (hex) and size.
func FileDigests(p string) (md5hex, sha256hex string, size int64, err error) {
	f, err := os.Open(p)
	if err != nil {
		return "", "", 0, err
	}
	defer f.Close()
	return digests(f)
}

func digests(r io.Reader) (string, string, int64, error) {
	m, s := md5.New(), sha256.New()
	n, err := io.Copy(io.MultiWriter(m, s), r)
	if err != nil {
		return "", "", 0, err
	}
	return hex.EncodeToString(m.Sum(nil)), hex.EncodeToString(s.Sum(nil)), n, nil
}

// Uploaded describes a stored object.
type Uploaded struct {
	URL    string // publicly fetchable HTTPS (or HTTP for local MinIO) URL
	MD5    string
	SHA256 string
	Size   int64
}

// AssetUploader stores a print file and returns a URL providers can fetch.
type AssetUploader interface {
	Upload(ctx context.Context, localPath, key string) (Uploaded, error)
}

// S3Uploader uploads to S3, Cloudflare R2 or MinIO with SigV4-signed PUTs
// and returns either a presigned GET URL or a URL under PublicBaseURL.
type S3Uploader struct {
	Cfg  config.Uploader
	HTTP *http.Client
	Now  func() time.Time
}

func (u *S3Uploader) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *S3Uploader) creds() Credentials {
	return Credentials{AccessKey: u.Cfg.AccessKey, SecretKey: u.Cfg.SecretKey, Region: u.Cfg.Region, Service: "s3"}
}

// objectURL builds the (unsigned) URL of an object.
func (u *S3Uploader) objectURL(key string) (string, error) {
	c := u.Cfg
	if c.Bucket == "" {
		return "", errors.New("printapi: uploader bucket not configured")
	}
	escKey := uriEncode(key, true)
	if c.Endpoint == "" { // AWS, virtual-hosted style
		region := c.Region
		if region == "" {
			region = "us-east-1"
		}
		return "https://" + c.Bucket + ".s3." + region + ".amazonaws.com/" + escKey, nil
	}
	ep, err := url.Parse(strings.TrimRight(c.Endpoint, "/"))
	if err != nil || ep.Host == "" || (ep.Scheme != "https" && ep.Scheme != "http") {
		return "", fmt.Errorf("printapi: invalid uploader endpoint %q", c.Endpoint)
	}
	if c.PathStyle {
		return ep.Scheme + "://" + ep.Host + strings.TrimRight(ep.Path, "/") + "/" + c.Bucket + "/" + escKey, nil
	}
	return ep.Scheme + "://" + c.Bucket + "." + ep.Host + "/" + escKey, nil
}

// ValidateKey rejects keys that could escape the intended prefix.
func ValidateKey(key string) error {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "..") || strings.ContainsAny(key, "\\\x00") {
		return fmt.Errorf("printapi: invalid object key %q", key)
	}
	return nil
}

// Upload implements AssetUploader.
func (u *S3Uploader) Upload(ctx context.Context, localPath, key string) (Uploaded, error) {
	if err := ValidateKey(key); err != nil {
		return Uploaded{}, err
	}
	if u.Cfg.AccessKey == "" || u.Cfg.SecretKey == "" {
		return Uploaded{}, errors.New("printapi: uploader credentials not configured (FOTOPRESS_S3_ACCESS_KEY / FOTOPRESS_S3_SECRET_KEY)")
	}
	target, err := u.objectURL(key)
	if err != nil {
		return Uploaded{}, err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return Uploaded{}, err
	}
	defer f.Close()
	md5hex, shahex, size, err := digests(f)
	if err != nil {
		return Uploaded{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return Uploaded{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, f)
	if err != nil {
		return Uploaded{}, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/pdf")
	raw, _ := hex.DecodeString(md5hex)
	req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(raw))
	if err := SignRequest(req, shahex, u.creds(), u.now()); err != nil {
		return Uploaded{}, err
	}
	hc := u.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Minute}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Uploaded{}, fmt.Errorf("upload: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Uploaded{}, fmt.Errorf("upload: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	out := Uploaded{MD5: md5hex, SHA256: shahex, Size: size}
	if base := strings.TrimRight(u.Cfg.PublicBaseURL, "/"); base != "" {
		out.URL = base + "/" + uriEncode(key, true)
		return out, nil
	}
	ttl := time.Duration(u.Cfg.PresignTTL) * time.Second
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	out.URL, err = Presign(http.MethodGet, target, u.creds(), u.now(), ttl)
	return out, err
}

// ObjectKey builds a collision-resistant key like "orders/<rand>/<file>".
func ObjectKey(prefix, file string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	name := path.Base(strings.ReplaceAll(file, "\\", "/"))
	return strings.Trim(prefix, "/") + "/" + hex.EncodeToString(b[:]) + "/" + name, nil
}

// UploadAssets uploads exported files and returns provider-ready assets with
// verified MD5 digests.
func UploadAssets(ctx context.Context, up AssetUploader, prefix string, files []export.File) ([]Asset, error) {
	var out []Asset
	for _, f := range files {
		key, err := ObjectKey(prefix, f.Path)
		if err != nil {
			return nil, err
		}
		r, err := up.Upload(ctx, f.Path, key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Role, err)
		}
		if err := CheckMD5(r.MD5); err != nil {
			return nil, err
		}
		if f.MD5 != "" && f.MD5 != r.MD5 {
			return nil, fmt.Errorf("%s: file changed after export (md5 %s != %s)", f.Role, f.MD5, r.MD5)
		}
		out = append(out, Asset{Role: f.Role, URL: r.URL, MD5: r.MD5, SHA256: r.SHA256, Pages: f.Pages})
	}
	return out, nil
}
