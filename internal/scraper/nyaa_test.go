package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNyaaResolveURL(t *testing.T) {
	const hashLower = "0123456789abcdef0123456789abcdef01234567"
	const hashUpper = "0123456789ABCDEF0123456789ABCDEF01234567"

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case r.URL.Path == "/view/12345":
			fmt.Fprintf(w, `<html><kbd>%s</kbd></html>`, hashUpper)
		case r.URL.Path == "/view/99999":
			fmt.Fprintf(w, `<html><kbd>%s</kbd></html>`, hashLower)
		case r.URL.Path == "/" && strings.EqualFold(r.URL.Query().Get("q"), hashLower):
			http.Redirect(w, r, "/view/99999", http.StatusFound)
		case r.URL.Path == "/view/50000":
			http.Error(w, "boom", http.StatusInternalServerError)
		case r.URL.Path == "/view/40404":
			_, _ = w.Write([]byte(`<html>no hash here</html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Run("view scrape normalizes uppercase hash and bidirectional cache hits", func(t *testing.T) {
		hits.Store(0)
		client := NewNyaaClient(t.TempDir())
		client.BaseURL = srv.URL
		client.MinInterval = 0

		id, hash, err := client.ResolveURL(context.Background(), srv.URL+"/view/12345")
		if err != nil {
			t.Fatalf("ResolveURL view failed: %v", err)
		}
		if id != "12345" || hash != hashLower {
			t.Fatalf("got (%q, %q), want (12345, %q)", id, hash, hashLower)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
		}

		// Reverse lookup by uppercase hash hits cache without HTTP.
		id2, hash2, err := client.ResolveURL(context.Background(), srv.URL+"/?q="+hashUpper)
		if err != nil {
			t.Fatalf("ResolveURL cached hash failed: %v", err)
		}
		if id2 != "12345" || hash2 != hashLower {
			t.Fatalf("got (%q, %q), want (12345, %q)", id2, hash2, hashLower)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected cache hit with 1 total HTTP hit, got %d", hits.Load())
		}

		// Verify LookupIDByHash and DownloadURL helpers.
		gotID, err := client.LookupIDByHash(context.Background(), hashUpper)
		if err != nil || gotID != "12345" {
			t.Fatalf("LookupIDByHash got (%q, %v), want (12345, nil)", gotID, err)
		}
		if want := srv.URL + "/download/12345.torrent"; client.DownloadURL("12345") != want {
			t.Fatalf("DownloadURL = %q, want %q", client.DownloadURL("12345"), want)
		}
	})

	t.Run("search redirect handles uppercase hex and caches both ways", func(t *testing.T) {
		hits.Store(0)
		client := NewNyaaClient(t.TempDir())
		client.BaseURL = srv.URL
		client.MinInterval = 0

		id, hash, err := client.ResolveURL(context.Background(), srv.URL+"/?q="+hashUpper)
		if err != nil {
			t.Fatalf("ResolveURL search failed: %v", err)
		}
		if id != "99999" || hash != hashLower {
			t.Fatalf("got (%q, %q), want (99999, %q)", id, hash, hashLower)
		}
		if got := hits.Load(); got != 2 {
			t.Fatalf("expected 2 HTTP hits (redirect + view), got %d", got)
		}

		// Forward view lookup now hits cache.
		id2, hash2, err := client.ResolveURL(context.Background(), srv.URL+"/view/99999")
		if err != nil || id2 != "99999" || hash2 != hashLower {
			t.Fatalf("cached view got (%q, %q, %v)", id2, hash2, err)
		}
		if got := hits.Load(); got != 2 {
			t.Fatalf("expected no extra HTTP hit, got %d", got)
		}
	})

	t.Run("HTTP 500 and missing kbd are not cached", func(t *testing.T) {
		cacheDir := t.TempDir()
		client := NewNyaaClient(cacheDir)
		client.BaseURL = srv.URL
		client.MinInterval = 0

		if _, _, err := client.ResolveURL(context.Background(), srv.URL+"/view/50000"); err == nil {
			t.Fatal("expected error for HTTP 500")
		}
		if _, _, err := client.ResolveURL(context.Background(), srv.URL+"/view/40404"); err == nil {
			t.Fatal("expected error for missing kbd")
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "nyaa.json")); !os.IsNotExist(err) {
			t.Fatalf("expected nyaa.json not to be written on failures, stat err=%v", err)
		}
	})
}

func TestNyaaConcurrentResolveAndAtomicCache(t *testing.T) {
	const count = 8
	hashes := make([]string, count)
	for i := range count {
		hashes[i] = fmt.Sprintf("%040x", i+1)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var idx int
		if _, err := fmt.Sscanf(r.URL.Path, "/view/%d", &idx); err != nil || idx < 1 || idx > count {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `<kbd>%s</kbd>`, hashes[idx-1])
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	client := NewNyaaClient(cacheDir)
	client.BaseURL = srv.URL
	client.MinInterval = 0

	var wg sync.WaitGroup
	errs := make(chan error, count*2)
	for i := range count * 2 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := (n % count) + 1
			gotID, gotHash, err := client.ResolveURL(context.Background(), fmt.Sprintf("%s/view/%d", srv.URL, id))
			if err != nil {
				errs <- err
				return
			}
			if gotID != fmt.Sprintf("%d", id) || gotHash != hashes[id-1] {
				errs <- fmt.Errorf("got (%s, %s), want (%d, %s)", gotID, gotHash, id, hashes[id-1])
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ResolveURL error: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(cacheDir, "nyaa.json"))
	if err != nil {
		t.Fatalf("read nyaa.json: %v", err)
	}
	var cached map[string]string
	if err := json.Unmarshal(raw, &cached); err != nil {
		t.Fatalf("nyaa.json invalid JSON: %v", err)
	}
	if len(cached) != count*2 {
		t.Fatalf("expected %d bidirectional cache entries, got %d", count*2, len(cached))
	}
}

func TestNyaaRateLimitHonored(t *testing.T) {
	const h1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const h2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/view/1":
			fmt.Fprintf(w, `<kbd>%s</kbd>`, h1)
		case "/view/2":
			fmt.Fprintf(w, `<kbd>%s</kbd>`, h2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewNyaaClient(t.TempDir())
	client.BaseURL = srv.URL
	client.MinInterval = 60 * time.Millisecond

	start := time.Now()
	if _, _, err := client.ResolveURL(context.Background(), srv.URL+"/view/1"); err != nil {
		t.Fatalf("first resolve failed: %v", err)
	}
	if _, _, err := client.ResolveURL(context.Background(), srv.URL+"/view/2"); err != nil {
		t.Fatalf("second resolve failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("expected rate limit delay >= 50ms, got %v", elapsed)
	}
}
