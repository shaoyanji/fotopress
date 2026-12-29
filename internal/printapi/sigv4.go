package printapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SigV4 implements AWS Signature Version 4 for S3-compatible services using
// only the standard library.

// Credentials identify the signer.
type Credentials struct {
	AccessKey, SecretKey string
	Region               string
	Service              string // "s3" by default
}

const (
	sigAlgorithm = "AWS4-HMAC-SHA256"
	amzDateFmt   = "20060102T150405Z"
	emptySHA256  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// UnsignedPayload marks a request whose body is not part of the signature.
const UnsignedPayload = "UNSIGNED-PAYLOAD"

func (c Credentials) service() string {
	if c.Service == "" {
		return "s3"
	}
	return c.Service
}

// uriEncode percent-encodes per SigV4 (unreserved characters stay; '/' is
// kept when keepSlash is set).
func uriEncode(s string, keepSlash bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '-', ch == '_', ch == '.', ch == '~':
			b.WriteByte(ch)
		case ch == '/' && keepSlash:
			b.WriteByte(ch)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[ch>>4])
			b.WriteByte(hexd[ch&15])
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	type kv struct{ k, v string }
	var list []kv
	for k, vs := range q {
		for _, v := range vs {
			list = append(list, kv{uriEncode(k, false), uriEncode(v, false)})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].k != list[j].k {
			return list[i].k < list[j].k
		}
		return list[i].v < list[j].v
	})
	parts := make([]string, len(list))
	for i, e := range list {
		parts[i] = e.k + "=" + e.v
	}
	return strings.Join(parts, "&")
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func (c Credentials) signingKey(date string) []byte {
	k := hmacSHA256([]byte("AWS4"+c.SecretKey), date)
	k = hmacSHA256(k, c.Region)
	k = hmacSHA256(k, c.service())
	return hmacSHA256(k, "aws4_request")
}

func (c Credentials) scope(date string) string {
	return date + "/" + c.Region + "/" + c.service() + "/aws4_request"
}

func hostOf(u *url.URL, override string) string {
	if override != "" {
		return override
	}
	return u.Host
}

var unsignedHeaders = map[string]bool{
	"authorization": true, "user-agent": true, "content-length": true, "expect": true,
	"connection": true, "transfer-encoding": true, "x-amzn-trace-id": true,
}

// SignRequest adds x-amz-date, x-amz-content-sha256 and Authorization headers
// to req. payloadSHA256 is the hex SHA-256 of the body (or UnsignedPayload).
// All headers already on the request, plus Host, are signed.
func SignRequest(req *http.Request, payloadSHA256 string, c Credentials, now time.Time) error {
	if c.AccessKey == "" || c.SecretKey == "" || c.Region == "" {
		return errors.New("printapi: incomplete S3 credentials")
	}
	now = now.UTC()
	amzDate := now.Format(amzDateFmt)
	date := amzDate[:8]
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadSHA256)

	hdr := map[string]string{"host": hostOf(req.URL, req.Host)}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if unsignedHeaders[lk] {
			continue
		}
		hdr[lk] = strings.Join(strings.Fields(strings.Join(v, ",")), " ")
	}
	names := make([]string, 0, len(hdr))
	for k := range hdr {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + hdr[k] + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{
		req.Method,
		uriEncode(pathOrSlash(req.URL), true),
		canonicalQuery(req.URL.Query()),
		canonHeaders.String(),
		signed,
		payloadSHA256,
	}, "\n")
	sts := strings.Join([]string{sigAlgorithm, amzDate, c.scope(date), sha256Hex(canonical)}, "\n")
	sig := hex.EncodeToString(hmacSHA256(c.signingKey(date), sts))
	req.Header.Set("Authorization", sigAlgorithm+" Credential="+c.AccessKey+"/"+c.scope(date)+
		", SignedHeaders="+signed+", Signature="+sig)
	return nil
}

func pathOrSlash(u *url.URL) string {
	if p := u.Path; p != "" {
		return p
	}
	return "/"
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Presign returns rawURL with SigV4 query parameters so that anyone holding
// the URL can perform method on it until the expiry. Only the host header is
// signed and the payload is unsigned.
func Presign(method, rawURL string, c Credentials, now time.Time, expires time.Duration) (string, error) {
	if c.AccessKey == "" || c.SecretKey == "" || c.Region == "" {
		return "", errors.New("printapi: incomplete S3 credentials")
	}
	if expires <= 0 || expires > 7*24*time.Hour {
		return "", errors.New("printapi: presign expiry must be between 1s and 7 days")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	now = now.UTC()
	amzDate := now.Format(amzDateFmt)
	date := amzDate[:8]
	q := u.Query()
	q.Set("X-Amz-Algorithm", sigAlgorithm)
	q.Set("X-Amz-Credential", c.AccessKey+"/"+c.scope(date))
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.Itoa(int(expires/time.Second)))
	q.Set("X-Amz-SignedHeaders", "host")
	canonical := strings.Join([]string{
		method,
		uriEncode(pathOrSlash(u), true),
		canonicalQuery(q),
		"host:" + u.Host + "\n",
		"host",
		UnsignedPayload,
	}, "\n")
	sts := strings.Join([]string{sigAlgorithm, amzDate, c.scope(date), sha256Hex(canonical)}, "\n")
	sig := hex.EncodeToString(hmacSHA256(c.signingKey(date), sts))
	u.RawQuery = canonicalQuery(q) + "&X-Amz-Signature=" + sig
	return u.String(), nil
}
