package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultWatchBaseURL  = "https://onepace.net"
	DefaultWatchURL      = "https://onepace.net/en/watch"
	maxWatchBodyBytes    = 16 << 20 // 16 MiB
	defaultWatchDelay    = 500 * time.Millisecond
	maxWatchRetries      = 2
	defaultRetryAfter    = 2 * time.Second
	maxRetryAfter        = 10 * time.Second
	maxWatchResolveWarns = 10
)

var (
	rscPushPrefix         = []byte("self.__next_f.push([1,")
	watchAnchorRe         = regexp.MustCompile(`"(?:pixeldrainHref|stills|downloads)"\s*:`)
	watchSlugRe           = regexp.MustCompile(`"slug"\s*:\s*"([^"]*)"`)
	watchPixeldrainHrefRe = regexp.MustCompile(`"pixeldrainHref"\s*:\s*"([^"]*)"`)
	watchFirstStillSrcRe  = regexp.MustCompile(`"stills"\s*:\s*\[\s*\{[^}]*?"src"\s*:\s*"([^"]*)"`)
	watchCRC32HexRe       = regexp.MustCompile(`^[0-9A-Fa-f]{8}$`)
	pixeldrainLocationRe  = regexp.MustCompile(`(?i)^https?://(?:www\.)?pixeldrain\.(?:net|com)/u/([A-Za-z0-9]+)`)
)

// WatchEntry holds episode metadata parsed from onepace.net/en/watch.
type WatchEntry struct {
	Slug           string
	CRC32          string
	ThumbnailURL   string
	PixeldrainHref string
}

// WatchIndex indexes WatchEntry items by uppercase CRC32 and slug.
type WatchIndex struct {
	ByCRC32 map[string]WatchEntry
	BySlug  map[string]WatchEntry
}

// NewWatchIndex returns an empty WatchIndex with initialized maps.
func NewWatchIndex() *WatchIndex {
	return &WatchIndex{
		ByCRC32: make(map[string]WatchEntry),
		BySlug:  make(map[string]WatchEntry),
	}
}

type watchPart struct {
	Slug           string `json:"slug"`
	PixeldrainHref string `json:"pixeldrainHref"`
	Stills         []struct {
		Src string `json:"src"`
	} `json:"stills"`
	Downloads []struct {
		PixeldrainHref string `json:"pixeldrainHref"`
	} `json:"downloads"`
}

// ParseWatchHTML parses onepace.net/en/watch HTML (including Next.js RSC
// self.__next_f.push([1,"..."]) payloads) into a WatchIndex. Malformed entries
// are skipped cleanly.
func ParseWatchHTML(raw []byte, baseURL string) *WatchIndex {
	idx := NewWatchIndex()
	if len(raw) == 0 {
		return idx
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultWatchBaseURL
	}

	payload := extractRSCPayload(raw)

	type span struct{ start, end int }
	seen := make(map[span]bool)

	for _, loc := range watchAnchorRe.FindAllIndex(payload, -1) {
		start, end, ok := findEnclosingJSONObject(payload, loc[0])
		if !ok {
			continue
		}
		sp := span{start: start, end: end}
		if seen[sp] {
			continue
		}
		seen[sp] = true

		entries, slugEntry, ok := parseWatchPartObject(payload[start:end+1], baseURL)
		if !ok {
			continue
		}
		for _, entry := range entries {
			if entry.CRC32 == "" {
				continue
			}
			if existing, exists := idx.ByCRC32[entry.CRC32]; !exists || preferWatchEntry(entry, existing) {
				idx.ByCRC32[entry.CRC32] = entry
			}
		}
		if slugEntry.Slug != "" {
			if existing, exists := idx.BySlug[slugEntry.Slug]; !exists || preferWatchEntry(slugEntry, existing) {
				idx.BySlug[slugEntry.Slug] = slugEntry
			}
		}
	}
	return idx
}

// extractRSCPayload extracts and JSON-decodes all Next.js RSC
// self.__next_f.push([1,"..."]) string literals. Falls back to raw if none are
// present so plain JSON HTML fixtures continue to work.
func extractRSCPayload(raw []byte) []byte {
	var out bytes.Buffer
	pos := 0
	found := false
	for {
		idx := bytes.Index(raw[pos:], rscPushPrefix)
		if idx == -1 {
			break
		}
		cur := pos + idx + len(rscPushPrefix)
		for cur < len(raw) && (raw[cur] == ' ' || raw[cur] == '\t' || raw[cur] == '\n' || raw[cur] == '\r') {
			cur++
		}
		if cur >= len(raw) || raw[cur] != '"' {
			pos = cur
			continue
		}
		strEnd, ok := findJSONStringEnd(raw, cur)
		if !ok {
			pos = cur + 1
			continue
		}
		var chunk string
		if err := json.Unmarshal(raw[cur:strEnd+1], &chunk); err == nil {
			out.WriteString(chunk)
			out.WriteByte('\n')
			found = true
		}
		pos = strEnd + 1
	}
	if !found {
		return raw
	}
	return out.Bytes()
}

func findJSONStringEnd(data []byte, start int) (int, bool) {
	escaped := false
	for i := start + 1; i < len(data); i++ {
		b := data[i]
		if escaped {
			escaped = false
			continue
		}
		if b == '\\' {
			escaped = true
			continue
		}
		if b == '"' {
			return i, true
		}
	}
	return 0, false
}

func preferWatchEntry(candidate, existing WatchEntry) bool {
	return (existing.ThumbnailURL == "" && candidate.ThumbnailURL != "") ||
		(existing.PixeldrainHref == "" && candidate.PixeldrainHref != "")
}

func findEnclosingJSONObject(data []byte, pos int) (start, end int, ok bool) {
	const (
		maxScanBack = 16 << 10
		maxScanFwd  = 32 << 10
	)
	limitBack := pos - maxScanBack
	if limitBack < 0 {
		limitBack = 0
	}
	for i := pos - 1; i >= limitBack; i-- {
		if data[i] != '{' {
			continue
		}
		j, closed := matchClosingBrace(data, i, maxScanFwd)
		if closed && j > pos {
			return i, j, true
		}
	}
	return 0, 0, false
}

func matchClosingBrace(data []byte, start, maxLen int) (int, bool) {
	endLimit := start + maxLen
	if endLimit > len(data) {
		endLimit = len(data)
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < endLimit; i++ {
		b := data[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}
		switch b {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

func parseWatchPartObject(obj []byte, baseURL string) (entries []WatchEntry, slugEntry WatchEntry, ok bool) {
	if bytes.Contains(obj, []byte(`"parts":[`)) || bytes.Contains(obj, []byte(`"parts": [`)) {
		return nil, WatchEntry{}, false
	}

	var (
		slug     string
		stillSrc string
		hrefs    []string
	)
	var part watchPart
	if err := json.Unmarshal(obj, &part); err == nil {
		slug = strings.TrimSpace(part.Slug)
		if len(part.Stills) > 0 {
			stillSrc = strings.TrimSpace(part.Stills[0].Src)
		}
		if part.PixeldrainHref != "" {
			hrefs = append(hrefs, part.PixeldrainHref)
		}
		for _, dl := range part.Downloads {
			if dl.PixeldrainHref != "" {
				hrefs = append(hrefs, dl.PixeldrainHref)
			}
		}
	} else {
		if m := watchSlugRe.FindSubmatch(obj); len(m) == 2 {
			slug = strings.TrimSpace(string(m[1]))
		}
		for _, m := range watchPixeldrainHrefRe.FindAllSubmatch(obj, -1) {
			if len(m) == 2 {
				hrefs = append(hrefs, string(m[1]))
			}
		}
		if m := watchFirstStillSrcRe.FindSubmatch(obj); len(m) == 2 {
			stillSrc = strings.TrimSpace(string(m[1]))
		}
	}

	thumb := normalizeWatchURL(stillSrc, baseURL)

	var firstHref string
	for _, rawHref := range hrefs {
		href := normalizeWatchHref(rawHref)
		if href == "" || href == "$undefined" {
			continue
		}
		if firstHref == "" {
			firstHref = href
		}
		crc := extractCRC32FromHref(href)
		if crc != "" {
			entries = append(entries, WatchEntry{
				Slug:           slug,
				CRC32:          crc,
				ThumbnailURL:   thumb,
				PixeldrainHref: href,
			})
		}
	}

	if slug == "" && len(entries) == 0 {
		return nil, WatchEntry{}, false
	}
	if thumb == "" && firstHref == "" {
		return nil, WatchEntry{}, false
	}
	slugEntry = WatchEntry{
		Slug:           slug,
		CRC32:          extractCRC32FromHref(firstHref),
		ThumbnailURL:   thumb,
		PixeldrainHref: firstHref,
	}
	return entries, slugEntry, true
}

func normalizeWatchHref(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, `\u0026`, "&")
	raw = strings.ReplaceAll(raw, `\/`, "/")
	return html.UnescapeString(raw)
}

func normalizeWatchURL(raw, baseURL string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, `\/`, "/")
	switch {
	case strings.HasPrefix(raw, "http://"), strings.HasPrefix(raw, "https://"):
		return raw
	case strings.HasPrefix(raw, "//"):
		return "https:" + raw
	case strings.HasPrefix(raw, "/"):
		return strings.TrimRight(baseURL, "/") + raw
	default:
		return raw
	}
}

func extractCRC32FromHref(href string) string {
	if href == "" {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	for k, vals := range u.Query() {
		if !strings.EqualFold(k, "crc32") || len(vals) == 0 {
			continue
		}
		c := strings.ToUpper(strings.TrimSpace(vals[0]))
		if watchCRC32HexRe.MatchString(c) {
			return c
		}
	}
	return ""
}

// WatchClient fetches episode thumbnails and resolves Pixeldrain redirect IDs
// from onepace.net/en/watch with atomic disk caching and graceful degradation.
type WatchClient struct {
	BaseURL     string
	WatchURL    string
	CacheDir    string
	HTTPClient  *http.Client
	Logger      *slog.Logger
	MinInterval time.Duration

	mu        sync.Mutex
	loaded    bool
	cache     map[string]string
	limiter   rateLimiter
	warnCount int
}

// NewWatchClient returns a WatchClient configured for onepace.net/en/watch.
func NewWatchClient(watchURL, cacheDir string, logger *slog.Logger) *WatchClient {
	if strings.TrimSpace(watchURL) == "" {
		watchURL = DefaultWatchURL
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &WatchClient{
		BaseURL:     deriveBaseURL(watchURL),
		WatchURL:    watchURL,
		CacheDir:    cacheDir,
		HTTPClient:  &http.Client{Timeout: defaultHTTPTimeout},
		Logger:      logger,
		MinInterval: defaultWatchDelay,
	}
}

func deriveBaseURL(watchURL string) string {
	if u, err := url.Parse(strings.TrimSpace(watchURL)); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return DefaultWatchBaseURL
}

func (c *WatchClient) baseURL() string {
	if b := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/"); b != "" {
		return b
	}
	if w := strings.TrimSpace(c.WatchURL); w != "" {
		return deriveBaseURL(w)
	}
	return DefaultWatchBaseURL
}

func (c *WatchClient) watchURL() string {
	if w := strings.TrimSpace(c.WatchURL); w != "" {
		return w
	}
	return DefaultWatchURL
}

func (c *WatchClient) logger() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.Default()
}

func (c *WatchClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func (c *WatchClient) cachePath() string {
	return filepath.Join(c.CacheDir, "pixeldrain.json")
}

func (c *WatchClient) loadCacheLocked() error {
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
		return fmt.Errorf("read pixeldrain cache: %w", err)
	}
	var parsed map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("parse pixeldrain cache: %w", err)
	}
	for k, v := range parsed {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			c.cache[k] = v
		}
	}
	c.loaded = true
	return nil
}

func (c *WatchClient) saveCacheLocked() error {
	if c.CacheDir == "" {
		return nil
	}
	data, err := json.MarshalIndent(c.cache, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal pixeldrain cache: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(c.cachePath(), data); err != nil {
		return fmt.Errorf("write pixeldrain cache: %w", err)
	}
	return nil
}

// FetchIndex downloads and parses the watch page. On any error or non-200
// response it logs a warning and returns an empty non-nil WatchIndex.
func (c *WatchClient) FetchIndex(ctx context.Context) *WatchIndex {
	watchURL := c.watchURL()
	logger := c.logger()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, watchURL, nil)
	if err != nil {
		logger.Warn("watch page unavailable; continuing without thumbnails/pixeldrain", "url", watchURL, "error", err)
		return NewWatchIndex()
	}
	req.Header.Set("User-Agent", "onepace-debrid/1.0")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		logger.Warn("watch page unavailable; continuing without thumbnails/pixeldrain", "url", watchURL, "error", err)
		return NewWatchIndex()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logger.Warn("watch page unavailable; continuing without thumbnails/pixeldrain", "url", watchURL, "status", resp.StatusCode)
		return NewWatchIndex()
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWatchBodyBytes+1))
	if err != nil {
		logger.Warn("watch page unavailable; continuing without thumbnails/pixeldrain", "url", watchURL, "error", err)
		return NewWatchIndex()
	}
	if len(body) > maxWatchBodyBytes {
		logger.Warn("watch page unavailable; continuing without thumbnails/pixeldrain", "url", watchURL, "error", "response body exceeded size limit")
		return NewWatchIndex()
	}

	return ParseWatchHTML(body, c.baseURL())
}

// ResolvePixeldrainID resolves entry.PixeldrainHref to a Pixeldrain file ID
// without following the redirect or downloading a response body. Successful
// lookups are cached atomically in <CacheDir>/pixeldrain.json; failures are
// never cached and return "".
func (c *WatchClient) ResolvePixeldrainID(ctx context.Context, entry WatchEntry) string {
	crc := strings.ToUpper(strings.TrimSpace(entry.CRC32))
	href := normalizeWatchHref(entry.PixeldrainHref)
	if href == "" && crc == "" {
		return ""
	}
	if crc == "" {
		crc = extractCRC32FromHref(href)
	}

	c.mu.Lock()
	if err := c.loadCacheLocked(); err != nil {
		c.logger().Warn("pixeldrain cache load failed; continuing uncached", "error", err)
		c.cache = make(map[string]string)
		c.loaded = true
	}
	if crc != "" {
		if id, ok := c.cache[crc]; ok && id != "" {
			c.mu.Unlock()
			return id
		}
	}
	if href != "" {
		if id, ok := c.cache[href]; ok && id != "" {
			c.mu.Unlock()
			return id
		}
	}
	c.mu.Unlock()

	if href == "" {
		return ""
	}
	targetURL := normalizeWatchURL(href, c.baseURL())

	if err := c.limiter.wait(ctx, c.MinInterval); err != nil {
		c.logger().Debug("pixeldrain resolve cancelled", "href", href, "error", err)
		return ""
	}

	noRedirect := *c.httpClient()
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	var (
		resp *http.Response
		err  error
	)
	for attempt := 0; attempt <= maxWatchRetries; attempt++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if reqErr != nil {
			c.logResolveFailure(ctx, "pixeldrain request build failed", "status", 0, "slug", entry.Slug, "crc32", crc, "location", "", "error", reqErr)
			return ""
		}
		req.Header.Set("User-Agent", "onepace-debrid/1.0")

		resp, err = noRedirect.Do(req)
		if err != nil {
			c.logResolveFailure(ctx, "pixeldrain redirect request failed", "status", 0, "slug", entry.Slug, "crc32", crc, "location", "", "error", err)
			return ""
		}
		if resp.StatusCode != http.StatusTooManyRequests || attempt == maxWatchRetries {
			break
		}
		wait := parseRetryAfter(resp.Header.Get("Retry-After"))
		resp.Body.Close()
		if err := sleepWithContext(ctx, wait); err != nil {
			c.logger().Debug("pixeldrain retry cancelled", "slug", entry.Slug, "crc32", crc, "error", err)
			return ""
		}
	}
	defer resp.Body.Close()

	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if !isRedirectStatus(resp.StatusCode) {
		c.logResolveFailure(ctx, "pixeldrain redirect returned non-redirect status", "status", resp.StatusCode, "slug", entry.Slug, "crc32", crc, "location", locationHost(loc))
		return ""
	}

	m := pixeldrainLocationRe.FindStringSubmatch(loc)
	if len(m) != 2 {
		c.logResolveFailure(ctx, "pixeldrain redirect location did not match", "status", resp.StatusCode, "slug", entry.Slug, "crc32", crc, "location", locationHost(loc))
		return ""
	}
	id := m[1]

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		c.cache = make(map[string]string)
	}
	if crc != "" {
		c.cache[crc] = id
	}
	c.cache[href] = id
	if err := c.saveCacheLocked(); err != nil {
		c.logger().Warn("pixeldrain cache save failed", "error", err)
	}
	return id
}

func (c *WatchClient) logResolveFailure(ctx context.Context, msg string, args ...any) {
	c.mu.Lock()
	level := slog.LevelDebug
	if c.warnCount < maxWatchResolveWarns {
		c.warnCount++
		level = slog.LevelWarn
	}
	c.mu.Unlock()
	c.logger().Log(ctx, level, msg, args...)
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return defaultRetryAfter
	}
	if secs, err := strconv.Atoi(val); err == nil && secs >= 0 {
		if secs > int(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(val); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	return defaultRetryAfter
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func locationHost(loc string) string {
	if loc == "" {
		return ""
	}
	u, err := url.Parse(loc)
	if err != nil {
		return ""
	}
	return u.Host
}
