package assets

import _ "embed"

// CachingMP4 is a short status video served while TorBox finishes caching an uncached torrent.
//
//go:embed caching.mp4
var CachingMP4 []byte
