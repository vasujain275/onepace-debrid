package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultHTTPTimeout = 15 * time.Second
	maxNyaaBodyBytes   = 4 << 20 // 4 MiB
)

var kbdInfoHashRe = regexp.MustCompile(`<kbd>([0-9a-fA-F]{40})</kbd>`)

type rateLimiter struct {
	mu     sync.Mutex
	nextAt time.Time
}

func (r *rateLimiter) wait(ctx context.Context, minInterval time.Duration) error {
	if minInterval <= 0 {
		return ctx.Err()
	}
	r.mu.Lock()
	now := time.Now()
	waitUntil := r.nextAt
	if waitUntil.Before(now) {
		waitUntil = now
	}
	r.nextAt = waitUntil.Add(minInterval)
	r.mu.Unlock()

	delay := time.Until(waitUntil)
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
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
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// NyaaClient resolves Nyaa view/search URLs to (nyaaID, infoHash) pairs with a
// rate-limited HTTP client and a bidirectional JSON cache (nyaa.json).
type NyaaClient struct {
	BaseURL     string
	CacheDir    string
	HTTPClient  *http.Client
	MinInterval time.Duration

	mu      sync.Mutex
	loaded  bool
	cache   map[string]string
	limiter rateLimiter
}

// NewNyaaClient returns a NyaaClient configured with default Nyaa URL,
// 15s HTTP timeout, and 1 req/s rate limiting.
func NewNyaaClient(cacheDir string) *NyaaClient {
	return &NyaaClient{
		BaseURL:     DefaultNyaaBaseURL,
		CacheDir:    cacheDir,
		HTTPClient:  &http.Client{Timeout: defaultHTTPTimeout},
		MinInterval: time.Second,
	}
}

func (c *NyaaClient) baseURL() string {
	b := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if b == "" {
		return DefaultNyaaBaseURL
	}
	return b
}

func (c *NyaaClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func (c *NyaaClient) cachePath() string {
	return filepath.Join(c.CacheDir, "nyaa.json")
}

func (c *NyaaClient) loadCacheLocked() error {
	if c.loaded {
		return nil
	}
	c.cache = make(map[string]string)
	if c.CacheDir == "" {
		c.loaded = true
		return nil
	}
	raw, err := os.ReadFile(c.cachePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.loaded = true
			return nil
		}
		return fmt.Errorf("read nyaa cache: %w", err)
	}
	var parsed map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("parse nyaa cache: %w", err)
	}
	for k, v := range parsed {
		c.cache[strings.ToLower(k)] = strings.ToLower(v)
	}
	c.loaded = true
	return nil
}

func (c *NyaaClient) saveCacheLocked() error {
	if c.CacheDir == "" {
		return nil
	}
	data, err := json.MarshalIndent(c.cache, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal nyaa cache: %w", err)
	}
	if err := writeFileAtomic(c.cachePath(), data); err != nil {
		return fmt.Errorf("write nyaa cache: %w", err)
	}
	return nil
}

func (c *NyaaClient) urlPatterns() (viewRe, searchRe *regexp.Regexp) {
	escaped := regexp.QuoteMeta(c.baseURL())
	viewRe = regexp.MustCompile(`^` + escaped + `/view/(\d+)$`)
	searchRe = regexp.MustCompile(`^` + escaped + `/\?q=([0-9a-fA-F]+)$`)
	return viewRe, searchRe
}

// DownloadURL returns the direct .torrent download URL for a Nyaa ID.
func (c *NyaaClient) DownloadURL(nyaaID string) string {
	return c.baseURL() + "/download/" + strings.TrimSpace(nyaaID) + ".torrent"
}

// LookupIDByHash returns the cached Nyaa ID for infoHash or resolves it via ?q=<hash>.
func (c *NyaaClient) LookupIDByHash(ctx context.Context, infoHash string) (string, error) {
	hash := strings.ToLower(strings.TrimSpace(infoHash))
	if hash == "" {
		return "", errors.New("empty infohash")
	}
	c.mu.Lock()
	if err := c.loadCacheLocked(); err != nil {
		c.mu.Unlock()
		return "", err
	}
	if id, ok := c.cache[hash]; ok && id != "" {
		c.mu.Unlock()
		return id, nil
	}
	c.mu.Unlock()

	id, _, err := c.ResolveURL(ctx, c.baseURL()+"/?q="+hash)
	if err != nil {
		return "", err
	}
	return id, nil
}

// ResolveURL resolves either <BaseURL>/view/<id> or <BaseURL>/?q=<hash> into
// a (nyaaID, lowercase infoHash) pair, caching successful lookups bidirectionally.
func (c *NyaaClient) ResolveURL(ctx context.Context, rawURL string) (string, string, error) {
	rawURL = strings.TrimSpace(rawURL)
	viewRe, searchRe := c.urlPatterns()

	var (
		nyaaID    string
		queryHash string
		isSearch  bool
	)
	if m := viewRe.FindStringSubmatch(rawURL); m != nil {
		nyaaID = m[1]
	} else if m := searchRe.FindStringSubmatch(rawURL); m != nil {
		queryHash = strings.ToLower(m[1])
		isSearch = true
	} else {
		return "", "", fmt.Errorf("unsupported nyaa url: %s", rawURL)
	}

	c.mu.Lock()
	if err := c.loadCacheLocked(); err != nil {
		c.mu.Unlock()
		return "", "", err
	}
	if !isSearch {
		if cachedHash, ok := c.cache[nyaaID]; ok && cachedHash != "" {
			c.mu.Unlock()
			return nyaaID, cachedHash, nil
		}
	} else if len(queryHash) == 40 {
		if cachedID, ok := c.cache[queryHash]; ok && cachedID != "" {
			c.mu.Unlock()
			return cachedID, queryHash, nil
		}
	}
	c.mu.Unlock()

	if err := c.limiter.wait(ctx, c.MinInterval); err != nil {
		return "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", fmt.Errorf("build nyaa request: %w", err)
	}
	req.Header.Set("User-Agent", "onepace-debrid/1.0")

	res, err := c.httpClient().Do(req)
	if err != nil {
		return "", "", fmt.Errorf("fetch nyaa url %s: %w", rawURL, err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("nyaa request %s returned status %d", rawURL, res.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, maxNyaaBodyBytes))
	if err != nil {
		return "", "", fmt.Errorf("read nyaa response %s: %w", rawURL, err)
	}

	if isSearch {
		finalURL := res.Request.URL.String()
		m := viewRe.FindStringSubmatch(finalURL)
		if m == nil {
			return "", "", fmt.Errorf("nyaa search %s did not redirect to view page (got %s)", rawURL, finalURL)
		}
		nyaaID = m[1]
	}

	var infoHash string
	if m := kbdInfoHashRe.FindSubmatch(body); m != nil {
		scraped := strings.ToLower(string(m[1]))
		if isSearch && len(queryHash) == 40 && scraped != queryHash {
			return "", "", fmt.Errorf("nyaa hash mismatch for %s: page has %s, query asked %s", rawURL, scraped, queryHash)
		}
		infoHash = scraped
	} else if isSearch && len(queryHash) == 40 {
		infoHash = queryHash
	} else {
		return "", "", fmt.Errorf("infohash not found on nyaa page %s", rawURL)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.loadCacheLocked(); err != nil {
		return "", "", err
	}
	c.cache[nyaaID] = infoHash
	c.cache[infoHash] = nyaaID
	if err := c.saveCacheLocked(); err != nil {
		return "", "", err
	}
	return nyaaID, infoHash, nil
}
