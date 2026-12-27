package configure

import (
	"embed"

	"github.com/vasujain275/onepace-debrid/internal/security"
)

// StaticFS embeds the configure UI static assets served under /ui/*.
//
//go:embed static/*
var StaticFS embed.FS

// VerifyRequest carries the provider ID and API key submitted for live verification.
type VerifyRequest struct {
	Provider string
	APIKey   string
}

// ProviderInput represents a single debrid provider entry from the configure form in priority order.
type ProviderInput struct {
	Provider     string
	APIKey       string
	KeepExisting bool
}

// GenerateRequest carries the configure form options used to mint a stateless config token.
type GenerateRequest struct {
	Providers       []ProviderInput
	TorBoxKey       string
	KeepExistingKey bool
	ExistingToken   string
	AllowUncached   bool
	P2PFallback     bool
	Seed            security.SeedMode
	PixeldrainMode  string
	AddonPassword   string
}
