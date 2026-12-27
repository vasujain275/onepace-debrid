package configure

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"github.com/vasujain275/onepace-debrid/internal/configure/templates"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/middleware"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

const maxConfigureBodyBytes = 16 * 1024 // 16 KiB cap for configure form posts

// Handler serves the One Pace configure UI, embedded assets, and HTMX API fragments.
type Handler struct {
	Service    *Service
	PublicURL  string
	TrustProxy bool
	Limiter    *middleware.RateLimiter
}

// Mount registers root redirect, embedded UI assets, configure pages, and API routes on r.
func (h *Handler) Mount(r chi.Router) {
	r.Get("/", h.handleRoot)

	r.Group(func(r chi.Router) {
		r.Use(middleware.SecurityHeaders)
		r.Get("/ui/*", h.handleUI)
	})

	r.Group(func(r chi.Router) {
		r.Use(middleware.NoStoreNoReferrer)
		r.Use(middleware.SecurityHeaders)
		r.Get("/configure", h.handleConfigurePage)
		r.Get("/c/{token}/configure", h.handleEditConfigurePage)

		r.Group(func(r chi.Router) {
			if h.Limiter != nil {
				r.Use(h.Limiter.Middleware)
			}
			r.Post("/api/configure/verify", h.handleVerify)
			r.Post("/api/configure/generate", h.handleGenerate)
		})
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

func (h *Handler) handleRoot(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/configure", http.StatusFound)
}

func (h *Handler) handleUI(w http.ResponseWriter, r *http.Request) {
	rel := chi.URLParam(r, "*")
	if rel == "" || strings.HasSuffix(rel, "/") || strings.Contains(rel, "\\") {
		http.NotFound(w, r)
		return
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			http.NotFound(w, r)
			return
		}
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if !fs.ValidPath(cleaned) {
		http.NotFound(w, r)
		return
	}

	sub, err := fs.Sub(StaticFS, "static")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := sub.Open(cleaned)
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

	if ct := mime.TypeByExtension(path.Ext(cleaned)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, info.Name(), info.ModTime(), rs)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		http.Error(w, "failed to read asset", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Handler) handleConfigurePage(w http.ResponseWriter, r *http.Request) {
	def := security.DefaultUserConfig()
	data := h.basePageData(r)
	data.AllowUncached = def.AllowUncached
	data.P2PFallback = def.P2PFallback
	data.Seed = def.Seed
	data.PixeldrainMode = def.EffectivePixeldrainMode()
	data.AvailableProviders = debrid.SupportedProviders()
	if tbMeta, ok := debrid.ProviderMetaFor(debrid.ProviderTorBox); ok {
		data.Providers = []templates.ProviderCardData{
			providerCardFromMeta(tbMeta, false, ""),
		}
	}
	renderComponent(w, r, http.StatusOK, templates.ConfigurePage(data))
}

func (h *Handler) handleEditConfigurePage(w http.ResponseWriter, r *http.Request) {
	def := security.DefaultUserConfig()
	data := h.basePageData(r)
	data.AllowUncached = def.AllowUncached
	data.P2PFallback = def.P2PFallback
	data.Seed = def.Seed
	data.PixeldrainMode = def.EffectivePixeldrainMode()
	data.AvailableProviders = debrid.SupportedProviders()

	if h.Service == nil || h.Service.Codec == nil {
		data.ErrorMessage = "Configuration service is unavailable."
		renderComponent(w, r, http.StatusInternalServerError, templates.ConfigurePage(data))
		return
	}

	token := chi.URLParam(r, "token")
	editable, err := h.Service.Codec.DecodeForEdit(token)
	if err != nil {
		data.ErrorMessage = "This configuration link is invalid or cannot be decrypted."
		renderComponent(w, r, http.StatusForbidden, templates.ConfigurePage(data))
		return
	}

	data.IsEditMode = true
	data.ExistingToken = token
	data.HasExistingKey = editable.HasTorBoxKey
	data.MaskedKey = editable.MaskedKey
	data.AllowUncached = editable.AllowUncached
	data.P2PFallback = editable.P2PFallback
	data.Seed = editable.Seed
	data.PixeldrainMode = editable.PixeldrainMode

	cards := make([]templates.ProviderCardData, 0, len(editable.MaskedProviders))
	for _, mp := range editable.MaskedProviders {
		if meta, ok := debrid.ProviderMetaFor(mp.Provider); ok {
			cards = append(cards, providerCardFromMeta(meta, true, mp.MaskedKey))
		} else {
			cards = append(cards, templates.ProviderCardData{
				ID:          mp.Provider,
				DisplayName: mp.DisplayName,
				HasSavedKey: true,
				MaskedKey:   mp.MaskedKey,
			})
		}
	}
	data.Providers = cards

	renderComponent(w, r, http.StatusOK, templates.ConfigurePage(data))
}

func (h *Handler) handleVerify(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigureBodyBytes)
	if err := r.ParseForm(); err != nil {
		status := http.StatusBadRequest
		msg := "Invalid form submission."
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
			msg = "Request body is too large."
		}
		renderComponent(w, r, status, templates.VerifyBadge(templates.VerifyBadgeData{
			OK:      false,
			Message: msg,
		}))
		return
	}

	if h.Service == nil {
		renderComponent(w, r, http.StatusInternalServerError, templates.VerifyBadge(templates.VerifyBadgeData{
			OK:      false,
			Message: "Verification service is unavailable.",
		}))
		return
	}

	providerID := strings.ToLower(strings.TrimSpace(r.FormValue("provider")))
	apiKey := r.FormValue("api_key")
	if providerID != "" && strings.TrimSpace(apiKey) == "" {
		apiKey = r.FormValue("key_" + providerID)
	}
	if providerID == "" {
		providerID = debrid.ProviderTorBox
		if strings.TrimSpace(apiKey) == "" {
			if k := r.FormValue("key_torbox"); strings.TrimSpace(k) != "" {
				apiKey = k
			} else {
				apiKey = r.FormValue("torbox_key")
			}
		}
	}

	if strings.TrimSpace(apiKey) == "" {
		existingToken := strings.TrimSpace(r.FormValue("existing_token"))
		keep := parseBool(r.FormValue("keep_existing_" + providerID))
		if !keep && providerID == debrid.ProviderTorBox {
			keep = parseBool(r.FormValue("keep_existing_key"))
		}
		if existingToken != "" && keep {
			if h.Service.Codec == nil {
				renderComponent(w, r, http.StatusInternalServerError, templates.VerifyBadge(templates.VerifyBadgeData{
					OK:      false,
					Message: "Verification service is unavailable.",
				}))
				return
			}
			cfg, err := h.Service.Codec.Decode(existingToken)
			if err != nil {
				renderComponent(w, r, http.StatusForbidden, templates.VerifyBadge(templates.VerifyBadgeData{
					OK:      false,
					Message: "Existing configuration link is invalid or unauthorized.",
				}))
				return
			}
			if saved, ok := cfg.ProviderKey(providerID); ok {
				apiKey = saved
			}
		}
	}

	badge := h.Service.Verify(r.Context(), providerID, apiKey)
	renderComponent(w, r, http.StatusOK, templates.VerifyBadge(badge))
}

func (h *Handler) handleGenerate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigureBodyBytes)
	if err := r.ParseForm(); err != nil {
		status := http.StatusBadRequest
		msg := "Invalid form submission."
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
			msg = "Request body is too large."
		}
		renderComponent(w, r, status, templates.ErrorBanner(templates.ErrorBannerData{
			Message: msg,
		}))
		return
	}

	if h.Service == nil {
		renderComponent(w, r, http.StatusInternalServerError, templates.ErrorBanner(templates.ErrorBannerData{
			Message: "Configuration service is unavailable.",
		}))
		return
	}

	var providers []ProviderInput
	if order := r.Form["provider_order"]; len(order) > 0 {
		for _, rawID := range order {
			pid := strings.ToLower(strings.TrimSpace(rawID))
			if pid == "" {
				continue
			}
			key := r.FormValue("key_" + pid)
			if strings.TrimSpace(key) == "" && pid == debrid.ProviderTorBox {
				key = r.FormValue("torbox_key")
			}
			keep := parseBool(r.FormValue("keep_existing_" + pid))
			if !keep && pid == debrid.ProviderTorBox {
				keep = parseBool(r.FormValue("keep_existing_key"))
			}
			providers = append(providers, ProviderInput{
				Provider:     pid,
				APIKey:       key,
				KeepExisting: keep,
			})
		}
	}

	req := GenerateRequest{
		Providers:       providers,
		TorBoxKey:       r.FormValue("torbox_key"),
		KeepExistingKey: parseBool(r.FormValue("keep_existing_key")),
		ExistingToken:   r.FormValue("existing_token"),
		AllowUncached:   parseBool(r.FormValue("allow_uncached")),
		P2PFallback:     parseBool(r.FormValue("p2p_fallback")),
		Seed:            parseSeed(r.FormValue("seed")),
		PixeldrainMode:  parsePixeldrainMode(r.FormValue("pixeldrain_mode")),
		AddonPassword:   r.FormValue("addon_password"),
	}

	card, status, err := h.Service.Generate(req, h.BaseURL(r))
	if err != nil {
		renderComponent(w, r, status, templates.ErrorBanner(templates.ErrorBannerData{
			Message: err.Error(),
		}))
		return
	}

	renderComponent(w, r, http.StatusOK, templates.InstallCard(card))
}

func (h *Handler) basePageData(r *http.Request) templates.ConfigurePageData {
	data := templates.ConfigurePageData{
		BaseURL: h.BaseURL(r),
	}
	if h.Service != nil {
		data.Version = h.Service.Version
		if h.Service.Codec != nil {
			data.Encrypted = h.Service.Codec.Encrypted()
			data.PasswordRequired = h.Service.Codec.PasswordRequired()
		}
	}
	return data
}

func providerCardFromMeta(meta debrid.ProviderMeta, hasSaved bool, masked string) templates.ProviderCardData {
	return templates.ProviderCardData{
		ID:           meta.ID,
		Code:         meta.Code,
		DisplayName:  meta.DisplayName,
		SupportsSeed: meta.SupportsSeed,
		APIKeyURL:    meta.APIKeyURL,
		HasSavedKey:  hasSaved,
		MaskedKey:    masked,
	}
}

func renderComponent(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		http.Error(w, "failed to render response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "true", "1":
		return true
	default:
		return false
	}
}

func parseSeed(v string) security.SeedMode {
	switch strings.TrimSpace(v) {
	case "1":
		return security.SeedAuto
	case "2":
		return security.SeedYes
	case "3":
		return security.SeedNo
	default:
		return security.SeedAuto
	}
}

func parsePixeldrainMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case security.PixeldrainFallback:
		return security.PixeldrainFallback
	case security.PixeldrainOff:
		return security.PixeldrainOff
	default:
		return security.PixeldrainAlways
	}
}

func firstCSV(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}
