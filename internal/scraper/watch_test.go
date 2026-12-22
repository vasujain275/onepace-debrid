package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseWatchHTML(t *testing.T) {
	tests := []struct {
		name      string
		html      string
		baseURL   string
		wantCRC   map[string]WatchEntry
		wantSlugs map[string]WatchEntry
	}{
		{
			name: "plain JSON HTML with stills and pixeldrainHref",
			html: `<html><script>window.__DATA__={"slug":"romance-dawn","parts":[` +
				`{"slug":"romance-dawn-01","pixeldrainHref":"/go/romance-dawn-01?crc32=e5f09f49","stills":[{"src":"/_next/static/media/50-still.10z0rb6zbv6n-.jpg","width":1280},{"src":"/_next/static/media/second.jpg"}]},` +
				`{"slug":"romance-dawn-02","pixeldrainHref":"/go/romance-dawn-02?foo=1\u0026crc32=ABCD1234"},` +
				`{"slug":"romance-dawn-03","stills":[{"src":"https://cdn.example/ep3.jpg"}]},` +
				`{"slug":"romance-dawn-04","stills":[]}` +
				`]};</script></html>`,
			baseURL: "https://onepace.net",
			wantCRC: map[string]WatchEntry{
				"E5F09F49": {
					Slug:           "romance-dawn-01",
					CRC32:          "E5F09F49",
					ThumbnailURL:   "https://onepace.net/_next/static/media/50-still.10z0rb6zbv6n-.jpg",
					PixeldrainHref: "/go/romance-dawn-01?crc32=e5f09f49",
				},
				"ABCD1234": {
					Slug:           "romance-dawn-02",
					CRC32:          "ABCD1234",
					PixeldrainHref: "/go/romance-dawn-02?foo=1&crc32=ABCD1234",
				},
			},
			wantSlugs: map[string]WatchEntry{
				"romance-dawn-03": {
					Slug:         "romance-dawn-03",
					ThumbnailURL: "https://cdn.example/ep3.jpg",
				},
			},
		},
		{
			name: "Next.js RSC escaped quotes payload",
			html: `<html><script>self.__next_f.push([1,"{\"slug\":\"orange-town\",\"parts\":[` +
				`{\"slug\":\"orange-town-01\",\"stills\":[{\"alt\":\"ep1\",\"src\":\"/_next/static/media/ot1.jpg\"}],\"pixeldrainHref\":\"/go/orange-town-01?crc32=11223344\"},` +
				`{\"slug\":\"broken-entry\",\"stills\":\"$undefined\",\"pixeldrainHref\":\"/go/broken?crc32=55667788\"},` +
				`{\"slug\":\"malformed-unclosed"` +
				`]}"])</script></html>`,
			baseURL: "https://onepace.net/",
			wantCRC: map[string]WatchEntry{
				"11223344": {
					Slug:           "orange-town-01",
					CRC32:          "11223344",
					ThumbnailURL:   "https://onepace.net/_next/static/media/ot1.jpg",
					PixeldrainHref: "/go/orange-town-01?crc32=11223344",
				},
				"55667788": {
					Slug:           "broken-entry",
					CRC32:          "55667788",
					PixeldrainHref: "/go/broken?crc32=55667788",
				},
			},
		},
		{
			name: "Next.js RSC nested downloads with double-escaped quotes",
			html: `<html><script>self.__next_f.push([1,"{\"slug\":\"romance-dawn\",\"downloads\":[{\"pixeldrainHref\":\"$undefined\"}],\"parts\":[` +
				`{\"slug\":\"romance-dawn-02\",\"title\":\"They Call Him \\\"the Flower\\\" Luffy\",` +
				`\"stills\":[{\"src\":\"/_next/static/media/rd2.jpg\",\"width\":1920}],` +
				`\"downloads\":[{\"pixeldrainHref\":\"$undefined\"},{\"pixeldrainHref\":\"/go/romance-dawn-02?crc32=aabbccdd\"},{\"pixeldrainHref\":\"/go/romance-dawn-02?crc32=1122AABB\"}]}` +
				`]}"])</script></html>`,
			baseURL: "https://onepace.net",
			wantCRC: map[string]WatchEntry{
				"AABBCCDD": {
					Slug:           "romance-dawn-02",
					CRC32:          "AABBCCDD",
					ThumbnailURL:   "https://onepace.net/_next/static/media/rd2.jpg",
					PixeldrainHref: "/go/romance-dawn-02?crc32=aabbccdd",
				},
				"1122AABB": {
					Slug:           "romance-dawn-02",
					CRC32:          "1122AABB",
					ThumbnailURL:   "https://onepace.net/_next/static/media/rd2.jpg",
					PixeldrainHref: "/go/romance-dawn-02?crc32=1122AABB",
				},
			},
			wantSlugs: map[string]WatchEntry{
				"romance-dawn-02": {
					Slug:           "romance-dawn-02",
					CRC32:          "AABBCCDD",
					ThumbnailURL:   "https://onepace.net/_next/static/media/rd2.jpg",
					PixeldrainHref: "/go/romance-dawn-02?crc32=aabbccdd",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idx := ParseWatchHTML([]byte(tc.html), tc.baseURL)
			if idx == nil {
				t.Fatal("ParseWatchHTML returned nil")
			}
			if len(idx.ByCRC32) != len(tc.wantCRC) {
				t.Fatalf("len(ByCRC32) = %d, want %d (%+v)", len(idx.ByCRC32), len(tc.wantCRC), idx.ByCRC32)
			}
			for crc, want := range tc.wantCRC {
				got, ok := idx.ByCRC32[crc]
				if !ok {
					t.Fatalf("missing CRC32 %s in ByCRC32: %+v", crc, idx.ByCRC32)
				}
				if got != want {
					t.Fatalf("ByCRC32[%s] = %+v, want %+v", crc, got, want)
				}
			}
			for slug, want := range tc.wantSlugs {
				got, ok := idx.BySlug[slug]
				if !ok {
					t.Fatalf("missing slug %s in BySlug: %+v", slug, idx.BySlug)
				}
				if got != want {
					t.Fatalf("BySlug[%s] = %+v, want %+v", slug, got, want)
				}
			}
			if _, ok := idx.BySlug["romance-dawn-04"]; ok {
				t.Fatalf("expected empty entry romance-dawn-04 to be skipped")
			}
		})
	}
}

func TestWatchClientFetchIndexFallbackOn500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := &WatchClient{
		BaseURL:  srv.URL,
		WatchURL: srv.URL + "/en/watch",
	}
	idx := client.FetchIndex(context.Background())
	if idx == nil {
		t.Fatal("expected non-nil empty WatchIndex on HTTP 500")
	}
	if len(idx.ByCRC32) != 0 || len(idx.BySlug) != 0 {
		t.Fatalf("expected empty index on HTTP 500, got %+v", idx)
	}
}

func TestWatchClientResolvePixeldrainID(t *testing.T) {
	var (
		netCalls atomic.Int32
		comCalls atomic.Int32
		errCalls atomic.Int32
		pdHits   atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/go/ro-01":
			netCalls.Add(1)
			http.Redirect(w, r, "https://pixeldrain.net/u/AbC123xy", http.StatusFound)
		case "/go/ro-02":
			comCalls.Add(1)
			http.Redirect(w, r, "https://pixeldrain.com/u/ZyX987ba", http.StatusFound)
		case "/go/fail-500":
			errCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		case "/go/fail-404":
			errCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case "/u/AbC123xy", "/u/ZyX987ba":
			pdHits.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	client := &WatchClient{
		BaseURL:     srv.URL,
		WatchURL:    srv.URL + "/en/watch",
		CacheDir:    cacheDir,
		MinInterval: 0,
	}

	e1 := WatchEntry{Slug: "ro-01", CRC32: "E5F09F49", PixeldrainHref: "/go/ro-01?crc32=E5F09F49"}
	if got := client.ResolvePixeldrainID(context.Background(), e1); got != "AbC123xy" {
		t.Fatalf("ResolvePixeldrainID(ro-01) = %q, want AbC123xy", got)
	}
	// Second call hits cache (0 extra HTTP requests).
	if got := client.ResolvePixeldrainID(context.Background(), e1); got != "AbC123xy" {
		t.Fatalf("cached ResolvePixeldrainID(ro-01) = %q, want AbC123xy", got)
	}
	// Lookup by href only also hits cache.
	if got := client.ResolvePixeldrainID(context.Background(), WatchEntry{PixeldrainHref: e1.PixeldrainHref}); got != "AbC123xy" {
		t.Fatalf("href-cached ResolvePixeldrainID(ro-01) = %q, want AbC123xy", got)
	}
	if netCalls.Load() != 1 {
		t.Fatalf("ro-01 HTTP calls = %d, want 1", netCalls.Load())
	}

	e2 := WatchEntry{Slug: "ro-02", CRC32: "12345678", PixeldrainHref: srv.URL + "/go/ro-02?crc32=12345678"}
	if got := client.ResolvePixeldrainID(context.Background(), e2); got != "ZyX987ba" {
		t.Fatalf("ResolvePixeldrainID(ro-02) = %q, want ZyX987ba", got)
	}
	if comCalls.Load() != 1 {
		t.Fatalf("ro-02 HTTP calls = %d, want 1", comCalls.Load())
	}
	if pdHits.Load() != 0 {
		t.Fatalf("client followed redirect to pixeldrain (%d hits); want 0", pdHits.Load())
	}

	// Verify 500/404 are never cached.
	e500 := WatchEntry{Slug: "fail-500", CRC32: "DEAD0500", PixeldrainHref: "/go/fail-500?crc32=DEAD0500"}
	e404 := WatchEntry{Slug: "fail-404", CRC32: "DEAD0404", PixeldrainHref: "/go/fail-404?crc32=DEAD0404"}
	if got := client.ResolvePixeldrainID(context.Background(), e500); got != "" {
		t.Fatalf("expected empty ID on 500, got %q", got)
	}
	if got := client.ResolvePixeldrainID(context.Background(), e500); got != "" {
		t.Fatalf("expected empty ID on 2nd 500, got %q", got)
	}
	if got := client.ResolvePixeldrainID(context.Background(), e404); got != "" {
		t.Fatalf("expected empty ID on 404, got %q", got)
	}
	if got := client.ResolvePixeldrainID(context.Background(), e404); got != "" {
		t.Fatalf("expected empty ID on 2nd 404, got %q", got)
	}
	if errCalls.Load() != 4 {
		t.Fatalf("failure HTTP calls = %d, want 4 (failures must not be cached)", errCalls.Load())
	}

	// Verify cache file content on disk.
	raw, err := os.ReadFile(filepath.Join(cacheDir, "pixeldrain.json"))
	if err != nil {
		t.Fatalf("read pixeldrain.json: %v", err)
	}
	var cached map[string]string
	if err := json.Unmarshal(raw, &cached); err != nil {
		t.Fatalf("unmarshal pixeldrain.json: %v", err)
	}
	if cached["E5F09F49"] != "AbC123xy" || cached[e1.PixeldrainHref] != "AbC123xy" {
		t.Fatalf("unexpected cache entries for ro-01: %+v", cached)
	}
	if cached["12345678"] != "ZyX987ba" {
		t.Fatalf("unexpected cache entry for ro-02: %+v", cached)
	}
	if _, exists := cached["DEAD0500"]; exists {
		t.Fatalf("500 failure leaked into cache: %+v", cached)
	}
	if _, exists := cached["DEAD0404"]; exists {
		t.Fatalf("404 failure leaked into cache: %+v", cached)
	}
}

func TestWatchClientResolvePixeldrainIDRetry429(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/go/ro-429" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		http.Redirect(w, r, "https://pixeldrain.net/u/RetryOk1", http.StatusFound)
	}))
	defer srv.Close()

	client := &WatchClient{
		BaseURL:     srv.URL,
		WatchURL:    srv.URL + "/en/watch",
		CacheDir:    t.TempDir(),
		MinInterval: 0,
	}

	entry := WatchEntry{Slug: "ro-429", CRC32: "00000429", PixeldrainHref: "/go/ro-429?crc32=00000429"}
	if got := client.ResolvePixeldrainID(context.Background(), entry); got != "RetryOk1" {
		t.Fatalf("ResolvePixeldrainID(ro-429) = %q, want RetryOk1", got)
	}
	if calls.Load() != 2 {
		t.Fatalf("HTTP calls = %d, want 2 (initial 429 + 1 retry)", calls.Load())
	}
}

func TestWatchParseRetryAfter(t *testing.T) {
	past := time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat)
	future := time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)
	tests := []struct {
		name string
		val  string
		want time.Duration
	}{
		{"empty defaults", "", defaultRetryAfter},
		{"invalid defaults", "bogus", defaultRetryAfter},
		{"zero", "0", 0},
		{"small secs", "3", 3 * time.Second},
		{"capped secs", "60", maxRetryAfter},
		{"overflow secs capped", "999999999999", maxRetryAfter},
		{"past http-date", past, 0},
		{"future http-date capped", future, maxRetryAfter},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseRetryAfter(tc.val); got != tc.want {
				t.Fatalf("parseRetryAfter(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestWatchClientResolvePixeldrainIDRetryEdgeCases(t *testing.T) {
	var exhaustCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/go/exhaust":
			exhaustCalls.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/go/cancel":
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/go/warn":
			w.Header().Set("Location", "https://other.example/secret/path?token=leaked")
			w.WriteHeader(http.StatusFound)
		case "/go/301":
			http.Redirect(w, r, "https://pixeldrain.net/u/Id301xxx", http.StatusMovedPermanently)
		case "/go/303":
			http.Redirect(w, r, "https://pixeldrain.net/u/Id303xxx", http.StatusSeeOther)
		case "/go/307":
			http.Redirect(w, r, "https://pixeldrain.net/u/Id307xxx", http.StatusTemporaryRedirect)
		case "/go/308":
			http.Redirect(w, r, "https://pixeldrain.net/u/Id308xxx", http.StatusPermanentRedirect)
		case "/go/300":
			w.Header().Set("Location", "https://pixeldrain.net/u/Id300xxx")
			w.WriteHeader(http.StatusMultipleChoices)
		case "/go/304":
			w.Header().Set("Location", "https://pixeldrain.net/u/Id304xxx")
			w.WriteHeader(http.StatusNotModified)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	client := &WatchClient{
		BaseURL:     srv.URL,
		WatchURL:    srv.URL + "/en/watch",
		Logger:      logger,
		MinInterval: 0,
	}

	// Retry exhaustion: initial + 2 retries = 3 calls.
	if got := client.ResolvePixeldrainID(context.Background(), WatchEntry{Slug: "exhaust", PixeldrainHref: "/go/exhaust"}); got != "" {
		t.Fatalf("exhausted 429 got %q, want empty", got)
	}
	if exhaustCalls.Load() != maxWatchRetries+1 {
		t.Fatalf("exhausted 429 calls = %d, want %d", exhaustCalls.Load(), maxWatchRetries+1)
	}

	// Backoff context cancellation returns promptly.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if got := client.ResolvePixeldrainID(ctx, WatchEntry{Slug: "cancel", PixeldrainHref: "/go/cancel"}); got != "" {
		t.Fatalf("cancelled 429 got %q, want empty", got)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancelled 429 took %v, expected prompt return", elapsed)
	}

	// Redirect statuses: 301/303/307/308 accepted; 300/304 rejected.
	statusTests := []struct {
		path string
		want string
	}{
		{"/go/301", "Id301xxx"},
		{"/go/303", "Id303xxx"},
		{"/go/307", "Id307xxx"},
		{"/go/308", "Id308xxx"},
		{"/go/300", ""},
		{"/go/304", ""},
	}
	for _, tc := range statusTests {
		if got := client.ResolvePixeldrainID(context.Background(), WatchEntry{Slug: tc.path, PixeldrainHref: tc.path}); got != tc.want {
			t.Fatalf("%s = %q, want %q", tc.path, got, tc.want)
		}
	}

	// 10-warn cap + host-only location (no path/query leak).
	logBuf.Reset()
	warnClient := &WatchClient{
		BaseURL:     srv.URL,
		WatchURL:    srv.URL + "/en/watch",
		Logger:      logger,
		MinInterval: 0,
	}
	for i := 0; i < maxWatchResolveWarns+2; i++ {
		if got := warnClient.ResolvePixeldrainID(context.Background(), WatchEntry{Slug: "warn", CRC32: "AAAABBBB", PixeldrainHref: "/go/warn"}); got != "" {
			t.Fatalf("unmatched location got %q, want empty", got)
		}
	}
	logs := logBuf.String()
	if got := strings.Count(logs, "level=WARN"); got != maxWatchResolveWarns {
		t.Fatalf("WARN count = %d, want %d\nlogs:\n%s", got, maxWatchResolveWarns, logs)
	}
	if got := strings.Count(logs, "level=DEBUG"); got != 2 {
		t.Fatalf("DEBUG count = %d, want 2\nlogs:\n%s", got, logs)
	}
	if !strings.Contains(logs, "location=other.example") {
		t.Fatalf("expected host-only location=other.example in logs:\n%s", logs)
	}
	if strings.Contains(logs, "secret") || strings.Contains(logs, "token=leaked") {
		t.Fatalf("location path/query leaked into logs:\n%s", logs)
	}
}
