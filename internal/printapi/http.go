package printapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// APIError is a non-2xx response from a provider.
type APIError struct {
	Provider string
	Status   int
	Body     string // truncated; never contains request headers or credentials
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.Status, e.Body)
}

// Client wraps net/http with JSON handling and bounded retries.
type Client struct {
	Provider string
	HTTP     *http.Client
	Retries  int           // extra attempts for idempotent requests (default 2)
	Backoff  time.Duration // first delay, doubled each retry (default 300 ms)
	Sleep    func(context.Context, time.Duration) error
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Do sends a request with a JSON body (in may be nil) and decodes a JSON
// response into out (may be nil). Only requests marked idempotent are retried
// (on network errors, 429 and 5xx); order creation must pass false so a retry
// can never place an order twice.
func (c *Client) Do(ctx context.Context, method, url string, header http.Header, in, out any, idempotent bool) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	return c.DoRaw(ctx, method, url, header, "application/json", body, out, idempotent)
}

// DoRaw is like Do with a pre-encoded body and explicit content type.
func (c *Client) DoRaw(ctx context.Context, method, url string, header http.Header, contentType string, body []byte, out any, idempotent bool) error {
	retries := 0
	if idempotent {
		retries = c.Retries
		if retries == 0 {
			retries = 2
		}
	}
	delay := c.Backoff
	if delay == 0 {
		delay = 300 * time.Millisecond
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			if err := c.sleep(ctx, delay); err != nil {
				return err
			}
			delay *= 2
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, rd)
		if err != nil {
			return err
		}
		for k, v := range header {
			req.Header[k] = v
		}
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := c.client().Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", c.Provider, err)
			if ctx.Err() != nil {
				return lastErr
			}
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if rerr != nil {
			lastErr = fmt.Errorf("%s: reading response: %w", c.Provider, rerr)
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil || len(bytes.TrimSpace(data)) == 0 {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("%s: invalid JSON response: %w", c.Provider, err)
			}
			return nil
		}
		snippet := string(data)
		if len(snippet) > 2048 {
			snippet = snippet[:2048] + "..."
		}
		lastErr = &APIError{Provider: c.Provider, Status: resp.StatusCode, Body: snippet}
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s <= 5 {
				delay = time.Duration(s) * time.Second
			}
			continue
		}
		return lastErr
	}
	return lastErr
}
