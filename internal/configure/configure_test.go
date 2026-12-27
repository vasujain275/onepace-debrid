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
	name      string
	code      string
	verifyErr error
	lastKey   string
}

func (f *fakeDebrid) Name() string {
	if f.name != "" {
		return f.name
	}
	return debrid.ProviderTorBox
}

func (f *fakeDebrid) Code() string {
	if f.code != "" {
		return f.code
	}
	return "TB"
}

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

func (f *fakeDebrid) GetTorrent(context.Context, string, string) (*debrid.TorrentInfo, error) {
	return nil, nil
}

func (f *fakeDebrid) CreateTorrent(context.Context, string, string, debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	return nil, nil
}

func (f *fakeDebrid) SelectFiles(context.Context, string, string, []string) error {
	return nil
}

func (f *fakeDebrid) RequestDownloadLink(context.Context, string, string, string, string) (string, error) {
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
	return newTestHandlerWithRegistry(t, secret, password, debrid.NewRegistry(prov), limiter)
}

func newTestHandlerWithRegistry(t *testing.T, secret []byte, password string, reg *debrid.Registry, limiter *middleware.RateLimiter) (*Handler, *security.ConfigCodec) {
	t.Helper()
	codec, err := security.NewConfigCodec(secret, password)
	if err != nil {
		t.Fatalf("NewConfigCodec: %v", err)
	}
	return &Handler{
		Service: &Service{
			Debrid:  reg,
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

func TestConfigurePageHeadersAndPasswordFieldAndControls(t *testing.T) {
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
			for _, want := range []string{
				`id="add-provider-select"`,
				`id="add-provider-btn"`,
				`data-move-up`,
				`data-move-down`,
				`data-remove-provider`,
				`name="pixeldrain_mode"`,
				`Seed Mode (TorBox only)`,
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("configure page missing %q", want)
				}
			}
			hasPwd := strings.Contains(body, `name="addon_password"`)
			if hasPwd != tc.wantPwd {
				t.Fatalf("password field present = %v, want %v", hasPwd, tc.wantPwd)
			}
		})
	}
}

func TestEditConfigurePage(t *testing.T) {
	const rawTBKey = "tb_super_secret_key_9876"
	const rawRDKey = "rd_super_secret_key_4321"
	h, codec := newTestHandler(t, newTestSecret(t), "pw123", &fakeDebrid{}, nil)
	r := newTestRouter(t, h)

	token, err := codec.Encode(security.UserConfig{
		Version: 2,
		Providers: []security.ProviderConfig{
			{Provider: debrid.ProviderRealDebrid, APIKey: rawRDKey},
			{Provider: debrid.ProviderTorBox, APIKey: rawTBKey},
		},
		AllowUncached:  false,
		P2PFallback:    true,
		Seed:           security.SeedYes,
		PixeldrainMode: security.PixeldrainFallback,
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	t.Run("valid token masks keys and hides raw secrets", func(t *testing.T) {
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
		if strings.Contains(body, rawTBKey) || strings.Contains(body, rawRDKey) {
			t.Fatalf("raw provider key leaked in edit page body")
		}
		for _, want := range []string{
			"••••9876",
			"••••4321",
			`name="keep_existing_realdebrid"`,
			`name="keep_existing_torbox"`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("edit page missing %q", want)
			}
		}
		if strings.Index(body, `data-provider-card="realdebrid"`) > strings.Index(body, `data-provider-card="torbox"`) {
			t.Fatalf("expected realdebrid card rendered before torbox card")
		}
	})

	t.Run("invalid token returns 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/c/v2e.invalid.sig/configure", nil)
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
		form      url.Values
		provider  *fakeDebrid
		wantSub   string
		noLeakKey string
	}{
		{
			name:     "empty key torbox fallback",
			form:     url.Values{"torbox_key": {"   "}},
			provider: &fakeDebrid{name: debrid.ProviderTorBox, code: "TB"},
			wantSub:  "Enter a TorBox API key first",
		},
		{
			name:      "valid torbox key via legacy param",
			form:      url.Values{"torbox_key": {rawKey}},
			provider:  &fakeDebrid{name: debrid.ProviderTorBox, code: "TB"},
			wantSub:   "TorBox API key verified",
			noLeakKey: rawKey,
		},
		{
			name:      "valid realdebrid key via provider+api_key",
			form:      url.Values{"provider": {debrid.ProviderRealDebrid}, "api_key": {"rd_secret_1234"}},
			provider:  &fakeDebrid{name: debrid.ProviderRealDebrid, code: "RD"},
			wantSub:   "Real-Debrid API key verified",
			noLeakKey: "rd_secret_1234",
		},
		{
			name:      "valid key via key_<provider>",
			form:      url.Values{"provider": {debrid.ProviderAllDebrid}, "key_alldebrid": {"ad_secret_1234"}},
			provider:  &fakeDebrid{name: debrid.ProviderAllDebrid, code: "AD"},
			wantSub:   "AllDebrid API key verified",
			noLeakKey: "ad_secret_1234",
		},
		{
			name:      "unauthorized",
			form:      url.Values{"provider": {debrid.ProviderTorBox}, "api_key": {rawKey}},
			provider:  &fakeDebrid{name: debrid.ProviderTorBox, code: "TB", verifyErr: debrid.ErrUnauthorized},
			wantSub:   "Invalid TorBox API key",
			noLeakKey: rawKey,
		},
		{
			name:      "rate limited",
			form:      url.Values{"provider": {debrid.ProviderTorBox}, "api_key": {rawKey}},
			provider:  &fakeDebrid{name: debrid.ProviderTorBox, code: "TB", verifyErr: debrid.ErrRateLimited},
			wantSub:   "rate limit",
			noLeakKey: rawKey,
		},
		{
			name:      "unsupported provider",
			form:      url.Values{"provider": {"unknown"}, "api_key": {rawKey}},
			provider:  &fakeDebrid{name: debrid.ProviderTorBox, code: "TB"},
			wantSub:   "Unsupported debrid provider",
			noLeakKey: rawKey,
		},
		{
			name:      "upstream error scrubs key and escapes HTML",
			form:      url.Values{"provider": {debrid.ProviderTorBox}, "api_key": {rawKey}},
			provider:  &fakeDebrid{name: debrid.ProviderTorBox, code: "TB", verifyErr: errors.New("upstream failed with " + rawKey + " and <script>alert(1)</script>")},
			wantSub:   "[REDACTED]",
			noLeakKey: rawKey,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHandler(t, nil, "", tc.provider, nil)
			r := newTestRouter(t, h)

			rec := postForm(r, "/api/configure/verify", tc.form)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(strings.ToLower(body), strings.ToLower(tc.wantSub)) {
				t.Fatalf("body %q missing %q", body, tc.wantSub)
			}
			if tc.noLeakKey != "" && strings.Contains(body, tc.noLeakKey) {
				t.Fatalf("raw key leaked in verify response: %q", body)
			}
			if strings.Contains(body, "<script>") {
				t.Fatalf("unescaped <script> tag in verify response: %q", body)
			}
		})
	}
}

func TestGenerateEndpoint(t *testing.T) {
	t.Run("keyless P2P plain v2p token", func(t *testing.T) {
		h, codec := newTestHandler(t, nil, "", &fakeDebrid{}, nil)
		r := newTestRouter(t, h)

		rec := postForm(r, "/api/configure/generate", url.Values{
			"allow_uncached":  {"on"},
			"p2p_fallback":    {""},
			"seed":            {"2"},
			"pixeldrain_mode": {"fallback"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, "v2p.") {
			t.Fatalf("expected v2p. token in body: %s", body)
		}
		if !strings.Contains(body, "stremio://onepace.example.com/c/v2p.") {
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
		if cfg.PixeldrainMode != security.PixeldrainFallback {
			t.Fatalf("PixeldrainMode = %q, want fallback", cfg.PixeldrainMode)
		}
	})

	t.Run("multi-provider priority stacking and stamp label", func(t *testing.T) {
		reg := debrid.NewRegistry(
			&fakeDebrid{name: debrid.ProviderTorBox, code: "TB"},
			&fakeDebrid{name: debrid.ProviderRealDebrid, code: "RD"},
		)
		h, codec := newTestHandlerWithRegistry(t, newTestSecret(t), "", reg, nil)
		r := newTestRouter(t, h)

		rec := postForm(r, "/api/configure/generate", url.Values{
			"provider_order":  {debrid.ProviderRealDebrid, debrid.ProviderTorBox},
			"key_realdebrid":  {"rd_secret_1111"},
			"key_torbox":      {"tb_secret_2222"},
			"allow_uncached":  {"on"},
			"p2p_fallback":    {"on"},
			"pixeldrain_mode": {"off"},
			"seed":            {"1"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Real-Debrid → TorBox + P2P") {
			t.Fatalf("expected priority stamp in body: %s", body)
		}
		if strings.Contains(body, "rd_secret_1111") || strings.Contains(body, "tb_secret_2222") {
			t.Fatalf("raw keys leaked in response")
		}
		tok := extractToken(t, body)
		if !strings.HasPrefix(tok, "v2e.") {
			t.Fatalf("token = %q, want v2e.", tok)
		}
		cfg, err := codec.Decode(tok)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		eps := cfg.EffectiveProviders()
		if len(eps) != 2 || eps[0].Provider != debrid.ProviderRealDebrid || eps[1].Provider != debrid.ProviderTorBox {
			t.Fatalf("unexpected provider order: %+v", eps)
		}
		if cfg.PixeldrainMode != security.PixeldrainOff {
			t.Fatalf("PixeldrainMode = %q, want off", cfg.PixeldrainMode)
		}
	})

	t.Run("encrypted v2e and HMAC signed with password enforcement", func(t *testing.T) {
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

		// Correct password -> 200 with v2e.<payload>.<sig>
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
		if !strings.HasPrefix(token, "v2e.") {
			t.Fatalf("token = %q, want v2e. prefix", token)
		}
		if parts := strings.Split(token, "."); len(parts) != 3 {
			t.Fatalf("signed token parts = %d, want 3", len(parts))
		}
		cfg, err := codec.Decode(token)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if k, ok := cfg.ProviderKey(debrid.ProviderTorBox); !ok || k != rawKey {
			t.Fatalf("decoded key mismatch: (%q, %v)", k, ok)
		}
	})

	t.Run("keep existing providers edit flow with override and drop", func(t *testing.T) {
		const rawTBKey = "tb_keep_me_7777"
		const rawRDKey = "rd_keep_me_8888"
		h, codec := newTestHandler(t, newTestSecret(t), "pw", &fakeDebrid{}, nil)
		r := newTestRouter(t, h)

		origToken, err := codec.Encode(security.UserConfig{
			Version: 2,
			Providers: []security.ProviderConfig{
				{Provider: debrid.ProviderTorBox, APIKey: rawTBKey},
				{Provider: debrid.ProviderRealDebrid, APIKey: rawRDKey},
			},
			AllowUncached: true,
			P2PFallback:   true,
			Seed:          security.SeedAuto,
		})
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}

		// Keep RD (reordered first), override TB with new key.
		rec := postForm(r, "/api/configure/generate", url.Values{
			"provider_order":           {debrid.ProviderRealDebrid, debrid.ProviderTorBox},
			"keep_existing_realdebrid": {"on"},
			"key_torbox":               {"tb_replaced_9999"},
			"existing_token":           {origToken},
			"allow_uncached":           {""},
			"p2p_fallback":             {"on"},
			"seed":                     {"2"},
			"addon_password":           {"pw"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		newToken := extractToken(t, rec.Body.String())
		cfg, err := codec.Decode(newToken)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		eps := cfg.EffectiveProviders()
		if len(eps) != 2 || eps[0].Provider != debrid.ProviderRealDebrid || eps[0].APIKey != rawRDKey || eps[1].APIKey != "tb_replaced_9999" {
			t.Fatalf("unexpected updated providers: %+v", eps)
		}
		if cfg.AllowUncached || !cfg.P2PFallback || cfg.Seed != security.SeedYes {
			t.Fatalf("unexpected updated options: %+v", cfg)
		}

		// Drop RD by unchecking keep_existing_realdebrid, keep TB via legacy keep_existing_key.
		rec = postForm(r, "/api/configure/generate", url.Values{
			"provider_order":       {debrid.ProviderRealDebrid, debrid.ProviderTorBox},
			"keep_existing_torbox": {"on"},
			"existing_token":       {origToken},
			"addon_password":       {"pw"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("drop status = %d, want 200", rec.Code)
		}
		cfg2, err := codec.Decode(extractToken(t, rec.Body.String()))
		if err != nil {
			t.Fatalf("Decode2: %v", err)
		}
		if len(cfg2.EffectiveProviders()) != 1 || cfg2.EffectiveProviders()[0].Provider != debrid.ProviderTorBox {
			t.Fatalf("expected only TorBox retained, got %+v", cfg2.EffectiveProviders())
		}

		// Tampered existing token -> 403
		rec = postForm(r, "/api/configure/generate", url.Values{
			"keep_existing_key": {"on"},
			"existing_token":    {"v2e.tampered.sig"},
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
		{path: "/ui/app.js", wantMIME: "javascript"},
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
			if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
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

	badge := svc.Verify(context.Background(), debrid.ProviderTorBox, "tb_<script>alert(1)</script>")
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

func TestSecurityHeadersZeroInlineScriptAndOnboardingUI(t *testing.T) {
	const wantCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: https:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

	h, codec := newTestHandler(t, newTestSecret(t), "", &fakeDebrid{}, nil)
	r := newTestRouter(t, h)

	checkHeaders := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Fatalf("Content-Security-Policy = %q, want %q", got, wantCSP)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Fatalf("X-Frame-Options = %q, want DENY", got)
		}
	}

	t.Run("GET /configure strict CSP, zero inline JS/CSS, FAQ, P2P notice", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/configure", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		checkHeaders(t, rec)

		body := rec.Body.String()
		if strings.Contains(body, "<script>") {
			t.Fatalf("found inline <script> tag in /configure HTML")
		}
		if strings.Contains(body, "style=") {
			t.Fatalf("found inline style= attribute in /configure HTML")
		}
		for _, want := range []string{
			`<script src="/ui/htmx.min.js" defer></script>`,
			`<script src="/ui/app.js" defer></script>`,
			`"allowEval":false`,
			`"includeIndicatorStyles":false`,
			`id="p2p-privacy-notice"`,
			`P2P Privacy Notice`,
			`Frequently Asked Questions`,
			`Which catalog edit should I choose?`,
			`Do I need a debrid account?`,
			`How do Extended Cuts work?`,
			`Is my API key safe?`,
			`Does P2P work on iOS?`,
			`What do the status videos mean?`,
			`Does the catalog update automatically?`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("/configure body missing %q", want)
			}
		}
		if strings.Contains(body, `class="p2p-notice is-hidden"`) {
			t.Fatalf("expected P2P notice visible by default when P2PFallback is enabled")
		}
	})

	t.Run("GET /c/{token}/configure hides P2P notice when providers set and P2PFallback false", func(t *testing.T) {
		tok, err := codec.Encode(security.UserConfig{
			Version: 2,
			Providers: []security.ProviderConfig{
				{Provider: debrid.ProviderTorBox, APIKey: "tb_hide_p2p_1234"},
			},
			P2PFallback: false,
			Seed:        security.SeedAuto,
		})
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/c/"+tok+"/configure", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		checkHeaders(t, rec)

		body := rec.Body.String()
		if strings.Contains(body, "<script>") {
			t.Fatalf("found inline <script> tag in edit configure HTML")
		}
		if !strings.Contains(body, `class="p2p-notice is-hidden"`) {
			t.Fatalf("expected P2P notice to have is-hidden class when providers exist and P2PFallback is false")
		}
	})

	t.Run("POST /api/configure/generate includes StremioWebURL and security headers", func(t *testing.T) {
		rec := postForm(r, "/api/configure/generate", url.Values{})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		checkHeaders(t, rec)

		body := rec.Body.String()
		token := extractToken(t, body)
		manifestURL := "https://onepace.example.com/c/" + token + "/manifest.json"
		wantWebHref := "https://web.stremio.com/#/addons?addon=" + url.QueryEscape(manifestURL)
		if !strings.Contains(body, wantWebHref) {
			t.Fatalf("install card missing StremioWebURL %q in body: %s", wantWebHref, body)
		}
		if !strings.Contains(body, `target="_blank" rel="noopener noreferrer"`) {
			t.Fatalf("install card missing rel=noopener noreferrer on Stremio Web link: %s", body)
		}
	})
}

func TestVerifySavedKeyInEditMode(t *testing.T) {
	const rawTB = "tb_saved_secret_9876"
	const rawRD = "rd_saved_secret_4321"

	tb := &fakeDebrid{name: debrid.ProviderTorBox, code: "TB"}
	rd := &fakeDebrid{name: debrid.ProviderRealDebrid, code: "RD"}
	reg := debrid.NewRegistry(tb, rd)
	h, codec := newTestHandlerWithRegistry(t, newTestSecret(t), "pw", reg, nil)
	r := newTestRouter(t, h)

	token, err := codec.Encode(security.UserConfig{
		Version: 2,
		Providers: []security.ProviderConfig{
			{Provider: debrid.ProviderTorBox, APIKey: rawTB},
			{Provider: debrid.ProviderRealDebrid, APIKey: rawRD},
		},
		Seed: security.SeedAuto,
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	t.Run("verifies saved provider key via keep_existing_<provider> without leaking key", func(t *testing.T) {
		rec := postForm(r, "/api/configure/verify", url.Values{
			"provider":                 {debrid.ProviderRealDebrid},
			"key_realdebrid":           {""},
			"keep_existing_realdebrid": {"on"},
			"existing_token":           {token},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if rd.lastKey != rawRD {
			t.Fatalf("provider received key %q, want %q", rd.lastKey, rawRD)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Real-Debrid API key verified!") {
			t.Fatalf("unexpected verify response: %s", body)
		}
		if strings.Contains(body, rawRD) || strings.Contains(body, rawTB) {
			t.Fatalf("raw key leaked in verify response: %s", body)
		}
	})

	t.Run("verifies saved torbox key via legacy keep_existing_key", func(t *testing.T) {
		rec := postForm(r, "/api/configure/verify", url.Values{
			"provider":          {debrid.ProviderTorBox},
			"torbox_key":        {""},
			"keep_existing_key": {"on"},
			"existing_token":    {token},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if tb.lastKey != rawTB {
			t.Fatalf("torbox received key %q, want %q", tb.lastKey, rawTB)
		}
		if strings.Contains(rec.Body.String(), rawTB) {
			t.Fatalf("raw key leaked in verify response")
		}
	})

	t.Run("unchecked keep_existing does not verify saved key", func(t *testing.T) {
		rd.lastKey = ""
		rec := postForm(r, "/api/configure/verify", url.Values{
			"provider":       {debrid.ProviderRealDebrid},
			"key_realdebrid": {""},
			"existing_token": {token},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rd.lastKey != "" {
			t.Fatalf("expected provider not to be called when keep_existing is unchecked, got %q", rd.lastKey)
		}
		if !strings.Contains(rec.Body.String(), "Enter a Real-Debrid API key first.") {
			t.Fatalf("unexpected response: %s", rec.Body.String())
		}
	})

	t.Run("tampered existing_token returns 403", func(t *testing.T) {
		rec := postForm(r, "/api/configure/verify", url.Values{
			"provider":                 {debrid.ProviderRealDebrid},
			"keep_existing_realdebrid": {"on"},
			"existing_token":           {"v2e.tampered.sig"},
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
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
