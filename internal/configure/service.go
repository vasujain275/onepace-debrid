package configure

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/configure/templates"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

// Service implements TorBox key verification and stateless install-link generation.
type Service struct {
	Debrid  debrid.Provider
	Codec   *security.ConfigCodec
	Version string
}

// Verify checks a user-supplied TorBox API key against the configured debrid provider.
func (s *Service) Verify(ctx context.Context, apiKey string) templates.VerifyBadgeData {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Enter a TorBox API key first.",
		}
	}
	if s.Debrid == nil {
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Verification service is unavailable.",
		}
	}

	err := s.Debrid.VerifyKey(ctx, key)
	if err == nil {
		return templates.VerifyBadgeData{
			OK:      true,
			Message: "TorBox API key verified!",
		}
	}

	switch {
	case errors.Is(err, debrid.ErrUnauthorized):
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Invalid TorBox API key. Please check your key and try again.",
		}
	case errors.Is(err, debrid.ErrRateLimited):
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "TorBox rate limit reached. Please wait a moment and try again.",
		}
	default:
		return templates.VerifyBadgeData{
			OK:      false,
			Message: "Could not verify key: " + scrubSecret(err.Error(), key),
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

	torBoxKey := strings.TrimSpace(req.TorBoxKey)
	if torBoxKey == "" && req.KeepExistingKey && strings.TrimSpace(req.ExistingToken) != "" {
		existing, err := s.Codec.Decode(strings.TrimSpace(req.ExistingToken))
		if err != nil {
			return templates.InstallCardData{}, http.StatusForbidden, errors.New("Existing configuration link is invalid or unauthorized.")
		}
		torBoxKey = existing.TorBoxKey
	}

	seed := req.Seed
	if seed == 0 {
		seed = security.SeedAuto
	}

	cfg := security.UserConfig{
		Version:       1,
		TorBoxKey:     torBoxKey,
		AllowUncached: req.AllowUncached,
		P2PFallback:   req.P2PFallback,
		Seed:          seed,
	}
	if err := cfg.Validate(); err != nil {
		return templates.InstallCardData{}, http.StatusBadRequest, errors.New("Invalid configuration options. Please check your TorBox key and settings.")
	}

	token, err := s.Codec.Encode(cfg)
	if err != nil {
		if errors.Is(err, security.ErrInvalidConfig) {
			return templates.InstallCardData{}, http.StatusBadRequest, errors.New("Invalid configuration options. Please check your TorBox key and settings.")
		}
		return templates.InstallCardData{}, http.StatusInternalServerError, errors.New("Failed to generate configuration link.")
	}

	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	manifestURL := base + "/c/" + token + "/manifest.json"

	return templates.InstallCardData{
		StremioURL:   toStremioURL(manifestURL),
		ManifestURL:  manifestURL,
		EditURL:      "/c/" + token + "/configure",
		Encrypted:    s.Codec.Encrypted(),
		PasswordUsed: s.Codec.PasswordRequired(),
		ModeLabel:    modeLabel(cfg),
	}, http.StatusOK, nil
}

func modeLabel(cfg security.UserConfig) string {
	if cfg.TorBoxKey == "" {
		return "Keyless P2P"
	}
	if cfg.P2PFallback {
		return "TorBox + P2P Fallback"
	}
	return "TorBox Only"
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

func scrubSecret(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
		if esc := url.QueryEscape(secret); esc != secret {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
		if esc := url.PathEscape(secret); esc != secret {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
	}
	return logging.RedactAuth(s)
}
