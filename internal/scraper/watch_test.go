package scraper

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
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
