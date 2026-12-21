package debrid

import (
	"context"
	"errors"
)

type SeedMode int

const (
	SeedAuto SeedMode = 1
	SeedYes  SeedMode = 2
	SeedNo   SeedMode = 3
)

var (
	ErrUnauthorized = errors.New("debrid: unauthorized")
	ErrRateLimited  = errors.New("debrid: rate limited")
	ErrNotCached    = errors.New("debrid: torrent not cached")
	ErrNotReady     = errors.New("debrid: torrent not ready")
	ErrFileNotFound = errors.New("debrid: file not found")
)

type CachedResult struct {
	InfoHash string
	Cached   bool
}

type TorrentFile struct {
	ID       int
	Name     string
	Size     int64
	MimeType string
}

type TorrentInfo struct {
	ID            int
	Hash          string
	Name          string
	Size          int64
	Progress      float64
	DownloadState string
	Cached        bool
	Files         []TorrentFile
}

type Provider interface {
	Name() string
	VerifyKey(ctx context.Context, apiKey string) error
	CheckCached(ctx context.Context, apiKey string, hashes []string) (map[string]CachedResult, error)
	ListTorrents(ctx context.Context, apiKey string) ([]TorrentInfo, error)
	GetTorrent(ctx context.Context, apiKey string, torrentID int) (*TorrentInfo, error)
	CreateTorrent(ctx context.Context, apiKey string, magnet string, seed SeedMode, cachedOnly bool) (*TorrentInfo, error)
	RequestDownloadLink(ctx context.Context, apiKey string, torrentID int, fileID int, userIP string) (string, error)
}
