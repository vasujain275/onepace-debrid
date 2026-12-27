package configure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/configure/templates"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

// Service implements debrid key verification and stateless install-link generation.
type Service struct {
	Debrid  *debrid.Registry
	Codec   *security.ConfigCodec
	Version string
}

// Verify checks a user-supplied API key against the requested debrid provider in the registry.
func (s *Service) Verify(ctx context.Context, providerID, apiKey string) templates.VerifyBadgeData {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	if pid == "" {
		pid = debrid.ProviderTorBox
	}
	meta, metaOK := debrid.ProviderMetaFor(pid)
	displayName := pid
	if metaOK {
		displayName = meta.DisplayName
	}

	key := strings.TrimSpace(apiKey)
	if key == "" {
		if !metaOK {
			return templates.VerifyBadgeData{
				OK:      false,
				Message: "Unsupported debrid provider.",
			}
		}
		return templates.VerifyBadgeData{
			OK:      false,
			Message: fmt.Sprintf("Enter a %s API key first.", displayName),
		}
	}
	if s.Debrid == nil {
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Verification service is unavailable.",
		}
	}

	prov, ok := s.Debrid.Get(pid)
	if !ok {
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Unsupported debrid provider.",
		}
	}

	err := prov.VerifyKey(ctx, key)
	if err == nil {
		return templates.VerifyBadgeData{
			OK:      true,
			Message: fmt.Sprintf("%s API key verified!", displayName),
		}
	}

	switch {
	case errors.Is(err, debrid.ErrUnauthorized):
		return templates.VerifyBadgeData{
			OK:      false,
			Message: fmt.Sprintf("Invalid %s API key. Please check your key and try again.", displayName),
		}
	case errors.Is(err, debrid.ErrRateLimited):
		return templates.VerifyBadgeData{
			OK:      false,
			Message: fmt.Sprintf("%s rate limit reached. Please wait a moment and try again.", displayName),
		}
	case errors.Is(err, debrid.ErrQuotaExceeded):
		return templates.VerifyBadgeData{
			OK:      false,
			Message: fmt.Sprintf("%s account quota exceeded.", displayName),
		}
	default:
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Could not verify key: " + debrid.ScrubSecret(err.Error(), key),
		}
	}
}

// Generate validates request options and encodes a stateless /c/{token} install card.
// The returned int is the HTTP status code to send when err != nil (or 200 on success).
func (s *Service) Generate(req GenerateRequest, baseURL string) (templates.InstallCardData, int, error) {
	if s.Codec == nil {
		return templates.InstallCardData{}, http.StatusInternalServerError, errors.New("Configuration service is unavailable.")
	}

	if s.Codec.PasswordRequired() && !s.Codec.VerifyPassword(req.AddonPassword) {
		return templates.InstallCardData{}, http.StatusUnauthorized, errors.New("Invalid or missing addon password.")
	}

	inputs := req.Providers
	if len(inputs) == 0 && (strings.TrimSpace(req.TorBoxKey) != "" || req.KeepExistingKey) {
		inputs = []ProviderInput{{
			Provider:     debrid.ProviderTorBox,
			APIKey:       req.TorBoxKey,
			KeepExisting: req.KeepExistingKey,
		}}
	}

	var (
		existingCfg *security.UserConfig
		resolved    []security.ProviderConfig
	)

	needExisting := false
	for _, in := range inputs {
		if strings.TrimSpace(in.APIKey) == "" && in.KeepExisting {
			needExisting = true
			break
		}
	}
	if needExisting && strings.TrimSpace(req.ExistingToken) != "" {
		decoded, err := s.Codec.Decode(strings.TrimSpace(req.ExistingToken))
		if err != nil {
			return templates.InstallCardData{}, http.StatusForbidden, errors.New("Existing configuration link is invalid or unauthorized.")
		}
		existingCfg = &decoded
	}

	for _, in := range inputs {
		pid := strings.ToLower(strings.TrimSpace(in.Provider))
		if pid == "" {
			continue
		}
		key := strings.TrimSpace(in.APIKey)
		if key == "" && in.KeepExisting && existingCfg != nil {
			if saved, ok := existingCfg.ProviderKey(pid); ok {
				key = saved
			}
		}
		if key == "" {
			continue
		}
		resolved = append(resolved, security.ProviderConfig{
			Provider: pid,
			APIKey:   key,
		})
	}

	seed := req.Seed
	if seed == 0 {
		seed = security.SeedAuto
	}

	cfg := security.UserConfig{
		Version:        2,
		Providers:      resolved,
		AllowUncached:  req.AllowUncached,
		P2PFallback:    req.P2PFallback,
		Seed:           seed,
		PixeldrainMode: strings.TrimSpace(req.PixeldrainMode),
	}
	if err := cfg.Validate(); err != nil {
		return templates.InstallCardData{}, http.StatusBadRequest, errors.New("Invalid configuration options. Please check your provider keys and settings.")
	}

	token, err := s.Codec.Encode(cfg)
	if err != nil {
		if errors.Is(err, security.ErrInvalidConfig) {
			return templates.InstallCardData{}, http.StatusBadRequest, errors.New("Invalid configuration options. Please check your provider keys and settings.")
		}
		return templates.InstallCardData{}, http.StatusInternalServerError, errors.New("Failed to generate configuration link.")
	}

	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	manifestURL := base + "/c/" + token + "/manifest.json"

	return templates.InstallCardData{
		StremioURL:    toStremioURL(manifestURL),
		StremioWebURL: "https://web.stremio.com/#/addons?addon=" + url.QueryEscape(manifestURL),
		ManifestURL:   manifestURL,
		EditURL:       "/c/" + token + "/configure",
		Encrypted:     s.Codec.Encrypted(),
		PasswordUsed:  s.Codec.PasswordRequired(),
		ModeLabel:     modeLabel(cfg),
	}, http.StatusOK, nil
}

func modeLabel(cfg security.UserConfig) string {
	providers := cfg.EffectiveProviders()
	if len(providers) == 0 {
		return "Keyless P2P"
	}

	names := make([]string, 0, len(providers))
	for _, p := range providers {
		if meta, ok := debrid.ProviderMetaFor(p.Provider); ok {
			names = append(names, meta.DisplayName)
		} else {
			names = append(names, p.Provider)
		}
	}
	label := strings.Join(names, " → ")
	if cfg.P2PFallback {
		return label + " + P2P"
	}
	if len(providers) == 1 {
		return label + " Only"
	}
	return label
}

func toStremioURL(manifestURL string) string {
	lower := strings.ToLower(manifestURL)
	switch {
	case strings.HasPrefix(lower, "https://"):
		return "stremio://" + manifestURL[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		return "stremio://" + manifestURL[len("http://"):]
	default:
		return manifestURL
	}
}
