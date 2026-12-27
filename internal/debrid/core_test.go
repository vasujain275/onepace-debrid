package debrid

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type stubProvider struct {
	name string
	code string
}

func (s *stubProvider) Name() string                            { return s.name }
func (s *stubProvider) Code() string                            { return s.code }
func (s *stubProvider) VerifyKey(context.Context, string) error { return nil }
func (s *stubProvider) CheckCached(context.Context, string, []string) (map[string]CachedResult, error) {
	return nil, nil
}
func (s *stubProvider) ListTorrents(context.Context, string) ([]TorrentInfo, error) { return nil, nil }
func (s *stubProvider) GetTorrent(context.Context, string, string) (*TorrentInfo, error) {
	return nil, nil
}
func (s *stubProvider) CreateTorrent(context.Context, string, string, CreateOptions) (*TorrentInfo, error) {
	return nil, nil
}
func (s *stubProvider) SelectFiles(context.Context, string, string, []string) error { return nil }
func (s *stubProvider) RequestDownloadLink(context.Context, string, string, string, string) (string, error) {
	return "", nil
}

func TestProviderMeta(t *testing.T) {
	all := SupportedProviders()
	if len(all) != 5 {
		t.Fatalf("len(SupportedProviders()) = %d, want 5", len(all))
	}
	wantCodes := []string{"TB", "RD", "AD", "PM", "DL"}
	for i, code := range wantCodes {
		if all[i].Code != code {
			t.Fatalf("provider[%d].Code = %q, want %q", i, all[i].Code, code)
		}
		meta, ok := ProviderMetaFor(all[i].ID)
		if !ok || meta.Code != code {
			t.Fatalf("ProviderMetaFor(%q) = (%+v, %v)", all[i].ID, meta, ok)
		}
	}
	if _, ok := ProviderMetaFor("unknown"); ok {
		t.Fatal("expected unknown provider to return false")
	}
	// SupportedProviders returns a defensive copy.
	all[0].Code = "XX"
	if again, _ := ProviderMetaFor(ProviderTorBox); again.Code != "TB" {
		t.Fatal("SupportedProviders mutated internal state")
	}
}

func TestRegistry(t *testing.T) {
	tb := &stubProvider{name: ProviderTorBox, code: "TB"}
	rd := &stubProvider{name: ProviderRealDebrid, code: "RD"}
	reg := NewRegistry(tb, nil, rd)

	if got, ok := reg.Get("  TORBOX "); !ok || got != tb {
		t.Fatalf("Get(torbox) = (%v, %v)", got, ok)
	}
	if got, ok := reg.Get(ProviderRealDebrid); !ok || got != rd {
		t.Fatalf("Get(realdebrid) = (%v, %v)", got, ok)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatal("expected missing provider to return false")
	}
	all := reg.All()
	if len(all) != 2 || all[0] != tb || all[1] != rd {
		t.Fatalf("All() = %+v", all)
	}

	// Replace existing keeps order.
	tb2 := &stubProvider{name: ProviderTorBox, code: "TB2"}
	reg.Register(tb2)
	got, ok := reg.Get(ProviderTorBox)
	if !ok || got != tb2 {
		t.Fatal("Register did not replace provider")
	}
	if len(reg.All()) != 2 {
		t.Fatalf("All() len = %d, want 2", len(reg.All()))
	}
}

func TestDoWithRetry(t *testing.T) {
	t.Run("retries GET on 503 then succeeds", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()

		resp, err := DoWithRetry(context.Background(), srv.Client(), func() (*http.Request, error) {
			return http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		}, 2)
		if err != nil {
			t.Fatalf("DoWithRetry err: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || attempts.Load() != 3 {
			t.Fatalf("status=%d attempts=%d", resp.StatusCode, attempts.Load())
		}
	})

	t.Run("does not retry POST", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		resp, err := DoWithRetry(context.Background(), srv.Client(), func() (*http.Request, error) {
			return http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
		}, 3)
		if err != nil {
			t.Fatalf("DoWithRetry err: %v", err)
		}
		defer resp.Body.Close()
		if attempts.Load() != 1 || resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("attempts=%d status=%d, want 1 and 503", attempts.Load(), resp.StatusCode)
		}
	})

	t.Run("respects context cancellation during 429 retry-after", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		_, err := DoWithRetry(ctx, srv.Client(), func() (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		}, 2)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
	})
}

func TestReadBodyLimitedAndHelpers(t *testing.T) {
	if _, err := ReadBodyLimited(strings.NewReader("123456"), 5); err == nil {
		t.Fatal("expected error when body exceeds limit")
	}
	b, err := ReadBodyLimited(strings.NewReader("12345"), 5)
	if err != nil || string(b) != "12345" {
		t.Fatalf("ReadBodyLimited = (%q, %v)", string(b), err)
	}

	if err := ValidateDownloadURL("https://cdn.example/video.mkv"); err != nil {
		t.Fatalf("ValidateDownloadURL valid err: %v", err)
	}
	for _, bad := range []string{"", "ftp://example.com/a", "/relative"} {
		if err := ValidateDownloadURL(bad); err == nil {
			t.Fatalf("expected ValidateDownloadURL(%q) to fail", bad)
		}
	}

	scrubbed := ScrubSecret("err with key+1/2 and key%2B1%2F2", "key+1/2")
	if strings.Contains(scrubbed, "key+1/2") || strings.Contains(scrubbed, "key%2B1%2F2") {
		t.Fatalf("ScrubSecret leaked secret: %q", scrubbed)
	}
}
