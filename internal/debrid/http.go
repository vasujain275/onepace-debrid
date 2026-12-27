package debrid

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/logging"
)

const (
	// DefaultHTTPTimeout is the default request timeout for debrid API clients.
	DefaultHTTPTimeout = 15 * time.Second
	// MaxResponseBytes caps upstream debrid API response payloads at 16 MiB.
	MaxResponseBytes int64 = 16 << 20

	maxRetryAfter   = 5 * time.Second
	baseRetryDelay  = 150 * time.Millisecond
	maxBackoffDelay = 2 * time.Second
)

// ScrubSecret redacts apiKey (including URL-escaped variants) and standard auth tokens from s.
func ScrubSecret(s, apiKey string) string {
	for _, candidate := range []string{apiKey, strings.TrimSpace(apiKey)} {
		if candidate == "" {
			continue
		}
		s = strings.ReplaceAll(s, candidate, "[REDACTED]")
		if esc := url.QueryEscape(candidate); esc != candidate {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
		if esc := url.PathEscape(candidate); esc != candidate {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
	}
	return logging.RedactAuth(s)
}

// NewHTTPClient returns an http.Client with the given timeout and optional redirect suppression.
func NewHTTPClient(timeout time.Duration, noRedirect bool) *http.Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	client := &http.Client{
		Timeout: timeout,
	}
	if noRedirect {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

// ClientWithRedirectPolicy returns client (or a default client if nil), optionally
// disabling redirects without mutating the caller's client.
func ClientWithRedirectPolicy(client *http.Client, noRedirect bool) *http.Client {
	if client == nil {
		return NewHTTPClient(DefaultHTTPTimeout, noRedirect)
	}
	if !noRedirect {
		return client
	}
	cp := *client
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cp
}

// ReadBodyLimited reads up to limit bytes from r, returning an error if the stream exceeds limit.
func ReadBodyLimited(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = MaxResponseBytes
	}
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("response exceeded %d bytes", limit)
	}
	return body, nil
}

// ValidateDownloadURL ensures raw is a non-empty HTTP or HTTPS URL with a valid host.
func ValidateDownloadURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("empty download link")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid download link URL")
	}
	return nil
}

// DoWithRetry executes reqBuilder with client, retrying idempotent GET requests on 429 and 502/503/504.
func DoWithRetry(ctx context.Context, client *http.Client, reqBuilder func() (*http.Request, error), maxRetries int) (*http.Response, error) {
	if client == nil {
		client = NewHTTPClient(DefaultHTTPTimeout, false)
	}
	if maxRetries < 0 {
		maxRetries = 0
	}

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := reqBuilder()
		if err != nil {
			return nil, err
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}

		if req.Method != http.MethodGet || attempt >= maxRetries || !isRetryableStatus(resp.StatusCode) {
			return resp, nil
		}

		delay := retryDelay(resp, attempt)
		_ = resp.Body.Close()

		if err := sleepWithContext(ctx, delay); err != nil {
			return nil, err
		}
	}
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryDelay(resp *http.Response, attempt int) time.Duration {
	if resp.StatusCode == http.StatusTooManyRequests {
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil {
				if secs <= 0 {
					return baseRetryDelay
				}
				d := time.Duration(secs) * time.Second
				if d > maxRetryAfter {
					return maxRetryAfter
				}
				return d
			}
			if when, err := http.ParseTime(ra); err == nil {
				d := time.Until(when)
				if d <= 0 {
					return baseRetryDelay
				}
				if d > maxRetryAfter {
					return maxRetryAfter
				}
				return d
			}
		}
		d := time.Duration(attempt+1) * 250 * time.Millisecond
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}

	d := baseRetryDelay << attempt
	if d > maxBackoffDelay {
		return maxBackoffDelay
	}
	return d
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
