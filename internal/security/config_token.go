package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	configVersion    = 1
	prefixEncrypted  = "v1e"
	prefixPlain      = "v1p"
	secretKeySize    = 32
	gcmNonceSize     = 12
	maxTorBoxKeySize = 256
)

// SeedMode mirrors TorBox seeding options.
type SeedMode int

const (
	SeedAuto SeedMode = 1
	SeedYes  SeedMode = 2
	SeedNo   SeedMode = 3
)

// UserConfig is encoded inside stateless /c/{token}/... URLs.
type UserConfig struct {
	Version       int      `json:"v"`
	TorBoxKey     string   `json:"tb,omitempty"`
	AllowUncached bool     `json:"u"`
	P2PFallback   bool     `json:"p2p"`
	Seed          SeedMode `json:"s"`
}

// EditableConfig exposes non-secret configuration fields for the configure UI.
type EditableConfig struct {
	Version       int
	HasTorBoxKey  bool
	MaskedKey     string
	AllowUncached bool
	P2PFallback   bool
	Seed          SeedMode
}

// DefaultUserConfig returns the default v1 user configuration.
func DefaultUserConfig() UserConfig {
	return UserConfig{
		Version:       configVersion,
		AllowUncached: true,
		P2PFallback:   true,
		Seed:          SeedAuto,
	}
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

// Validate normalizes and validates a UserConfig.
func (c *UserConfig) Validate() error {
	c.TorBoxKey = strings.TrimSpace(c.TorBoxKey)
	if c.Version != configVersion {
		return fmt.Errorf("%w: unsupported version", ErrInvalidConfig)
	}
	if c.Seed != SeedAuto && c.Seed != SeedYes && c.Seed != SeedNo {
		return fmt.Errorf("%w: invalid seed mode", ErrInvalidConfig)
	}
	if len(c.TorBoxKey) > maxTorBoxKeySize {
		return fmt.Errorf("%w: key exceeds maximum length", ErrInvalidConfig)
	}
	// Keyless installs default to P2P fallback so they stay usable.
	if c.TorBoxKey == "" {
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
// secret must be empty (plaintext v1p mode) or exactly 32 bytes (AES-256-GCM v1e mode).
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

// Encode validates and serializes cfg into a URL-safe token.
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

// Decode verifies, decrypts (if enabled), unmarshals, and validates a config token.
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
	if c.Encrypted() {
		// Reject plaintext v1p tokens when encryption is enabled to prevent downgrade.
		if prefix != prefixEncrypted {
			return UserConfig{}, ErrInvalidToken
		}
	} else {
		if prefix == prefixEncrypted {
			return UserConfig{}, ErrDecryptionFailed
		}
		if prefix != prefixPlain {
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
	if err := cfg.Validate(); err != nil {
		return UserConfig{}, err
	}
	return cfg, nil
}

// DecodeForEdit decodes token and returns only non-secret fields plus a masked key preview.
func (c *ConfigCodec) DecodeForEdit(token string) (EditableConfig, error) {
	cfg, err := c.Decode(token)
	if err != nil {
		return EditableConfig{}, err
	}
	return EditableConfig{
		Version:       cfg.Version,
		HasTorBoxKey:  cfg.TorBoxKey != "",
		MaskedKey:     maskTorBoxKey(cfg.TorBoxKey),
		AllowUncached: cfg.AllowUncached,
		P2PFallback:   cfg.P2PFallback,
		Seed:          cfg.Seed,
	}, nil
}

func maskTorBoxKey(key string) string {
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
