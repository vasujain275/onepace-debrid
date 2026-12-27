package addon

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/vasujain275/onepace-debrid/internal/assets"
	"github.com/vasujain275/onepace-debrid/internal/catalog"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/middleware"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

type ctxKey int

const (
	ctxKeyConfig ctxKey = iota
	ctxKeyToken
)

// Handler exposes the Stremio addon HTTP endpoints over a chi.Router.
type Handler struct {
	Service          *Service
	PublicURL        string
	TrustProxy       bool
	AdminReloadToken string
	DataDir          string
	PlayLimiter      *middleware.RateLimiter
	ReloadFunc       func(ctx context.Context) error
}

// Mount registers health, manifest, static asset, admin reload, tokenized /c/{token},
// and unprefixed keyless routes on r.
func (h *Handler) Mount(r chi.Router) {
	r.Get("/healthz", h.handleHealth)
	r.Get("/manifest.json", h.handleKeylessManifest)
	r.Get("/static/*", h.handleStatic)
	r.Get("/assets/caching.mp4", h.handleCachingAsset)
	r.Post("/admin/reload", h.handleAdminReload)

	r.Route("/c/{token}", func(r chi.Router) {
		r.Use(h.tokenAuthMiddleware)
		r.Get("/manifest.json", h.handleManifest)
		r.Get("/catalog/series/seriesCatalog.json", h.handleCatalog)
		r.Get("/catalog/series/seriesCatalog/{extra}", h.handleCatalogExtra)
		r.Get("/meta/series/{id}", h.handleMeta)
		r.Get("/stream/series/{id}", h.handleStream)

		r.Group(func(r chi.Router) {
			r.Use(middleware.NoStoreNoReferrer)
			if h.PlayLimiter != nil {
				r.Use(h.PlayLimiter.Middleware)
			}
			r.Get("/play/{episodeID}", h.handlePlay)
		})
	})

	r.Group(func(r chi.Router) {
		r.Use(h.keylessAuthMiddleware)
		r.Get("/catalog/series/seriesCatalog.json", h.handleCatalog)
		r.Get("/catalog/series/seriesCatalog/{extra}", h.handleCatalogExtra)
		r.Get("/meta/series/{id}", h.handleMeta)
		r.Get("/stream/series/{id}", h.handleStream)
	})
}

// BaseURL returns the configured PUBLIC_URL or derives scheme://host from the request.
func (h *Handler) BaseURL(r *http.Request) string {
	if pub := strings.TrimRight(strings.TrimSpace(h.PublicURL), "/"); pub != "" {
		return pub
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host

	if h.TrustProxy {
		if xfp := firstCSV(r.Header.Get("X-Forwarded-Proto")); xfp != "" {
			lower := strings.ToLower(xfp)
			if lower == "http" || lower == "https" {
				scheme = lower
			}
		}
		if xfh := firstCSV(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			host = xfh
		}
	}

	return scheme + "://" + host
}

func (h *Handler) tokenAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := chi.URLParam(r, "token")
		if h.Service.Codec == nil {
			writeError(w, http.StatusForbidden, "invalid or unauthorized token")
			return
		}
		cfg, err := h.Service.Codec.Decode(token)
		if err != nil {
			writeError(w, http.StatusForbidden, "invalid or unauthorized token")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyConfig, cfg)
		ctx = context.WithValue(ctx, ctxKeyToken, token)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *Handler) keylessAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Service.Codec != nil && h.Service.Codec.PasswordRequired() {
			writeError(w, http.StatusForbidden, "configuration required")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyConfig, security.DefaultUserConfig())
		ctx = context.WithValue(ctx, ctxKeyToken, "")
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	episodes, loadedAt := h.Service.Store.Stats()
	loadedAtStr := ""
	if !loadedAt.IsZero() {
		loadedAtStr = loadedAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"episodes": episodes,
		"loadedAt": loadedAtStr,
	})
}

func (h *Handler) handleKeylessManifest(w http.ResponseWriter, _ *http.Request) {
	pwReq := h.Service.Codec != nil && h.Service.Codec.PasswordRequired()
	writeJSON(w, http.StatusOK, h.Service.Manifest(nil, pwReq))
}

func (h *Handler) handleManifest(w http.ResponseWriter, r *http.Request) {
	cfg, _ := r.Context().Value(ctxKeyConfig).(security.UserConfig)
	pwReq := h.Service.Codec != nil && h.Service.Codec.PasswordRequired()
	writeJSON(w, http.StatusOK, h.Service.Manifest(&cfg, pwReq))
}

func (h *Handler) handleCatalog(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.Service.Catalog(""))
}

func (h *Handler) handleCatalogExtra(w http.ResponseWriter, r *http.Request) {
	extra := strings.TrimSuffix(chi.URLParam(r, "extra"), ".json")
	var search, genre string
	if vals, err := url.ParseQuery(extra); err == nil {
		search = vals.Get("search")
		genre = vals.Get("genre")
	}
	writeJSON(w, http.StatusOK, h.Service.CatalogFiltered(search, genre))
}

func (h *Handler) handleMeta(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(chi.URLParam(r, "id"), ".json")
	if !catalog.IsValidSeriesID(id) {
		writeError(w, http.StatusNotFound, "series not found")
		return
	}
	meta, ok := h.Service.MetaByID(id)
	if !ok {
		writeError(w, http.StatusNotFound, "series not found")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (h *Handler) handleStream(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(chi.URLParam(r, "id"), ".json")
	cfg, _ := r.Context().Value(ctxKeyConfig).(security.UserConfig)
	token, _ := r.Context().Value(ctxKeyToken).(string)

	resp, err := h.Service.Streams(r.Context(), id, cfg, h.BaseURL(r), token)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve streams")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handlePlay(w http.ResponseWriter, r *http.Request) {
	episodeID := chi.URLParam(r, "episodeID")
	variant := r.URL.Query().Get("variant")
	providerID := r.URL.Query().Get("provider")
	cfg, _ := r.Context().Value(ctxKeyConfig).(security.UserConfig)
	userIP := middleware.ClientIP(r, h.TrustProxy)

	dlURL, err := h.Service.ResolvePlay(r.Context(), episodeID, variant, providerID, cfg, userIP)
	if err != nil {
		switch {
		case errors.Is(err, debrid.ErrNotReady):
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/assets/caching.mp4", http.StatusFound)
		case errors.Is(err, ErrKeyRequired):
			writeError(w, http.StatusBadRequest, "debrid api key required")
		case errors.Is(err, debrid.ErrUnsupportedProvider):
			writeError(w, http.StatusBadRequest, "unsupported debrid provider")
		case errors.Is(err, ErrNotFound), errors.Is(err, debrid.ErrNotCached), errors.Is(err, debrid.ErrFileNotFound):
			writeError(w, http.StatusNotFound, "stream not available")
		case errors.Is(err, debrid.ErrUnauthorized):
			writeError(w, http.StatusUnauthorized, "debrid authentication failed")
		case errors.Is(err, debrid.ErrRateLimited), errors.Is(err, debrid.ErrQuotaExceeded):
			writeError(w, http.StatusTooManyRequests, "debrid rate limit or quota exceeded")
		default:
			h.Service.logger().Error("play resolution failed", "episode", episodeID, "variant", variant, "provider", providerID, "error", scrubConfigSecrets(err.Error(), cfg))
			writeError(w, http.StatusBadGateway, "upstream debrid error")
		}
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Location", dlURL)
	w.WriteHeader(http.StatusFound)
}

func (h *Handler) handleStatic(w http.ResponseWriter, r *http.Request) {
	staticRoot := filepath.Join(h.DataDir, "static")
	rel := chi.URLParam(r, "*")
	if rel == "" || strings.HasSuffix(rel, "/") {
		http.NotFound(w, r)
		return
	}

	cleaned := filepath.Clean("/" + rel)
	fullPath := filepath.Join(staticRoot, cleaned)
	absRoot, err := filepath.Abs(staticRoot)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	absFull, err := filepath.Abs(fullPath)
	if err != nil || !strings.HasPrefix(absFull, absRoot+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(absFull)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (h *Handler) handleCachingAsset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "caching.mp4", time.Time{}, bytes.NewReader(assets.CachingMP4))
}

func (h *Handler) handleAdminReload(w http.ResponseWriter, r *http.Request) {
	if h.AdminReloadToken == "" {
		http.NotFound(w, r)
		return
	}

	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(auth) < len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	provided := auth[len(prefix):]
	if subtle.ConstantTimeCompare([]byte(provided), []byte(h.AdminReloadToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var err error
	if h.ReloadFunc != nil {
		err = h.ReloadFunc(r.Context())
	} else {
		err = h.Service.Store.Load(h.DataDir)
	}
	if err != nil {
		h.Service.logger().Error("admin reload failed", "error", err.Error())
		writeError(w, http.StatusInternalServerError, "reload failed")
		return
	}

	episodes, loadedAt := h.Service.Store.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "reloaded",
		"episodes": episodes,
		"loadedAt": loadedAt.UTC().Format(time.RFC3339),
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func firstCSV(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}
