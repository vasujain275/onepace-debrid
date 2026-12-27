package debrid

import (
	"context"
	"errors"
	"slices"
	"strings"
)

const (
	ProviderTorBox     = "torbox"
	ProviderRealDebrid = "realdebrid"
	ProviderAllDebrid  = "alldebrid"
	ProviderPremiumize = "premiumize"
	ProviderDebridLink = "debridlink"
)

// ProviderMeta describes static metadata for a supported debrid provider.
type ProviderMeta struct {
	ID           string
	Code         string
	DisplayName  string
	SupportsSeed bool
	APIKeyURL    string
}

var supportedProviders = []ProviderMeta{
	{
		ID:           ProviderTorBox,
		Code:         "TB",
		DisplayName:  "TorBox",
		SupportsSeed: true,
		APIKeyURL:    "https://torbox.app/settings",
	},
	{
		ID:           ProviderRealDebrid,
		Code:         "RD",
		DisplayName:  "Real-Debrid",
		SupportsSeed: false,
		APIKeyURL:    "https://real-debrid.com/apitoken",
	},
	{
		ID:           ProviderAllDebrid,
		Code:         "AD",
		DisplayName:  "AllDebrid",
		SupportsSeed: false,
		APIKeyURL:    "https://alldebrid.com/apikeys",
	},
	{
		ID:           ProviderPremiumize,
		Code:         "PM",
		DisplayName:  "Premiumize",
		SupportsSeed: false,
		APIKeyURL:    "https://www.premiumize.me/account",
	},
	{
		ID:           ProviderDebridLink,
		Code:         "DL",
		DisplayName:  "Debrid-Link",
		SupportsSeed: false,
		APIKeyURL:    "https://debrid-link.com/webapp/apikey",
	},
}

// SupportedProviders returns metadata for all supported debrid providers in display order.
func SupportedProviders() []ProviderMeta {
	return slices.Clone(supportedProviders)
}

// ProviderMetaFor returns the ProviderMeta for id if supported.
func ProviderMetaFor(id string) (ProviderMeta, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, m := range supportedProviders {
		if m.ID == norm {
			return m, true
		}
	}
	return ProviderMeta{}, false
}

// SeedMode controls seeding behavior on providers that support it.
type SeedMode int

const (
	SeedAuto SeedMode = 1
	SeedYes  SeedMode = 2
	SeedNo   SeedMode = 3
)

// TorrentStatus represents the normalized lifecycle state of a torrent on a debrid provider.
type TorrentStatus int

const (
	StatusUnknown TorrentStatus = iota
	StatusDownloading
	StatusReady
	StatusError
)

func (s TorrentStatus) String() string {
	switch s {
	case StatusDownloading:
		return "downloading"
	case StatusReady:
		return "ready"
	case StatusError:
		return "error"
	default:
		return "unknown"
	}
}

var (
	ErrUnauthorized        = errors.New("debrid: unauthorized")
	ErrRateLimited         = errors.New("debrid: rate limited")
	ErrNotCached           = errors.New("debrid: torrent not cached")
	ErrNotReady            = errors.New("debrid: torrent not ready")
	ErrFileNotFound        = errors.New("debrid: file not found")
	ErrUnsupportedProvider = errors.New("debrid: unsupported provider")
	ErrQuotaExceeded       = errors.New("debrid: quota exceeded")
)

type CachedResult struct {
	InfoHash string
	Cached   bool
}

type TorrentFile struct {
	ID       string
	Name     string
	Size     int64
	MimeType string
}

type TorrentInfo struct {
	ID            string
	Hash          string
	Name          string
	Size          int64
	Progress      float64
	DownloadState string
	Status        TorrentStatus
	Cached        bool
	Files         []TorrentFile
}

// CreateOptions configures magnet/torrent submission on a debrid provider.
type CreateOptions struct {
	Seed       SeedMode
	CachedOnly bool
}

type Provider interface {
	Name() string
	Code() string
	VerifyKey(ctx context.Context, apiKey string) error
	CheckCached(ctx context.Context, apiKey string, hashes []string) (map[string]CachedResult, error)
	ListTorrents(ctx context.Context, apiKey string) ([]TorrentInfo, error)
	GetTorrent(ctx context.Context, apiKey string, torrentID string) (*TorrentInfo, error)
	CreateTorrent(ctx context.Context, apiKey string, magnet string, opts CreateOptions) (*TorrentInfo, error)
	SelectFiles(ctx context.Context, apiKey string, torrentID string, fileIDs []string) error
	RequestDownloadLink(ctx context.Context, apiKey string, torrentID string, fileID string, userIP string) (string, error)
}
