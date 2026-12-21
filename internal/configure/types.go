package configure

import (
	"embed"

	"github.com/vasujain275/onepace-debrid/internal/security"
)

// StaticFS embeds the configure UI static assets served under /ui/*.
//
//go:embed static/*
var StaticFS embed.FS

// VerifyRequest carries the TorBox API key submitted for live verification.
type VerifyRequest struct {
	TorBoxKey string
}

// GenerateRequest carries the configure form options used to mint a stateless config token.
type GenerateRequest struct {
	TorBoxKey       string
	KeepExistingKey bool
	ExistingToken   string
	AllowUncached   bool
	P2PFallback     bool
	Seed            security.SeedMode
	AddonPassword   string
}
