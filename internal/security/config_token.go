package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/debrid"
)

const (
	configVersion      = 2
	v1ConfigVersion    = 1
	prefixV1Encrypted  = "v1e"
	prefixV1Plain      = "v1p"
	prefixEncrypted    = "v2e"
	prefixPlain        = "v2p"
	secretKeySize      = 32
	gcmNonceSize       = 12
	maxProviderKeySize = 256
	maxProviders       = 5
)

// SeedMode mirrors TorBox seeding options.
type SeedMode int

const (
	SeedAuto SeedMode = 1
	SeedYes  SeedMode = 2
	SeedNo   SeedMode = 3
)

// PixeldrainMode constants control when direct Pixeldrain streams are emitted.
const (
	PixeldrainAlways   = "always"
	PixeldrainFallback = "fallback"
	PixeldrainOff      = "off"
)

// ProviderConfig pairs a debrid provider ID with its API key in priority order.
type ProviderConfig struct {
	Provider string `json:"p"`
	APIKey   string `json:"k"`
}

// UserConfig is encoded inside stateless /c/{token}/... URLs.
type UserConfig struct {
	Version        int              `json:"v"`
	TorBoxKey      string           `json:"tb,omitempty"` // Legacy v1 field; migrated into Providers on Decode/Validate.
	Providers      []ProviderConfig `json:"ps,omitempty"`
	AllowUncached  bool             `json:"u"`
	P2PFallback    bool             `json:"p2p"`
	Seed           SeedMode         `json:"s"`
	PixeldrainMode string           `json:"pd,omitempty"`
}

// MaskedProvider exposes non-secret provider metadata and a masked API key preview.
type MaskedProvider struct {
	Provider    string
	DisplayName string
	MaskedKey   string
}

// EditableConfig exposes non-secret configuration fields for the configure UI.
type EditableConfig struct {
	Version         int
	HasTorBoxKey    bool
	MaskedKey       string
	MaskedProviders []MaskedProvider
	AllowUncached   bool
	P2PFallback     bool
	Seed            SeedMode
	PixeldrainMode  string
}

// DefaultUserConfig returns the default v2 user configuration.
func DefaultUserConfig() UserConfig {
	return UserConfig{
		Version:        configVersion,
		AllowUncached:  true,
		P2PFallback:    true,
		Seed:           SeedAuto,
		PixeldrainMode: PixeldrainAlways,
	}
}

// EffectiveProviders returns the ordered debrid providers configured by the user,
// falling back to legacy TorBoxKey if Providers is empty.
func (c UserConfig) EffectiveProviders() []ProviderConfig {
	if len(c.Providers) > 0 {
		return slices.Clone(c.Providers)
	}
	if tb := strings.TrimSpace(c.TorBoxKey); tb != "" {
		return []ProviderConfig{{
			Provider: debrid.ProviderTorBox,
			APIKey:   tb,
		}}
	}
	return nil
}

// EffectivePixeldrainMode returns the normalized Pixeldrain display mode, defaulting to "always".
func (c UserConfig) EffectivePixeldrainMode() string {
	switch strings.ToLower(strings.TrimSpace(c.PixeldrainMode)) {
	case PixeldrainFallback:
		return PixeldrainFallback
	case PixeldrainOff:
		return PixeldrainOff
	default:
		return PixeldrainAlways
	}
}

// ProviderKey returns the configured API key for providerID if present.
func (c UserConfig) ProviderKey(providerID string) (string, bool) {
	want := strings.ToLower(strings.TrimSpace(providerID))
	for _, p := range c.EffectiveProviders() {
		if strings.ToLower(strings.TrimSpace(p.Provider)) == want {
			return p.APIKey, true
		}
	}
	return "", false
}

// ParseSecret decodes a standard base64 32-byte CONFIG_SECRET value.
// Empty/whitespace-only input returns nil, nil (dev plaintext fallback).
func ParseSecret(b64 string) ([]byte, error) {
	trimmed := strings.TrimSpace(b64)
	if trimmed == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil || len(decoded) != secretKeySize {
		return nil, ErrInvalidSecret
	}
	return decoded, nil
}

// Validate normalizes, migrates v1 fields, and validates a UserConfig.
func (c *UserConfig) Validate() error {
	if c.Version != v1ConfigVersion && c.Version != configVersion {
		return fmt.Errorf("%w: unsupported version", ErrInvalidConfig)
	}

	c.TorBoxKey = strings.TrimSpace(c.TorBoxKey)
	if len(c.TorBoxKey) > maxProviderKeySize {
		return fmt.Errorf("%w: key exceeds maximum length", ErrInvalidConfig)
	}

	// Migrate legacy v1 TorBoxKey into Providers.
	if c.TorBoxKey != "" {
		hasTB := false
		for _, p := range c.Providers {
			if strings.ToLower(strings.TrimSpace(p.Provider)) == debrid.ProviderTorBox {
				hasTB = true
				break
			}
		}
		if hasTB {
			return fmt.Errorf("%w: duplicate provider", ErrInvalidConfig)
		}
		migrated := make([]ProviderConfig, 0, len(c.Providers)+1)
		migrated = append(migrated, ProviderConfig{
			Provider: debrid.ProviderTorBox,
			APIKey:   c.TorBoxKey,
		})
		migrated = append(migrated, c.Providers...)
		c.Providers = migrated
		c.TorBoxKey = ""
	}
	c.Version = configVersion

	if len(c.Providers) > maxProviders {
		return fmt.Errorf("%w: too many providers", ErrInvalidConfig)
	}

	if len(c.Providers) > 0 {
		seen := make(map[string]struct{}, len(c.Providers))
		normalized := make([]ProviderConfig, 0, len(c.Providers))
		for _, p := range c.Providers {
			id := strings.ToLower(strings.TrimSpace(p.Provider))
			if _, ok := debrid.ProviderMetaFor(id); !ok {
				return fmt.Errorf("%w: unsupported provider", ErrInvalidConfig)
			}
			if _, dup := seen[id]; dup {
				return fmt.Errorf("%w: duplicate provider", ErrInvalidConfig)
			}
			seen[id] = struct{}{}

			key := strings.TrimSpace(p.APIKey)
			if key == "" {
				return fmt.Errorf("%w: empty provider key", ErrInvalidConfig)
			}
			if len(key) > maxProviderKeySize {
				return fmt.Errorf("%w: key exceeds maximum length", ErrInvalidConfig)
			}
			normalized = append(normalized, ProviderConfig{
				Provider: id,
				APIKey:   key,
			})
		}
		c.Providers = normalized
	} else {
		c.Providers = nil
	}

	if c.Seed != SeedAuto && c.Seed != SeedYes && c.Seed != SeedNo {
		return fmt.Errorf("%w: invalid seed mode", ErrInvalidConfig)
	}

	pd := strings.ToLower(strings.TrimSpace(c.PixeldrainMode))
	switch pd {
	case "", PixeldrainAlways, PixeldrainFallback, PixeldrainOff:
		c.PixeldrainMode = pd
	default:
		return fmt.Errorf("%w: invalid pixeldrain mode", ErrInvalidConfig)
	}

	// Keyless installs default to P2P fallback so they stay usable.
	if len(c.Providers) == 0 {
		c.P2PFallback = true
	}
	return nil
}

// ConfigCodec encodes, encrypts, signs, and decodes stateless config tokens.
type ConfigCodec struct {
	aead          cipher.AEAD
	hmacKey       []byte
	addonPassword string
}

// NewConfigCodec constructs a ConfigCodec.
// secret must be empty (plaintext v2p mode) or exactly 32 bytes (AES-256-GCM v2e mode).
func NewConfigCodec(secret []byte, addonPassword string) (*ConfigCodec, error) {
	if len(secret) != 0 && len(secret) != secretKeySize {
		return nil, ErrInvalidSecret
	}

	codec := &ConfigCodec{
		addonPassword: addonPassword,
		hmacKey:       deriveHMACKey(addonPassword),
	}

	if len(secret) == secretKeySize {
		keyCopy := make([]byte, secretKeySize)
		copy(keyCopy, secret)
		block, err := aes.NewCipher(keyCopy)
		if err != nil {
			return nil, ErrInvalidSecret
		}
		aead, err := cipher.NewGCMWithNonceSize(block, gcmNonceSize)
		if err != nil {
			return nil, ErrInvalidSecret
		}
		codec.aead = aead
	}

	return codec, nil
}

// Encrypted reports whether AES-256-GCM token encryption is enabled.
func (c *ConfigCodec) Encrypted() bool {
	return c.aead != nil
}

// PasswordRequired reports whether ADDON_PASSWORD gating and HMAC signing are enabled.
func (c *ConfigCodec) PasswordRequired() bool {
	return len(c.hmacKey) > 0
}

// VerifyPassword checks candidate against the configured addon password in constant time.
// Always returns true when no addon password is configured.
func (c *ConfigCodec) VerifyPassword(candidate string) bool {
	return constantTimePasswordMatch(c.addonPassword, candidate)
}

// Encode validates and serializes cfg into a URL-safe v2 token.
func (c *ConfigCodec) Encode(cfg UserConfig) (string, error) {
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	plaintext, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("%w: marshal failed", ErrInvalidConfig)
	}

	var payloadPart string
	if c.Encrypted() {
		nonce := make([]byte, gcmNonceSize)
		if _, err := rand.Read(nonce); err != nil {
			return "", fmt.Errorf("%w: random nonce failed", ErrInvalidConfig)
		}
		sealed := c.aead.Seal(nonce, nonce, plaintext, nil)
		payloadPart = prefixEncrypted + "." + base64.RawURLEncoding.EncodeToString(sealed)
	} else {
		payloadPart = prefixPlain + "." + base64.RawURLEncoding.EncodeToString(plaintext)
	}

	if c.PasswordRequired() {
		return payloadPart + "." + signPayload(c.hmacKey, payloadPart), nil
	}
	return payloadPart, nil
}

// Decode verifies, decrypts (if enabled), unmarshals, migrates, and validates a v1 or v2 config token.
func (c *ConfigCodec) Decode(token string) (UserConfig, error) {
	parts := strings.Split(token, ".")
	if c.PasswordRequired() {
		if len(parts) != 3 {
			return UserConfig{}, ErrInvalidSignature
		}
		payloadPart := parts[0] + "." + parts[1]
		if !verifyPayloadSignature(c.hmacKey, payloadPart, parts[2]) {
			return UserConfig{}, ErrInvalidSignature
		}
	} else if len(parts) != 2 {
		return UserConfig{}, ErrInvalidToken
	}

	prefix, body := parts[0], parts[1]
	var expectedWireVersion int
	if c.Encrypted() {
		// Reject plaintext v*p tokens when encryption is enabled to prevent downgrade.
		switch prefix {
		case prefixV1Encrypted:
			expectedWireVersion = v1ConfigVersion
		case prefixEncrypted:
			expectedWireVersion = configVersion
		default:
			return UserConfig{}, ErrInvalidToken
		}
	} else {
		switch prefix {
		case prefixV1Encrypted, prefixEncrypted:
			return UserConfig{}, ErrDecryptionFailed
		case prefixV1Plain:
			expectedWireVersion = v1ConfigVersion
		case prefixPlain:
			expectedWireVersion = configVersion
		default:
			return UserConfig{}, ErrInvalidToken
		}
	}

	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return UserConfig{}, ErrInvalidToken
	}

	plaintext := raw
	if c.Encrypted() {
		if len(raw) < gcmNonceSize+c.aead.Overhead() {
			return UserConfig{}, ErrDecryptionFailed
		}
		plaintext, err = c.aead.Open(nil, raw[:gcmNonceSize], raw[gcmNonceSize:], nil)
		if err != nil {
			return UserConfig{}, ErrDecryptionFailed
		}
	}

	var cfg UserConfig
	if err := json.Unmarshal(plaintext, &cfg); err != nil {
		return UserConfig{}, ErrInvalidConfig
	}
	if cfg.Version != expectedWireVersion {
		return UserConfig{}, fmt.Errorf("%w: token version mismatch", ErrInvalidConfig)
	}
	if err := cfg.Validate(); err != nil {
		return UserConfig{}, err
	}
	return cfg, nil
}

// DecodeForEdit decodes token and returns only non-secret fields plus masked key previews.
func (c *ConfigCodec) DecodeForEdit(token string) (EditableConfig, error) {
	cfg, err := c.Decode(token)
	if err != nil {
		return EditableConfig{}, err
	}

	providers := cfg.EffectiveProviders()
	maskedProviders := make([]MaskedProvider, 0, len(providers))
	var hasTB bool
	var maskedTB string

	for _, p := range providers {
		masked := maskProviderKey(p.APIKey)
		display := p.Provider
		if meta, ok := debrid.ProviderMetaFor(p.Provider); ok {
			display = meta.DisplayName
		}
		maskedProviders = append(maskedProviders, MaskedProvider{
			Provider:    p.Provider,
			DisplayName: display,
			MaskedKey:   masked,
		})
		if p.Provider == debrid.ProviderTorBox {
			hasTB = true
			maskedTB = masked
		}
	}

	return EditableConfig{
		Version:         cfg.Version,
		HasTorBoxKey:    hasTB,
		MaskedKey:       maskedTB,
		MaskedProviders: maskedProviders,
		AllowUncached:   cfg.AllowUncached,
		P2PFallback:     cfg.P2PFallback,
		Seed:            cfg.Seed,
		PixeldrainMode:  cfg.EffectivePixeldrainMode(),
	}, nil
}

func maskProviderKey(key string) string {
	if key == "" {
		return ""
	}
	if strings.HasPrefix(key, "tb_") && len(key) > 7 {
		return "tb_••••" + key[len(key)-4:]
	}
	if len(key) > 4 {
		return "••••" + key[len(key)-4:]
	}
	return "••••"
}
