package scraper

import (
	"path/filepath"
	"strings"
)

// ReleaseTags holds technical video metadata parsed from a release filename.
type ReleaseTags struct {
	Codec      string
	BitDepth   string
	HDR        string
	Resolution string
}

// ParseReleaseTags extracts video codec, bit depth, HDR format, and fallback
// resolution tokens from fileName without false-positive substring matches.
func ParseReleaseTags(fileName string) ReleaseTags {
	base := strings.TrimSpace(fileName)
	if base == "" {
		return ReleaseTags{}
	}
	// Handle both Unix and Windows path separators before stripping extension.
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".mkv", ".mp4", ".avi", ".webm", ".torrent":
		base = base[:len(base)-len(ext)]
	}

	tokens := tokenizeReleaseName(base)
	var tags ReleaseTags
	for _, tok := range tokens {
		switch tok {
		case "h265", "hevc", "x265":
			if tags.Codec == "" {
				tags.Codec = "H.265"
			}
		case "h264", "avc", "x264":
			if tags.Codec == "" {
				tags.Codec = "H.264"
			}
		case "av1":
			if tags.Codec == "" {
				tags.Codec = "AV1"
			}
		case "10bit", "hi10p":
			if tags.BitDepth == "" {
				tags.BitDepth = "10bit"
			}
		case "8bit":
			if tags.BitDepth == "" {
				tags.BitDepth = "8bit"
			}
		case "hdr10", "hdr10+":
			// Prefer explicit HDR10 over generic HDR if both appear.
			if tags.HDR == "" || tags.HDR == "HDR" {
				tags.HDR = "HDR10"
			}
		case "dv", "dovi":
			if tags.HDR == "" || tags.HDR == "HDR" {
				tags.HDR = "DV"
			}
		case "hdr":
			if tags.HDR == "" {
				tags.HDR = "HDR"
			}
		case "2160p", "4k":
			if tags.Resolution == "" {
				tags.Resolution = "2160p"
			}
		case "1080p":
			if tags.Resolution == "" {
				tags.Resolution = "1080p"
			}
		case "720p":
			if tags.Resolution == "" {
				tags.Resolution = "720p"
			}
		case "480p":
			if tags.Resolution == "" {
				tags.Resolution = "480p"
			}
		}
	}
	return tags
}

func tokenizeReleaseName(name string) []string {
	chunks := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '[', ']', '(', ')', '{', '}', ',', '/', '\\':
			return true
		default:
			return false
		}
	})

	var out []string
	for _, chunk := range chunks {
		subs := strings.FieldsFunc(chunk, func(r rune) bool {
			return r == '.' || r == '-' || r == '_'
		})
		for i := 0; i < len(subs); i++ {
			cur := subs[i]
			if cur == "" {
				continue
			}
			if cur == "h" && i+1 < len(subs) && (subs[i+1] == "265" || subs[i+1] == "264") {
				out = append(out, "h"+subs[i+1])
				i++
				continue
			}
			if (cur == "10" || cur == "8") && i+1 < len(subs) && subs[i+1] == "bit" {
				out = append(out, cur+"bit")
				i++
				continue
			}
			out = append(out, cur)
		}
	}
	return out
}
