package scraper

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxBencodeDepth    = 64
	maxTorrentFileSize = 16 << 20 // 16 MiB
)

type bencodeDecoder struct {
	data []byte
	pos  int
}

func (d *bencodeDecoder) decode(depth int) (any, error) {
	if depth > maxBencodeDepth {
		return nil, errors.New("bencode max nesting depth exceeded")
	}
	if d.pos >= len(d.data) {
		return nil, errors.New("unexpected end of bencode data")
	}
	switch b := d.data[d.pos]; {
	case b == 'i':
		return d.decodeInt()
	case b == 'l':
		return d.decodeList(depth + 1)
	case b == 'd':
		m, _, err := d.decodeDict(depth+1, false)
		return m, err
	case b >= '0' && b <= '9':
		return d.decodeString()
	default:
		return nil, fmt.Errorf("unexpected bencode byte %q at offset %d", b, d.pos)
	}
}

func (d *bencodeDecoder) decodeInt() (int64, error) {
	d.pos++ // consume 'i'
	end := bytes.IndexByte(d.data[d.pos:], 'e')
	if end <= 0 {
		return 0, errors.New("unterminated or empty bencode int")
	}
	raw := d.data[d.pos : d.pos+end]
	if (len(raw) > 1 && raw[0] == '0') ||
		(len(raw) >= 2 && raw[0] == '-' && raw[1] == '0') {
		return 0, errors.New("invalid bencode int encoding")
	}
	for i, b := range raw {
		if i == 0 && b == '-' {
			if len(raw) == 1 {
				return 0, errors.New("invalid bencode int")
			}
			continue
		}
		if b < '0' || b > '9' {
			return 0, errors.New("invalid digit in bencode int")
		}
	}
	v, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bencode int out of range: %w", err)
	}
	d.pos += end + 1
	return v, nil
}

func (d *bencodeDecoder) decodeString() (string, error) {
	colon := bytes.IndexByte(d.data[d.pos:], ':')
	if colon <= 0 {
		return "", errors.New("invalid bencode string length")
	}
	lenBytes := d.data[d.pos : d.pos+colon]
	if len(lenBytes) > 1 && lenBytes[0] == '0' {
		return "", errors.New("bencode string length has leading zero")
	}
	for _, b := range lenBytes {
		if b < '0' || b > '9' {
			return "", errors.New("invalid digit in bencode string length")
		}
	}
	n, err := strconv.Atoi(string(lenBytes))
	if err != nil || n < 0 {
		return "", errors.New("bencode string length out of range")
	}
	start := d.pos + colon + 1
	if n > len(d.data)-start {
		return "", errors.New("bencode string exceeds input bounds")
	}
	d.pos = start + n
	return string(d.data[start : start+n]), nil
}

func (d *bencodeDecoder) decodeList(depth int) ([]any, error) {
	d.pos++ // consume 'l'
	out := make([]any, 0)
	for d.pos < len(d.data) && d.data[d.pos] != 'e' {
		item, err := d.decode(depth)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if d.pos >= len(d.data) {
		return nil, errors.New("unterminated bencode list")
	}
	d.pos++ // consume 'e'
	return out, nil
}

func (d *bencodeDecoder) decodeDict(depth int, captureInfo bool) (map[string]any, []byte, error) {
	if depth > maxBencodeDepth {
		return nil, nil, errors.New("bencode max nesting depth exceeded")
	}
	if d.pos >= len(d.data) || d.data[d.pos] != 'd' {
		return nil, nil, errors.New("expected bencode dict")
	}
	d.pos++ // consume 'd'
	out := make(map[string]any)
	var rawInfo []byte
	for d.pos < len(d.data) && d.data[d.pos] != 'e' {
		if d.data[d.pos] < '0' || d.data[d.pos] > '9' {
			return nil, nil, fmt.Errorf("non-string bencode dict key at offset %d", d.pos)
		}
		key, err := d.decodeString()
		if err != nil {
			return nil, nil, err
		}
		valStart := d.pos
		val, err := d.decode(depth)
		if err != nil {
			return nil, nil, err
		}
		valEnd := d.pos
		if captureInfo && key == "info" {
			rawInfo = d.data[valStart:valEnd]
		}
		out[key] = val
	}
	if d.pos >= len(d.data) {
		return nil, nil, errors.New("unterminated bencode dict")
	}
	d.pos++ // consume 'e'
	return out, rawInfo, nil
}

// ParseTorrent parses raw .torrent bencode bytes and extracts the exact SHA-1
// infoHash over the raw info dictionary span, file list, and deduplicated trackers.
func ParseTorrent(data []byte) (*TorrentInfo, error) {
	if len(data) == 0 {
		return nil, errors.New("empty torrent data")
	}
	dec := bencodeDecoder{data: data}
	root, rawInfo, err := dec.decodeDict(0, true)
	if err != nil {
		return nil, fmt.Errorf("decode torrent: %w", err)
	}
	if dec.pos != len(data) {
		return nil, errors.New("trailing data after bencode dictionary")
	}
	if len(rawInfo) == 0 {
		return nil, errors.New("torrent missing info dictionary")
	}
	infoDict, ok := root["info"].(map[string]any)
	if !ok {
		return nil, errors.New("torrent info field is not a dictionary")
	}

	sum := sha1.Sum(rawInfo)
	infoHash := hex.EncodeToString(sum[:])

	name, _ := infoDict["name"].(string)
	if name == "" {
		return nil, errors.New("torrent info missing name")
	}

	var files []TorrentFile
	if rawFiles, hasFiles := infoDict["files"]; hasFiles {
		fileList, ok := rawFiles.([]any)
		if !ok {
			return nil, errors.New("torrent info.files is not a list")
		}
		files = make([]TorrentFile, 0, len(fileList))
		for idx, entry := range fileList {
			fm, ok := entry.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("torrent file entry %d is not a dictionary", idx)
			}
			length, ok := fm["length"].(int64)
			if !ok || length < 0 {
				return nil, fmt.Errorf("torrent file entry %d has invalid length", idx)
			}
			pathRaw, ok := fm["path"].([]any)
			if !ok || len(pathRaw) == 0 {
				return nil, fmt.Errorf("torrent file entry %d has invalid path", idx)
			}
			parts := make([]string, 0, len(pathRaw))
			for _, p := range pathRaw {
				s, ok := p.(string)
				if !ok {
					return nil, fmt.Errorf("torrent file entry %d has non-string path segment", idx)
				}
				parts = append(parts, s)
			}
			files = append(files, TorrentFile{
				Index: idx,
				Name:  strings.Join(parts, "/"),
				Size:  length,
			})
		}
	} else if rawLen, hasLen := infoDict["length"]; hasLen {
		length, ok := rawLen.(int64)
		if !ok || length < 0 {
			return nil, errors.New("torrent info.length is invalid")
		}
		files = []TorrentFile{{
			Index: 0,
			Name:  name,
			Size:  length,
		}}
	} else {
		return nil, errors.New("torrent info missing both length and files")
	}

	trackers := extractTrackers(root)
	return &TorrentInfo{
		InfoHash: infoHash,
		Name:     name,
		Files:    files,
		Trackers: trackers,
	}, nil
}

func extractTrackers(root map[string]any) []string {
	seen := make(map[string]struct{})
	var trackers []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		trackers = append(trackers, s)
	}
	if ann, ok := root["announce"].(string); ok {
		add(ann)
	}
	if annList, ok := root["announce-list"].([]any); ok {
		for _, tierRaw := range annList {
			tier, ok := tierRaw.([]any)
			if !ok {
				continue
			}
			for _, item := range tier {
				if s, ok := item.(string); ok {
					add(s)
				}
			}
		}
	}
	return trackers
}

// MatchCRC32 finds a file in info whose name ends with "[<crc32>].mkv" (case-insensitive).
// For single-file torrents, fileIdx is nil; for multi-file torrents, fileIdx points to file.Index.
func MatchCRC32(info *TorrentInfo, crc32 string) (fileIdx *int, fileName string, fileSize int64, ok bool) {
	if info == nil {
		return nil, "", 0, false
	}
	c := strings.TrimSpace(crc32)
	if c == "" {
		return nil, "", 0, false
	}
	suffix := "[" + strings.ToLower(c) + "].mkv"
	for _, f := range info.Files {
		if strings.HasSuffix(strings.ToLower(f.Name), suffix) {
			if len(info.Files) == 1 {
				return nil, f.Name, f.Size, true
			}
			idx := f.Index
			return &idx, f.Name, f.Size, true
		}
	}
	return nil, "", 0, false
}

// TorrentFetcher downloads and caches raw .torrent files on disk.
type TorrentFetcher struct {
	CacheDir    string
	HTTPClient  *http.Client
	MinInterval time.Duration

	limiter rateLimiter
}

// NewTorrentFetcher returns a TorrentFetcher with 15s HTTP timeout and 1 req/s rate limit.
func NewTorrentFetcher(cacheDir string) *TorrentFetcher {
	return &TorrentFetcher{
		CacheDir:    cacheDir,
		HTTPClient:  &http.Client{Timeout: defaultHTTPTimeout},
		MinInterval: time.Second,
	}
}

func (f *TorrentFetcher) httpClient() *http.Client {
	if f.HTTPClient != nil {
		return f.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func isValidInfoHash(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

// Fetch returns parsed TorrentInfo for infoHash from <CacheDir>/<hash>.torrent if valid,
// otherwise downloads from downloadURLs in order, verifies the infoHash when non-empty,
// and caches the exact raw downloaded bytes atomically.
func (f *TorrentFetcher) Fetch(ctx context.Context, infoHash string, downloadURLs ...string) (*TorrentInfo, error) {
	hash := strings.ToLower(strings.TrimSpace(infoHash))
	if hash != "" && !isValidInfoHash(hash) {
		return nil, fmt.Errorf("invalid infoHash %q: must be 40 hex chars", infoHash)
	}
	var lastErr error

	if hash != "" && f.CacheDir != "" {
		cachePath := filepath.Join(f.CacheDir, hash+".torrent")
		data, err := os.ReadFile(cachePath)
		if err == nil {
			info, parseErr := ParseTorrent(data)
			if parseErr == nil && info.InfoHash == hash {
				return info, nil
			}
			if parseErr != nil {
				lastErr = fmt.Errorf("cached torrent %s invalid: %w", hash, parseErr)
			} else {
				lastErr = fmt.Errorf("cached torrent hash mismatch: got %s, want %s", info.InfoHash, hash)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			lastErr = fmt.Errorf("read cached torrent %s: %w", hash, err)
		}
	}

	for _, rawURL := range downloadURLs {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			continue
		}
		data, err := f.download(ctx, rawURL)
		if err != nil {
			lastErr = err
			continue
		}
		info, err := ParseTorrent(data)
		if err != nil {
			lastErr = fmt.Errorf("parse torrent from %s: %w", rawURL, err)
			continue
		}
		if hash != "" && info.InfoHash != hash {
			lastErr = fmt.Errorf("torrent infoHash mismatch from %s: got %s, want %s", rawURL, info.InfoHash, hash)
			continue
		}
		if f.CacheDir != "" {
			cachePath := filepath.Join(f.CacheDir, info.InfoHash+".torrent")
			if err := writeFileAtomic(cachePath, data); err != nil {
				return nil, fmt.Errorf("cache torrent %s: %w", info.InfoHash, err)
			}
		}
		return info, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no torrent download URLs provided")
}

func (f *TorrentFetcher) download(ctx context.Context, rawURL string) ([]byte, error) {
	if err := f.limiter.wait(ctx, f.MinInterval); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build torrent request: %w", err)
	}
	req.Header.Set("User-Agent", "onepace-debrid/1.0")

	res, err := f.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("download torrent %s: %w", rawURL, err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("torrent request %s returned status %d", rawURL, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxTorrentFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read torrent %s: %w", rawURL, err)
	}
	if len(data) > maxTorrentFileSize {
		return nil, fmt.Errorf("torrent %s exceeds max size %d bytes", rawURL, maxTorrentFileSize)
	}
	return data, nil
}
