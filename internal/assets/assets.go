package assets

import (
	_ "embed"
	"slices"
	"sort"
)

// Playback status codes returned in X-OnePace-Error headers and JSON error payloads.
const (
	StatusCaching          = "caching"
	StatusAuthError        = "auth_error"
	StatusQuotaExceeded    = "quota_exceeded"
	StatusRateLimited      = "rate_limited"
	StatusUncachedDisabled = "uncached_disabled"
	StatusNotFound         = "not_found"
	StatusProviderError    = "provider_error"
)

// CachingMP4 is a short status video served while a debrid provider finishes caching an uncached torrent.
//
//go:embed caching.mp4
var CachingMP4 []byte

//go:embed auth_error.mp4
var authErrorMP4 []byte

//go:embed quota_exceeded.mp4
var quotaExceededMP4 []byte

//go:embed rate_limited.mp4
var rateLimitedMP4 []byte

//go:embed uncached_disabled.mp4
var uncachedDisabledMP4 []byte

//go:embed not_found.mp4
var notFoundMP4 []byte

//go:embed provider_error.mp4
var providerErrorMP4 []byte

var statusVideosByFilename = map[string][]byte{
	"caching.mp4":           CachingMP4,
	"auth_error.mp4":        authErrorMP4,
	"quota_exceeded.mp4":    quotaExceededMP4,
	"rate_limited.mp4":      rateLimitedMP4,
	"uncached_disabled.mp4": uncachedDisabledMP4,
	"not_found.mp4":         notFoundMP4,
	"provider_error.mp4":    providerErrorMP4,
}

var statusKeyToFilename = map[string]string{
	StatusCaching:          "caching.mp4",
	StatusAuthError:        "auth_error.mp4",
	StatusQuotaExceeded:    "quota_exceeded.mp4",
	StatusRateLimited:      "rate_limited.mp4",
	StatusUncachedDisabled: "uncached_disabled.mp4",
	StatusNotFound:         "not_found.mp4",
	StatusProviderError:    "provider_error.mp4",
}

// StatusVideo looks up an embedded status MP4 by exact filename (e.g. "auth_error.mp4")
// or status key (e.g. "auth_error") using a strict allowlist.
func StatusVideo(name string) ([]byte, bool) {
	if data, ok := statusVideosByFilename[name]; ok {
		return slices.Clone(data), true
	}
	if filename, ok := statusKeyToFilename[name]; ok {
		data, exists := statusVideosByFilename[filename]
		if !exists {
			return nil, false
		}
		return slices.Clone(data), true
	}
	return nil, false
}

// StatusVideoNames returns the sorted list of allowlisted status MP4 filenames.
func StatusVideoNames() []string {
	names := make([]string, 0, len(statusVideosByFilename))
	for name := range statusVideosByFilename {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
