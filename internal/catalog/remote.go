package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	remoteManifestPath     = "version.json"
	remoteIndexPath        = "data/index.json"
	remoteMetaPath         = "meta/series/onepace.json"
	remoteMetaPrefix       = "meta/series/"
	remoteCatalogPath      = "catalog/series/seriesCatalog.json"
	maxRemoteFileBytes     = 16 << 20 // 16 MiB
	defaultRemoteTimeout   = 15 * time.Second
	maxRemoteSyncJitterCap = 5 * time.Minute
)

var requiredRemoteFiles = []string{
	remoteIndexPath,
	remoteMetaPath,
	remoteCatalogPath,
}

// RemoteManifestFile describes a single content-addressed artifact in version.json.
type RemoteManifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// RemoteManifest describes a published remote catalog snapshot.
type RemoteManifest struct {
	SchemaVersion int                           `json:"schemaVersion"`
	GeneratedAt   string                        `json:"generatedAt"`
	Episodes      int                           `json:"episodes"`
	Files         map[string]RemoteManifestFile `json:"files"`
}

// RemoteSyncer fetches, SHA-256 verifies, hot-loads, and best-effort caches
// catalog JSON files from a remote HTTP origin using ETag conditional requests.
type RemoteSyncer struct {
	BaseURL    string
	CacheDir   string
	Store      *Store
	HTTPClient *http.Client
	Logger     *slog.Logger

	mu           sync.Mutex
	lastETag     string
	lastHashes   map[string]string
	lastPayloads map[string][]byte
}

// NewRemoteSyncer constructs a RemoteSyncer with a 15s HTTP timeout and seeds
// cached SHA-256 hashes from CacheDir/version.json when available.
func NewRemoteSyncer(baseURL, cacheDir string, store *Store, logger *slog.Logger) *RemoteSyncer {
	if logger == nil {
		logger = slog.Default()
	}
	rs := &RemoteSyncer{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		CacheDir:   cacheDir,
		Store:      store,
		HTTPClient: &http.Client{Timeout: defaultRemoteTimeout},
		Logger:     logger,
	}
	rs.seedFromCache()
	return rs
}

// Sync checks version.json with If-None-Match, downloads any changed snapshot
// files (the 3 core files plus any meta/series/*.json entries), verifies exact
// lowercase SHA-256 digests, swaps the in-memory store, and performs a
// best-effort atomic write to CacheDir. It returns true when a new snapshot was
// loaded into Store.
func (rs *RemoteSyncer) Sync(ctx context.Context) (bool, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	base := strings.TrimRight(strings.TrimSpace(rs.BaseURL), "/")
	if base == "" {
		return false, fmt.Errorf("catalog: remote base URL is empty")
	}
	if rs.Store == nil {
		return false, fmt.Errorf("catalog: remote syncer store is nil")
	}

	manifestURL := base + "/" + remoteManifestPath
	manifestBytes, etag, notModified, err := rs.fetch(ctx, manifestURL, rs.lastETag)
	if err != nil {
		return false, fmt.Errorf("catalog: fetch %s: %w", remoteManifestPath, err)
	}
	if notModified {
		return false, nil
	}

	var manifest RemoteManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return false, fmt.Errorf("catalog: decode %s: %w", remoteManifestPath, err)
	}
	targetHashes, metaKeys, err := validateAndCollectTargets(manifest)
	if err != nil {
		return false, err
	}

	if rs.Store.Loaded() && hashesEqual(rs.lastHashes, targetHashes) {
		rs.lastETag = etag
		return false, nil
	}

	payloads := make(map[string][]byte, len(targetHashes))
	newHashes := make(map[string]string, len(targetHashes))
	for key, expected := range targetHashes {
		if rs.lastHashes[key] == expected {
			if cached, ok := rs.cachedPayload(key, expected); ok {
				payloads[key] = cached
				newHashes[key] = expected
				continue
			}
		}

		body, _, _, err := rs.fetch(ctx, base+"/"+key, "")
		if err != nil {
			return false, fmt.Errorf("catalog: fetch %s: %w", key, err)
		}
		actual := fmt.Sprintf("%x", sha256.Sum256(body))
		if actual != expected {
			return false, fmt.Errorf("catalog: sha256 mismatch for %s: got %s, want %s", key, actual, expected)
		}
		payloads[key] = body
		newHashes[key] = expected
	}

	metas := make(map[string][]byte, len(metaKeys))
	for seriesID, key := range metaKeys {
		metas[seriesID] = payloads[key]
	}

	if err := rs.Store.LoadBytesMulti(
		payloads[remoteCatalogPath],
		metas,
		payloads[remoteIndexPath],
	); err != nil {
		return false, err
	}

	if rs.CacheDir != "" {
		rs.persistCache(payloads, manifestBytes)
	}

	rs.lastETag = etag
	rs.lastHashes = newHashes
	rs.lastPayloads = payloads
	return true, nil
}

// Start periodically calls Sync every interval plus random jitter in
// [0, min(5m, interval/20)] until ctx is cancelled.
func (rs *RemoteSyncer) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	maxJitter := min(maxRemoteSyncJitterCap, interval/20)
	for {
		wait := interval
		if maxJitter > 0 {
			wait += rand.N(maxJitter + 1)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		updated, err := rs.Sync(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			rs.logger().Warn("remote catalog sync failed", "error", err.Error())
			continue
		}
		if updated {
			episodes, loadedAt := rs.Store.Stats()
			rs.logger().Info("remote catalog synced", "episodes", episodes, "loadedAt", loadedAt.UTC().Format(time.RFC3339))
		}
	}
}

func (rs *RemoteSyncer) seedFromCache() {
	if strings.TrimSpace(rs.CacheDir) == "" {
		return
	}
	manifestBytes, err := os.ReadFile(filepath.Join(rs.CacheDir, remoteManifestPath))
	if err != nil {
		return
	}
	var manifest RemoteManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return
	}
	targets, _, err := validateAndCollectTargets(manifest)
	if err != nil {
		return
	}
	seeded := make(map[string]string, len(targets))
	for key, expected := range targets {
		data, err := os.ReadFile(filepath.Join(rs.CacheDir, filepath.FromSlash(key)))
		if err != nil {
			continue
		}
		actual := fmt.Sprintf("%x", sha256.Sum256(data))
		if actual == expected {
			seeded[key] = expected
		}
	}
	if len(seeded) > 0 {
		rs.lastHashes = seeded
	}
}

func (rs *RemoteSyncer) cachedPayload(key, expectedSHA256 string) ([]byte, bool) {
	if b, ok := rs.lastPayloads[key]; ok {
		actual := fmt.Sprintf("%x", sha256.Sum256(b))
		if actual == expectedSHA256 {
			return b, true
		}
	}
	if strings.TrimSpace(rs.CacheDir) == "" {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(rs.CacheDir, filepath.FromSlash(key)))
	if err != nil {
		return nil, false
	}
	actual := fmt.Sprintf("%x", sha256.Sum256(b))
	if actual != expectedSHA256 {
		return nil, false
	}
	return b, true
}

func (rs *RemoteSyncer) fetch(ctx context.Context, url, ifNoneMatch string) (body []byte, etag string, notModified bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", false, err
	}
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}

	resp, err := rs.client().Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && ifNoneMatch != "" {
		return nil, "", true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", false, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteFileBytes+1))
	if err != nil {
		return nil, "", false, err
	}
	if len(data) > maxRemoteFileBytes {
		return nil, "", false, fmt.Errorf("response exceeds %d bytes", maxRemoteFileBytes)
	}
	return data, resp.Header.Get("ETag"), false, nil
}

func (rs *RemoteSyncer) persistCache(payloads map[string][]byte, manifestBytes []byte) {
	for key, data := range payloads {
		dst := filepath.Join(rs.CacheDir, filepath.FromSlash(key))
		if err := atomicWriteFile(dst, data); err != nil {
			rs.logger().Warn("failed to cache remote catalog file", "path", dst, "error", err.Error())
		}
	}

	// Remove stale meta/series/*.json files no longer present in the manifest.
	metaDir := filepath.Join(rs.CacheDir, "meta", "series")
	if entries, err := os.ReadDir(metaDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			rel := remoteMetaPrefix + entry.Name()
			if _, ok := payloads[rel]; !ok {
				_ = os.Remove(filepath.Join(metaDir, entry.Name()))
			}
		}
	}

	dst := filepath.Join(rs.CacheDir, remoteManifestPath)
	if err := atomicWriteFile(dst, manifestBytes); err != nil {
		rs.logger().Warn("failed to cache remote manifest", "path", dst, "error", err.Error())
	}
}

func (rs *RemoteSyncer) client() *http.Client {
	if rs.HTTPClient != nil {
		return rs.HTTPClient
	}
	return &http.Client{Timeout: defaultRemoteTimeout}
}

func (rs *RemoteSyncer) logger() *slog.Logger {
	if rs.Logger != nil {
		return rs.Logger
	}
	return slog.Default()
}

func validateAndCollectTargets(m RemoteManifest) (targetHashes map[string]string, metaKeys map[string]string, err error) {
	if m.SchemaVersion != 1 {
		return nil, nil, fmt.Errorf("catalog: unsupported manifest schemaVersion %d", m.SchemaVersion)
	}
	if m.Episodes <= 0 {
		return nil, nil, fmt.Errorf("catalog: manifest reports invalid episode count %d", m.Episodes)
	}

	targetHashes = make(map[string]string, len(requiredRemoteFiles))
	metaKeys = make(map[string]string)

	for _, key := range requiredRemoteFiles {
		f, ok := m.Files[key]
		if !ok {
			return nil, nil, fmt.Errorf("catalog: manifest missing required file %q", key)
		}
		if f.Path != "" && f.Path != key {
			return nil, nil, fmt.Errorf("catalog: manifest path mismatch for %q: got %q", key, f.Path)
		}
		if !isLowerHexSHA256(f.SHA256) {
			return nil, nil, fmt.Errorf("catalog: manifest has invalid sha256 for %q", key)
		}
		targetHashes[key] = f.SHA256
	}
	metaKeys["onepace"] = remoteMetaPath

	for key, f := range m.Files {
		if !strings.HasPrefix(key, remoteMetaPrefix) {
			continue
		}
		if f.Path != "" && f.Path != key {
			return nil, nil, fmt.Errorf("catalog: manifest path mismatch for %q: got %q", key, f.Path)
		}
		if !strings.HasSuffix(key, ".json") {
			return nil, nil, fmt.Errorf("catalog: invalid series meta path %q", key)
		}
		seriesID := strings.TrimSuffix(strings.TrimPrefix(key, remoteMetaPrefix), ".json")
		if !IsValidSeriesID(seriesID) {
			return nil, nil, fmt.Errorf("catalog: unsafe series meta path %q", key)
		}
		if !isLowerHexSHA256(f.SHA256) {
			return nil, nil, fmt.Errorf("catalog: manifest has invalid sha256 for %q", key)
		}
		targetHashes[key] = f.SHA256
		metaKeys[seriesID] = key
	}

	return targetHashes, metaKeys, nil
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func hashesEqual(prev, next map[string]string) bool {
	if len(prev) != len(next) {
		return false
	}
	for key, nextHash := range next {
		if prev[key] != nextHash {
			return false
		}
	}
	return true
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
