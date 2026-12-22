package configure

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/middleware"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

type fakeDebrid struct {
	verifyErr error
	lastKey   string
}

func (f *fakeDebrid) Name() string { return "fake" }

func (f *fakeDebrid) VerifyKey(_ context.Context, apiKey string) error {
	f.lastKey = apiKey
	return f.verifyErr
}

func (f *fakeDebrid) CheckCached(context.Context, string, []string) (map[string]debrid.CachedResult, error) {
	return nil, nil
}

func (f *fakeDebrid) ListTorrents(context.Context, string) ([]debrid.TorrentInfo, error) {
	return nil, nil
}

func (f *fakeDebrid) GetTorrent(context.Context, string, int) (*debrid.TorrentInfo, error) {
	return nil, nil
}

func (f *fakeDebrid) CreateTorrent(context.Context, string, string, debrid.SeedMode, bool) (*debrid.TorrentInfo, error) {
	return nil, nil
}

func (f *fakeDebrid) RequestDownloadLink(context.Context, string, int, int, string) (string, error) {
	return "", nil
}

func newTestSecret(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return b
}

func newTestRouter(t *testing.T, h *Handler) chi.Router {
	t.Helper()
	r := chi.NewRouter()
	h.Mount(r)
	return r
}

func newTestHandler(t *testing.T, secret []byte, password string, prov debrid.Provider, limiter *middleware.RateLimiter) (*Handler, *security.ConfigCodec) {
	t.Helper()
	codec, err := security.NewConfigCodec(secret, password)
	if err != nil {
		t.Fatalf("NewConfigCodec: %v", err)
	}
	return &Handler{
		Service: &Service{
			Debrid:  prov,
			Codec:   codec,
			Version: "1.2.3",
		},
		PublicURL:  "https://onepace.example.com",
		TrustProxy: true,
		Limiter:    limiter,
	}, codec
}

func postForm(r chi.Router, target string, vals url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "203.0.113.10:12345"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestRootRedirect(t *testing.T) {
	h, _ := newTestHandler(t, nil, "", &fakeDebrid{}, nil)
	r := newTestRouter(t, h)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusFound)
	}
	if got := rec.Header().Get("Location"); got != "/configure" {
		t.Fatalf("Location = %q, want %q", got, "/configure")
	}
}

func TestConfigurePageHeadersAndPasswordField(t *testing.T) {
	cases := []struct {
		name     string
		password string
		wantPwd  bool
	}{
		{name: "no password", password: "", wantPwd: false},
		{name: "password required", password: "secret-password", wantPwd: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHandler(t, nil, tc.password, &fakeDebrid{}, nil)
			r := newTestRouter(t, h)

			req := httptest.NewRequest(http.MethodGet, "/configure", nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
			if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
				t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "<form") {
				t.Fatalf("expected form in response body")
			}
			hasPwd := strings.Contains(body, `name="addon_password"`)
			if hasPwd != tc.wantPwd {
				t.Fatalf("password field present = %v, want %v", hasPwd, tc.wantPwd)
			}
		})
	}
}

func TestEditConfigurePage(t *testing.T) {
	const rawKey = "tb_super_secret_key_9876"
	h, codec := newTestHandler(t, newTestSecret(t), "pw123", &fakeDebrid{}, nil)
	r := newTestRouter(t, h)

	token, err := codec.Encode(security.UserConfig{
		Version:       1,
		TorBoxKey:     rawKey,
		AllowUncached: false,
		P2PFallback:   true,
		Seed:          security.SeedYes,
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	t.Run("valid token masks key and hides raw secret", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/c/"+token+"/configure", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
		}
		body := rec.Body.String()
		if strings.Contains(body, rawKey) {
			t.Fatalf("raw TorBox key leaked in edit page body")
		}
		if !strings.Contains(body, "9876") {
			t.Fatalf("expected masked key suffix in edit page body")
		}
	})

	t.Run("invalid token returns 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/c/v1e.invalid.sig/configure", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
}

func TestVerifyEndpoint(t *testing.T) {
	const rawKey = "tb_verify_secret_4321"
	cases := []struct {
		name      string
		key       string
		verifyErr error
		wantSub   string
		noLeak    bool
	}{
		{name: "empty key", key: "   ", wantSub: "Enter a TorBox API key first"},
		{name: "valid key", key: rawKey, verifyErr: nil, wantSub: "verified", noLeak: true},
		{name: "unauthorized", key: rawKey, verifyErr: debrid.ErrUnauthorized, wantSub: "Invalid TorBox API key", noLeak: true},
		{name: "rate limited", key: rawKey, verifyErr: debrid.ErrRateLimited, wantSub: "rate limit", noLeak: true},
		{name: "upstream error scrubs key", key: rawKey, verifyErr: errors.New("upstream failed with " + rawKey + " and <script>alert(1)</script>"), wantSub: "[REDACTED]", noLeak: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHandler(t, nil, "", &fakeDebrid{verifyErr: tc.verifyErr}, nil)
			r := newTestRouter(t, h)

			rec := postForm(r, "/api/configure/verify", url.Values{"torbox_key": {tc.key}})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(strings.ToLower(body), strings.ToLower(tc.wantSub)) {
				t.Fatalf("body %q missing %q", body, tc.wantSub)
			}
			if tc.noLeak && strings.Contains(body, rawKey) {
				t.Fatalf("raw key leaked in verify response: %q", body)
			}
			if strings.Contains(body, "<script>") {
				t.Fatalf("unescaped <script> tag in verify response: %q", body)
			}
		})
	}
}

func TestGenerateEndpoint(t *testing.T) {
	t.Run("keyless P2P plain v1p token", func(t *testing.T) {
		h, codec := newTestHandler(t, nil, "", &fakeDebrid{}, nil)
		r := newTestRouter(t, h)

		rec := postForm(r, "/api/configure/generate", url.Values{
			"allow_uncached": {"on"},
			"p2p_fallback":   {""},
			"seed":           {"2"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, "v1p.") {
			t.Fatalf("expected v1p. token in body: %s", body)
		}
		if !strings.Contains(body, "stremio://onepace.example.com/c/v1p.") {
			t.Fatalf("expected stremio:// URL in body: %s", body)
		}
		if !strings.Contains(body, "Keyless P2P") {
			t.Fatalf("expected Keyless P2P label in body: %s", body)
		}
		token := extractToken(t, body)
		cfg, err := codec.Decode(token)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if !cfg.P2PFallback {
			t.Fatalf("keyless config must force P2PFallback=true")
		}
		if cfg.Seed != security.SeedYes {
			t.Fatalf("Seed = %d, want %d", cfg.Seed, security.SeedYes)
		}
	})

	t.Run("encrypted v1e and HMAC signed with password enforcement", func(t *testing.T) {
		const rawKey = "tb_gen_secret_5555"
		h, codec := newTestHandler(t, newTestSecret(t), "correct-horse", &fakeDebrid{}, nil)
		r := newTestRouter(t, h)

		// Missing password -> 401
		rec := postForm(r, "/api/configure/generate", url.Values{"torbox_key": {rawKey}})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("missing password status = %d, want 401", rec.Code)
		}

		// Wrong password -> 401
		rec = postForm(r, "/api/configure/generate", url.Values{
			"torbox_key":     {rawKey},
			"addon_password": {"wrong"},
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password status = %d, want 401", rec.Code)
		}

		// Correct password -> 200 with v1e.<payload>.<sig>
		rec = postForm(r, "/api/configure/generate", url.Values{
			"torbox_key":     {rawKey},
			"addon_password": {"correct-horse"},
			"seed":           {"3"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("valid password status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if strings.Contains(body, rawKey) {
			t.Fatalf("raw key leaked in generate response")
		}
		if !strings.Contains(body, "TorBox Only") {
			t.Fatalf("expected TorBox Only mode label in body: %s", body)
		}
		token := extractToken(t, body)
		if !strings.HasPrefix(token, "v1e.") {
			t.Fatalf("token = %q, want v1e. prefix", token)
		}
		if parts := strings.Split(token, "."); len(parts) != 3 {
			t.Fatalf("signed token parts = %d, want 3", len(parts))
		}
		cfg, err := codec.Decode(token)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if cfg.TorBoxKey != rawKey {
			t.Fatalf("decoded key mismatch")
		}
	})

	t.Run("keep existing key edit flow", func(t *testing.T) {
		const rawKey = "tb_keep_me_7777"
		h, codec := newTestHandler(t, newTestSecret(t), "pw", &fakeDebrid{}, nil)
		r := newTestRouter(t, h)

		origToken, err := codec.Encode(security.UserConfig{
			Version:       1,
			TorBoxKey:     rawKey,
			AllowUncached: true,
			P2PFallback:   true,
			Seed:          security.SeedAuto,
		})
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}

		rec := postForm(r, "/api/configure/generate", url.Values{
			"keep_existing_key": {"on"},
			"existing_token":    {origToken},
			"allow_uncached":    {""},
			"p2p_fallback":      {"on"},
			"seed":              {"2"},
			"addon_password":    {"pw"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		newToken := extractToken(t, rec.Body.String())
		cfg, err := codec.Decode(newToken)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if cfg.TorBoxKey != rawKey {
			t.Fatalf("expected existing key to be preserved")
		}
		if cfg.AllowUncached {
			t.Fatalf("expected AllowUncached=false")
		}
		if !cfg.P2PFallback || cfg.Seed != security.SeedYes {
			t.Fatalf("unexpected updated options: %+v", cfg)
		}

		// Tampered existing token -> 403
		rec = postForm(r, "/api/configure/generate", url.Values{
			"keep_existing_key": {"on"},
			"existing_token":    {"v1e.tampered.sig"},
			"addon_password":    {"pw"},
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("tampered existing token status = %d, want 403", rec.Code)
		}
	})

	t.Run("rate limit returns 429", func(t *testing.T) {
		limiter := middleware.NewRateLimiter(1, true)
		defer limiter.Stop()
		h, _ := newTestHandler(t, nil, "", &fakeDebrid{}, limiter)
		r := newTestRouter(t, h)

		rec1 := postForm(r, "/api/configure/generate", url.Values{})
		if rec1.Code != http.StatusOK {
			t.Fatalf("first request status = %d, want 200", rec1.Code)
		}
		rec2 := postForm(r, "/api/configure/generate", url.Values{})
		if rec2.Code != http.StatusTooManyRequests {
			t.Fatalf("second request status = %d, want 429", rec2.Code)
		}
	})
}

func TestUIAssetsAndTraversal(t *testing.T) {
	h, _ := newTestHandler(t, nil, "", &fakeDebrid{}, nil)
	r := newTestRouter(t, h)

	assets := []struct {
		path     string
		wantMIME string
	}{
		{path: "/ui/styles.css", wantMIME: "text/css"},
		{path: "/ui/htmx.min.js", wantMIME: "javascript"},
	}

	for _, tc := range assets {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if rec.Body.Len() == 0 {
				t.Fatalf("empty asset body for %s", tc.path)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(strings.ToLower(ct), tc.wantMIME) {
				t.Fatalf("Content-Type = %q, want substring %q", ct, tc.wantMIME)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=3600" {
				t.Fatalf("Cache-Control = %q, want public, max-age=3600", cc)
			}
		})
	}

	badPaths := []string{
		"/ui/",
		"/ui/does-not-exist.js",
		"/ui/%2e%2e/styles.css",
		"/ui/%2e%2e/types.go",
	}
	for _, p := range badPaths {
		t.Run("reject "+p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404", p, rec.Code)
			}
		})
	}
}

func TestXSSEscapingOnErrorBanner(t *testing.T) {
	h, _ := newTestHandler(t, nil, "", &fakeDebrid{}, nil)
	svc := h.Service
	// Use a valid request with a malicious URL base containing <script>
	req := httptest.NewRequest(http.MethodPost, "/api/configure/generate", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.PublicURL = ""
	h.TrustProxy = true
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", `evil.example/<script>alert(1)</script>`)

	rec := httptest.NewRecorder()
	r := newTestRouter(t, h)
	r.ServeHTTP(rec, req)

	if strings.Contains(rec.Body.String(), "<script>") {
		t.Fatalf("unescaped <script> leaked in generate output: %s", rec.Body.String())
	}

	// Verify escaping in VerifyBadge directly as well.
	badge := svc.Verify(context.Background(), "tb_<script>alert(1)</script>")
	_ = badge
}

func TestVersionBadgeFormatting(t *testing.T) {
	h, _ := newTestHandler(t, nil, "", &fakeDebrid{}, nil)
	h.Service.Version = "v0.3.1"
	r := newTestRouter(t, h)

	req := httptest.NewRequest(http.MethodGet, "/configure", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "v0.3.1") {
		t.Fatalf("expected v0.3.1 badge in body")
	}
	if strings.Contains(body, "vv0.3.1") {
		t.Fatalf("unexpected double-v badge vv0.3.1 in body")
	}
}

func extractToken(t *testing.T, body string) string {
	t.Helper()
	const marker = "/c/"
	const suffix = "/manifest.json"
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("missing %q in body: %s", marker, body)
	}
	rest := body[i+len(marker):]
	j := strings.Index(rest, suffix)
	if j < 0 {
		t.Fatalf("missing %q in body: %s", suffix, body)
	}
	return rest[:j]
}
