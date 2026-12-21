package debrid

import (
	"path/filepath"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

// MatchFile selects the torrent file corresponding to variant using PLAN §3.6 priority:
// CRC32 tag, exact basename, unique file size, single-file torrent, valid fileIdx.
func MatchFile(files []TorrentFile, variant catalog.StreamVariant) (TorrentFile, error) {
	if len(files) == 0 {
		return TorrentFile{}, ErrFileNotFound
	}

	if crc := strings.ToLower(strings.Trim(strings.TrimSpace(variant.CRC32), "[]")); crc != "" {
		tag := "[" + crc + "]"
		for _, f := range files {
			if strings.Contains(strings.ToLower(normalizeBaseName(f.Name)), tag) {
				return f, nil
			}
		}
	}

	if strings.TrimSpace(variant.FileName) != "" {
		want := strings.ToLower(normalizeBaseName(variant.FileName))
		for _, f := range files {
			if strings.ToLower(normalizeBaseName(f.Name)) == want {
				return f, nil
			}
		}
	}

	if variant.FileSize > 0 {
		matchIdx := -1
		matches := 0
		for i, f := range files {
			if f.Size == variant.FileSize {
				matchIdx = i
				matches++
			}
		}
		if matches == 1 {
			return files[matchIdx], nil
		}
	}

	if len(files) == 1 {
		return files[0], nil
	}

	if variant.FileIdx != nil && *variant.FileIdx >= 0 && *variant.FileIdx < len(files) {
		return files[*variant.FileIdx], nil
	}

	return TorrentFile{}, ErrFileNotFound
}

func normalizeBaseName(name string) string {
	return filepath.Base(strings.ReplaceAll(name, "\\", "/"))
}
