package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCORS(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		wantStatus int
		wantNext   bool
	}{
		{name: "GET passes through with headers", method: http.MethodGet, wantStatus: http.StatusOK, wantNext: true},
		{name: "OPTIONS returns 204 without next", method: http.MethodOptions, wantStatus: http.StatusNoContent, wantNext: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, "/manifest.json", nil)

			CORS(next).ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if called != tc.wantNext {
				t.Fatalf("next called = %v, want %v", called, tc.wantNext)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
				t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
			}
			if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "GET, POST, OPTIONS" {
				t.Errorf("Access-Control-Allow-Methods = %q, want GET, POST, OPTIONS", got)
			}
			if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "Content-Type, Authorization" {
				t.Errorf("Access-Control-Allow-Headers = %q, want Content-Type, Authorization", got)
			}
		})
	}
}

func TestNoStoreNoReferrer(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/c/tok/play/RO_1", nil)

	NoStoreNoReferrer(next).ServeHTTP(rec, req)

	if !called {
		t.Fatal("next handler was not called")
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
}

func TestRequestLoggerRedactsSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("redirect"))
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/c/SECRET_TOKEN_123/play/RO_1?token=TOP_SECRET", nil)
	req.Header.Set("Authorization", "Bearer AUTH_HEADER_SECRET")

	RequestLogger(logger)(next).ServeHTTP(rec, req)

	out := buf.String()
	for _, want := range []string{"/c/[REDACTED]/play/RO_1", `"status":302`, `"method":"GET"`, `"bytes":8`} {
		if !strings.Contains(out, want) {
			t.Errorf("log output %q missing %q", out, want)
		}
	}
	for _, secret := range []string{"SECRET_TOKEN_123", "TOP_SECRET", "AUTH_HEADER_SECRET"} {
		if strings.Contains(out, secret) {
			t.Errorf("log output leaked secret %q: %s", secret, out)
		}
	}
}

func TestRequestLoggerNilLoggerAndDefaultStatus(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)

	RequestLogger(nil)(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		trustProxy bool
		remoteAddr string
		xff        string
		xri        string
		want       string
	}{
		{
			name:       "untrusted ignores XFF and XRI",
			trustProxy: false,
			remoteAddr: "192.0.2.10:1234",
			xff:        "203.0.113.5, 10.0.0.1",
			xri:        "198.51.100.7",
			want:       "192.0.2.10",
		},
		{
			name:       "trusted uses first XFF IP",
			trustProxy: true,
			remoteAddr: "10.0.0.1:8080",
			xff:        " 203.0.113.5 , 10.0.0.2 ",
			xri:        "198.51.100.7",
			want:       "203.0.113.5",
		},
		{
			name:       "trusted falls back to X-Real-IP",
			trustProxy: true,
			remoteAddr: "10.0.0.1:8080",
			xri:        "198.51.100.7",
			want:       "198.51.100.7",
		},
		{
			name:       "trusted falls back to RemoteAddr",
			trustProxy: true,
			remoteAddr: "192.0.2.20:4321",
			want:       "192.0.2.20",
		},
		{
			name:       "RemoteAddr without port returned verbatim",
			trustProxy: false,
			remoteAddr: "192.0.2.30",
			want:       "192.0.2.30",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.xri != "" {
				req.Header.Set("X-Real-IP", tc.xri)
			}
			if got := ClientIP(req, tc.trustProxy); got != tc.want {
				t.Errorf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRateLimiterMiddlewareAndIsolation(t *testing.T) {
	rl := NewRateLimiter(3, false)
	defer rl.Stop()

	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := range 3 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.1:1000"
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("req %d status = %d, want 200", i+1, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.1:1000"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("4th req status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Errorf("Retry-After = %q, want 60", got)
	}
	if !strings.Contains(rec.Body.String(), "rate limit exceeded") {
		t.Errorf("body = %q, want rate limit exceeded", rec.Body.String())
	}

	// Separate IP is unaffected.
	recOther := httptest.NewRecorder()
	reqOther := httptest.NewRequest(http.MethodGet, "/", nil)
	reqOther.RemoteAddr = "203.0.113.2:1000"
	h.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusOK {
		t.Fatalf("other IP status = %d, want 200", recOther.Code)
	}
}

func TestRateLimiterRefill(t *testing.T) {
	rl := NewRateLimiter(2, false)
	defer rl.Stop()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if !rl.allow("1.2.3.4", t0) || !rl.allow("1.2.3.4", t0) {
		t.Fatal("first 2 requests should be allowed")
	}
	if rl.allow("1.2.3.4", t0) {
		t.Fatal("3rd request should be rejected")
	}
	// At 2 RPM, 1 token refills every 30s.
	if rl.allow("1.2.3.4", t0.Add(15*time.Second)) {
		t.Fatal("request after 15s should still be rejected")
	}
	if !rl.allow("1.2.3.4", t0.Add(30*time.Second)) {
		t.Fatal("request after 30s should be allowed")
	}
	if rl.allow("1.2.3.4", t0.Add(30*time.Second)) {
		t.Fatal("second request at 30s should be rejected")
	}
}

func TestRateLimiterCleanupAndDisabledAndStop(t *testing.T) {
	rl := NewRateLimiter(5, false)
	t0 := time.Now()
	rl.allow("stale", t0)
	rl.cleanup(t0.Add(bucketIdleTTL + time.Second))
	rl.mu.Lock()
	remaining := len(rl.buckets)
	rl.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("buckets after cleanup = %d, want 0", remaining)
	}
	// Double Stop must not panic.
	rl.Stop()
	rl.Stop()

	disabled := NewRateLimiter(0, false)
	defer disabled.Stop()
	h := disabled.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for range 10 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("disabled limiter returned %d, want 200", rec.Code)
		}
	}
}

func TestRateLimiterConcurrent(t *testing.T) {
	rl := NewRateLimiter(10, false)
	defer rl.Stop()

	var allowed atomic.Int64
	var wg sync.WaitGroup
	now := time.Now()
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rl.allow("10.0.0.99", now) {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != 10 {
		t.Fatalf("concurrent allowed = %d, want 10", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/configure", nil)

	SecurityHeaders(next).ServeHTTP(rec, req)

	if !called {
		t.Fatal("next handler was not called")
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != configureCSP {
		t.Errorf("Content-Security-Policy = %q, want %q", got, configureCSP)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
}

func TestRateLimiterHTMXVsPlain429(t *testing.T) {
	rl := NewRateLimiter(1, false)
	defer rl.Stop()

	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Exhaust IP 1 and verify HTMX 429 returns styled HTML fragment.
	reqOK := httptest.NewRequest(http.MethodPost, "/api/configure/verify", nil)
	reqOK.RemoteAddr = "203.0.113.10:1000"
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("first req status = %d, want 200", recOK.Code)
	}

	reqHTMX := httptest.NewRequest(http.MethodPost, "/api/configure/verify", nil)
	reqHTMX.RemoteAddr = "203.0.113.10:1000"
	reqHTMX.Header.Set("HX-Request", "true")
	recHTMX := httptest.NewRecorder()
	h.ServeHTTP(recHTMX, reqHTMX)
	if recHTMX.Code != http.StatusTooManyRequests {
		t.Fatalf("HTMX 429 status = %d, want 429", recHTMX.Code)
	}
	if got := recHTMX.Header().Get("Retry-After"); got != "60" {
		t.Errorf("Retry-After = %q, want 60", got)
	}
	if ct := recHTMX.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("HTMX 429 Content-Type = %q, want text/html", ct)
	}
	wantHTML := `<div class="error-banner" role="alert">Too many requests. Please wait a moment and try again.</div>`
	if strings.TrimSpace(recHTMX.Body.String()) != wantHTML {
		t.Errorf("HTMX 429 body = %q, want %q", recHTMX.Body.String(), wantHTML)
	}

	// Non-HTMX 429 stays plain text.
	reqPlain := httptest.NewRequest(http.MethodGet, "/c/tok/play/RO_1", nil)
	reqPlain.RemoteAddr = "203.0.113.10:1000"
	recPlain := httptest.NewRecorder()
	h.ServeHTTP(recPlain, reqPlain)
	if recPlain.Code != http.StatusTooManyRequests {
		t.Fatalf("plain 429 status = %d, want 429", recPlain.Code)
	}
	if ct := recPlain.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("plain 429 Content-Type = %q, want text/plain", ct)
	}
	if !strings.Contains(recPlain.Body.String(), "rate limit exceeded") {
		t.Errorf("plain 429 body = %q, want rate limit exceeded", recPlain.Body.String())
	}
}

func TestRateLimiterBoundedEviction(t *testing.T) {
	t.Run("evicts expired first then oldest lastSeen at small cap", func(t *testing.T) {
		rl := NewRateLimiter(5, false)
		defer rl.Stop()
		rl.maxBuckets = 3

		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		rl.allow("ip-expired", t0)
		rl.allow("ip-older", t0.Add(bucketIdleTTL))
		rl.allow("ip-newer", t0.Add(bucketIdleTTL+10*time.Second))

		// At t0 + bucketIdleTTL + 20s, "ip-expired" is > 5m old and must be evicted first.
		t1 := t0.Add(bucketIdleTTL + 20*time.Second)
		rl.allow("ip-fresh-1", t1)

		rl.mu.Lock()
		_, hasExpired := rl.buckets["ip-expired"]
		_, hasOlder := rl.buckets["ip-older"]
		_, hasNewer := rl.buckets["ip-newer"]
		_, hasFresh1 := rl.buckets["ip-fresh-1"]
		n := len(rl.buckets)
		rl.mu.Unlock()

		if n != 3 {
			t.Fatalf("buckets len = %d, want 3", n)
		}
		if hasExpired {
			t.Fatal("expected expired bucket to be evicted first")
		}
		if !hasOlder || !hasNewer || !hasFresh1 {
			t.Fatalf("unexpected eviction: older=%v newer=%v fresh1=%v", hasOlder, hasNewer, hasFresh1)
		}

		// Now none are expired; adding another IP must evict the oldest ("ip-older").
		rl.allow("ip-fresh-2", t1.Add(time.Second))

		rl.mu.Lock()
		_, hasOlderAfter := rl.buckets["ip-older"]
		_, hasNewerAfter := rl.buckets["ip-newer"]
		_, hasFresh1After := rl.buckets["ip-fresh-1"]
		_, hasFresh2After := rl.buckets["ip-fresh-2"]
		nAfter := len(rl.buckets)
		rl.mu.Unlock()

		if nAfter != 3 {
			t.Fatalf("buckets len = %d, want 3", nAfter)
		}
		if hasOlderAfter {
			t.Fatal("expected oldest bucket ip-older to be evicted when none expired")
		}
		if !hasNewerAfter || !hasFresh1After || !hasFresh2After {
			t.Fatalf("unexpected eviction state: newer=%v fresh1=%v fresh2=%v", hasNewerAfter, hasFresh1After, hasFresh2After)
		}
	})

	t.Run("default cap enforces maxBuckets 10000", func(t *testing.T) {
		rl := NewRateLimiter(5, false)
		defer rl.Stop()

		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := range maxBuckets + 50 {
			ip := "10.0." + string(rune('0'+(i/1000)%10)) + "." + string(rune('0'+(i/100)%10)) + string(rune('0'+(i/10)%10)) + string(rune('0'+i%10))
			rl.allow(ip, t0.Add(time.Duration(i)*time.Millisecond))
		}

		rl.mu.Lock()
		n := len(rl.buckets)
		rl.mu.Unlock()
		if n != maxBuckets {
			t.Fatalf("buckets len = %d, want %d", n, maxBuckets)
		}
	})
}
