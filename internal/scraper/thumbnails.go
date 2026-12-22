package scraper

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultTVMazeEpisodesURL points to the One Piece anime show (id=1505).
	// Do not use singlesearch?q=one piece, which returns the live-action show (id=46065).
	DefaultTVMazeEpisodesURL = "https://api.tvmaze.com/shows/1505/episodes"
	defaultTVMazeTimeout     = 15 * time.Second
	maxTVMazeBodyBytes       = 16 << 20 // 16 MiB
)

// ThumbnailSource fetches a map of 1-based anime episode numbers to thumbnail URLs.
type ThumbnailSource interface {
	FetchThumbnails(ctx context.Context) map[int]string
}

// TVMazeClient fetches One Piece anime episode thumbnails from TVMaze.
type TVMazeClient struct {
	URL        string
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// NewTVMazeClient returns a TVMazeClient with sensible defaults.
func NewTVMazeClient(episodesURL string, logger *slog.Logger) *TVMazeClient {
	if strings.TrimSpace(episodesURL) == "" {
		episodesURL = DefaultTVMazeEpisodesURL
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &TVMazeClient{
		URL:        episodesURL,
		HTTPClient: &http.Client{Timeout: defaultTVMazeTimeout},
		Logger:     logger,
	}
}

type tvmazeEpisode struct {
	Image *struct {
		Medium   string `json:"medium"`
		Original string `json:"original"`
	} `json:"image"`
}

// FetchThumbnails fetches the TVMaze episode list and maps 1-based episode
// numbers to thumbnail URLs (preferring image.original over image.medium).
// Errors never fail a scrape; failures log a warning and return an empty map.
func (c *TVMazeClient) FetchThumbnails(ctx context.Context) map[int]string {
	logger := c.Logger
	if logger == nil {
		logger = slog.Default()
	}
	episodesURL := strings.TrimSpace(c.URL)
	if episodesURL == "" {
		episodesURL = DefaultTVMazeEpisodesURL
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultTVMazeTimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, episodesURL, nil)
	if err != nil {
		logger.Warn("tvmaze thumbnails unavailable; continuing without thumbnails", "url", episodesURL, "error", err)
		return map[int]string{}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		logger.Warn("tvmaze thumbnails unavailable; continuing without thumbnails", "url", episodesURL, "error", err)
		return map[int]string{}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logger.Warn("tvmaze thumbnails unavailable; continuing without thumbnails", "url", episodesURL, "status", resp.StatusCode)
		return map[int]string{}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTVMazeBodyBytes+1))
	if err != nil {
		logger.Warn("tvmaze thumbnails unavailable; continuing without thumbnails", "url", episodesURL, "error", err)
		return map[int]string{}
	}
	if len(body) > maxTVMazeBodyBytes {
		logger.Warn("tvmaze thumbnails unavailable; continuing without thumbnails", "url", episodesURL, "error", "response body exceeded size limit")
		return map[int]string{}
	}

	var eps []tvmazeEpisode
	if err := json.Unmarshal(body, &eps); err != nil {
		logger.Warn("tvmaze thumbnails unavailable; continuing without thumbnails", "url", episodesURL, "error", err)
		return map[int]string{}
	}

	out := make(map[int]string, len(eps))
	for i, ep := range eps {
		if ep.Image == nil {
			continue
		}
		imgURL := strings.TrimSpace(ep.Image.Original)
		if imgURL == "" {
			imgURL = strings.TrimSpace(ep.Image.Medium)
		}
		if imgURL != "" {
			out[i+1] = imgURL
		}
	}
	return out
}
