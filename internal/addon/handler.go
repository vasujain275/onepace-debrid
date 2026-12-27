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
	"strconv"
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
	r.Get("/assets/{name}", h.handleStatusAsset)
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
	var (
		loaded   bool
		episodes int
		loadedAt time.Time
	)
	if h.Service != nil && h.Service.Store != nil {
		loaded = h.Service.Store.Loaded()
		episodes, loadedAt = h.Service.Store.Stats()
	}
	loadedAtStr := ""
	if !loadedAt.IsZero() {
		loadedAtStr = loadedAt.UTC().Format(time.RFC3339)
	}
	if !loaded || episodes == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":   "unavailable",
			"episodes": episodes,
			"loadedAt": loadedAtStr,
		})
		return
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
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if errors.Is(err, ErrKeyRequired) {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "key_required",
				"message": "debrid api key required",
			})
			return
		}

		clip, statusCode, code, message := statusForPlayError(err)
		if statusCode >= http.StatusInternalServerError {
			h.Service.logger().Error("play resolution failed", "episode", episodeID, "variant", variant, "provider", providerID, "error", scrubConfigSecrets(err.Error(), cfg))
		} else if code != assets.StatusCaching {
			h.Service.logger().Warn("play resolution error", "episode", episodeID, "variant", variant, "provider", providerID, "code", code, "error", scrubConfigSecrets(err.Error(), cfg))
		}

		if wantsJSONError(r) {
			writeJSON(w, statusCode, map[string]string{
				"error":   code,
				"message": scrubConfigSecrets(message, cfg),
			})
			return
		}

		w.Header().Set("X-OnePace-Error", code)
		http.Redirect(w, r, "/assets/"+clip, http.StatusFound)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Location", dlURL)
	w.WriteHeader(http.StatusFound)
}

func statusForPlayError(err error) (clip string, statusCode int, code string, message string) {
	switch {
	case errors.Is(err, debrid.ErrNotReady):
		return "caching.mp4", http.StatusAccepted, assets.StatusCaching, "torrent is still caching"
	case errors.Is(err, debrid.ErrUnauthorized):
		return "auth_error.mp4", http.StatusUnauthorized, assets.StatusAuthError, "invalid or expired API key"
	case errors.Is(err, debrid.ErrQuotaExceeded):
		return "quota_exceeded.mp4", http.StatusPaymentRequired, assets.StatusQuotaExceeded, "debrid account quota exceeded"
	case errors.Is(err, debrid.ErrRateLimited):
		return "rate_limited.mp4", http.StatusTooManyRequests, assets.StatusRateLimited, "debrid provider rate limited"
	case errors.Is(err, debrid.ErrNotCached):
		return "uncached_disabled.mp4", http.StatusNotFound, assets.StatusUncachedDisabled, "stream is not cached and uncached downloads are disabled"
	case errors.Is(err, debrid.ErrFileNotFound), errors.Is(err, ErrNotFound):
		return "not_found.mp4", http.StatusNotFound, assets.StatusNotFound, "episode or file not found"
	default:
		return "provider_error.mp4", http.StatusBadGateway, assets.StatusProviderError, "debrid provider unavailable"
	}
}

func wantsJSONError(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("errors")), "http") {
		return true
	}
	accept := strings.TrimSpace(r.Header.Get("Accept"))
	if accept == "" {
		return false
	}

	var hasJSON bool
	var jsonQ, otherSpecificQ float64
	for _, part := range strings.Split(accept, ",") {
		mediaRange, params, _ := strings.Cut(part, ";")
		mediaType := strings.ToLower(strings.TrimSpace(mediaRange))
		if mediaType == "" {
			continue
		}
		q := 1.0
		invalidQ := false
		if params != "" {
			for _, param := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(param, "=")
				if !ok {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(k), "q") {
					parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
					if err != nil || !(parsed >= 0 && parsed <= 1) {
						invalidQ = true
						break
					}
					q = parsed
				}
			}
		}
		if invalidQ || q <= 0 {
			continue
		}
		switch mediaType {
		case "application/json":
			hasJSON = true
			if q > jsonQ {
				jsonQ = q
			}
		case "*/*":
			// Wildcard does not override explicit application/json preference.
		default:
			if q > otherSpecificQ {
				otherSpecificQ = q
			}
		}
	}
	return hasJSON && jsonQ > 0 && jsonQ >= otherSpecificQ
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

	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	realFull, err := filepath.EvalSymlinks(absFull)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	relReal, err := filepath.Rel(realRoot, realFull)
	if err != nil || relReal == "." || relReal == ".." || strings.HasPrefix(relReal, ".."+string(filepath.Separator)) || filepath.IsAbs(relReal) {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(realFull)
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

func (h *Handler) handleStatusAsset(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !strings.HasSuffix(name, ".mp4") {
		http.NotFound(w, r)
		return
	}
	data, ok := assets.StatusVideo(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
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
