package torbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/logging"
)

const (
	// DefaultBaseURL is the TorBox REST v1 API root.
	DefaultBaseURL = "https://api.torbox.app/v1/api"

	defaultTimeout       = 15 * time.Second
	maxResponseBytes     = 16 << 20 // 16 MiB
	checkCachedBatchSize = 100
)

var _ debrid.Provider = (*Client)(nil)

// Client talks to the TorBox REST v1 API.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient returns a TorBox client targeting baseURL (or DefaultBaseURL if empty).
func NewClient(baseURL string) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return &Client{
		BaseURL: base,
		HTTPClient: &http.Client{
			Timeout: defaultTimeout,
		},
	}
}

func (c *Client) Name() string {
	return "torbox"
}

type envelope struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Detail  string          `json:"detail"`
	Data    json.RawMessage `json:"data"`
}

type rawTorrentFile struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"short_name"`
	Size      int64  `json:"size"`
	MimeType  string `json:"mimetype"`
}

type rawTorrent struct {
	ID            int              `json:"id"`
	TorrentID     int              `json:"torrent_id"`
	Hash          string           `json:"hash"`
	Name          string           `json:"name"`
	Size          int64            `json:"size"`
	Progress      float64          `json:"progress"`
	DownloadState string           `json:"download_state"`
	Cached        bool             `json:"cached"`
	Files         []rawTorrentFile `json:"files"`
}

func (r rawTorrent) toInfo() debrid.TorrentInfo {
	id := r.ID
	if id == 0 && r.TorrentID != 0 {
		id = r.TorrentID
	}
	files := make([]debrid.TorrentFile, 0, len(r.Files))
	for _, f := range r.Files {
		name := f.Name
		if strings.TrimSpace(name) == "" {
			name = f.ShortName
		}
		files = append(files, debrid.TorrentFile{
			ID:       f.ID,
			Name:     name,
			Size:     f.Size,
			MimeType: f.MimeType,
		})
	}
	return debrid.TorrentInfo{
		ID:            id,
		Hash:          strings.ToLower(strings.TrimSpace(r.Hash)),
		Name:          r.Name,
		Size:          r.Size,
		Progress:      r.Progress,
		DownloadState: r.DownloadState,
		Cached:        r.Cached,
		Files:         files,
	}
}

func (c *Client) VerifyKey(ctx context.Context, apiKey string) error {
	key, err := requireKey(apiKey)
	if err != nil {
		return err
	}
	req, err := c.newRequest(ctx, "verifykey", http.MethodGet, "/user/me", nil, nil, key)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	_, err = c.doEnvelope(req, "verifykey", key, false, false)
	return err
}

func (c *Client) CheckCached(ctx context.Context, apiKey string, hashes []string) (map[string]debrid.CachedResult, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(hashes))
	unique := make([]string, 0, len(hashes))
	results := make(map[string]debrid.CachedResult, len(hashes))
	for _, h := range hashes {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		unique = append(unique, norm)
		results[norm] = debrid.CachedResult{InfoHash: norm, Cached: false}
	}

	for start := 0; start < len(unique); start += checkCachedBatchSize {
		end := start + checkCachedBatchSize
		if end > len(unique) {
			end = len(unique)
		}
		q := url.Values{}
		q.Set("hash", strings.Join(unique[start:end], ","))
		q.Set("format", "object")
		q.Set("list_files", "true")

		req, err := c.newRequest(ctx, "checkcached", http.MethodGet, "/torrents/checkcached", q, nil, key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)

		data, err := c.doEnvelope(req, "checkcached", key, false, false)
		if err != nil {
			return nil, err
		}

		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) {
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("torbox: checkcached: invalid data payload: %s", scrub(err.Error(), key))
		}
		for k, v := range obj {
			norm := strings.ToLower(strings.TrimSpace(k))
			if _, ok := results[norm]; !ok {
				continue
			}
			vt := bytes.TrimSpace(v)
			cached := len(vt) > 0 && !bytes.Equal(vt, []byte("null"))
			results[norm] = debrid.CachedResult{InfoHash: norm, Cached: cached}
		}
	}

	return results, nil
}

func (c *Client) ListTorrents(ctx context.Context, apiKey string) ([]debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	req, err := c.newRequest(ctx, "listtorrents", http.MethodGet, "/torrents/mylist", nil, nil, key)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)

	data, err := c.doEnvelope(req, "listtorrents", key, false, false)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []debrid.TorrentInfo{}, nil
	}

	var raws []rawTorrent
	if err := json.Unmarshal(trimmed, &raws); err != nil {
		return nil, fmt.Errorf("torbox: listtorrents: invalid data payload: %s", scrub(err.Error(), key))
	}
	out := make([]debrid.TorrentInfo, 0, len(raws))
	for _, r := range raws {
		out = append(out, r.toInfo())
	}
	return out, nil
}

func (c *Client) GetTorrent(ctx context.Context, apiKey string, torrentID int) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("id", strconv.Itoa(torrentID))

	req, err := c.newRequest(ctx, "gettorrent", http.MethodGet, "/torrents/mylist", q, nil, key)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)

	data, err := c.doEnvelope(req, "gettorrent", key, false, false)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("torbox: gettorrent: torrent %d not found", torrentID)
	}

	var raw rawTorrent
	if trimmed[0] == '[' {
		var raws []rawTorrent
		if err := json.Unmarshal(trimmed, &raws); err != nil {
			return nil, fmt.Errorf("torbox: gettorrent: invalid data payload: %s", scrub(err.Error(), key))
		}
		if len(raws) == 0 {
			return nil, fmt.Errorf("torbox: gettorrent: torrent %d not found", torrentID)
		}
		raw = raws[0]
	} else {
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, fmt.Errorf("torbox: gettorrent: invalid data payload: %s", scrub(err.Error(), key))
		}
	}

	if raw.ID == 0 && raw.TorrentID == 0 && strings.TrimSpace(raw.Hash) == "" && strings.TrimSpace(raw.Name) == "" {
		return nil, fmt.Errorf("torbox: gettorrent: torrent %d not found", torrentID)
	}
	info := raw.toInfo()
	return &info, nil
}

func (c *Client) CreateTorrent(ctx context.Context, apiKey string, magnet string, seed debrid.SeedMode, cachedOnly bool) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	if seed != debrid.SeedAuto && seed != debrid.SeedYes && seed != debrid.SeedNo {
		seed = debrid.SeedAuto
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("magnet", magnet); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: encode magnet: %s", scrub(err.Error(), key))
	}
	if err := mw.WriteField("seed", strconv.Itoa(int(seed))); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: encode seed: %s", scrub(err.Error(), key))
	}
	if err := mw.WriteField("add_only_if_cached", strconv.FormatBool(cachedOnly)); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: encode add_only_if_cached: %s", scrub(err.Error(), key))
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: finalize multipart: %s", scrub(err.Error(), key))
	}

	req, err := c.newRequest(ctx, "createtorrent", http.MethodPost, "/torrents/createtorrent", nil, &body, key)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	data, err := c.doEnvelope(req, "createtorrent", key, true, false)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("torbox: createtorrent: empty response data")
	}

	var raw rawTorrent
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: invalid data payload: %s", scrub(err.Error(), key))
	}
	info := raw.toInfo()
	return &info, nil
}

func (c *Client) RequestDownloadLink(ctx context.Context, apiKey string, torrentID int, fileID int, userIP string) (string, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("token", key)
	q.Set("torrent_id", strconv.Itoa(torrentID))
	q.Set("file_id", strconv.Itoa(fileID))
	q.Set("redirect", "false")
	if ip := strings.TrimSpace(userIP); ip != "" {
		q.Set("user_ip", ip)
	}

	req, err := c.newRequest(ctx, "requestdl", http.MethodGet, "/torrents/requestdl", q, nil, key)
	if err != nil {
		return "", err
	}

	// Do not follow redirects on requestdl so token= is never forwarded.
	data, err := c.doEnvelope(req, "requestdl", key, false, true)
	if err != nil {
		return "", err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", fmt.Errorf("torbox: requestdl: empty download link")
	}

	var cdnURL string
	if err := json.Unmarshal(trimmed, &cdnURL); err != nil {
		return "", fmt.Errorf("torbox: requestdl: invalid download link payload: %s", scrub(err.Error(), key))
	}
	cdnURL = strings.TrimSpace(cdnURL)
	u, err := url.Parse(cdnURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("torbox: requestdl: invalid download link URL")
	}
	return cdnURL, nil
}

func (c *Client) baseURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return DefaultBaseURL
	}
	return base
}

func (c *Client) httpClient(noRedirect bool) *http.Client {
	base := c.HTTPClient
	if base == nil {
		base = &http.Client{Timeout: defaultTimeout}
	}
	if !noRedirect {
		return base
	}
	// Shallow copy avoids mutating the caller-owned HTTPClient.
	cp := *base
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cp
}

func (c *Client) newRequest(ctx context.Context, op, method, path string, query url.Values, body io.Reader, apiKey string) (*http.Request, error) {
	endpoint := c.baseURL() + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("torbox: %s: build request: %s", op, scrub(err.Error(), apiKey))
	}
	return req, nil
}

func (c *Client) doEnvelope(req *http.Request, op, apiKey string, mapNotCached, noRedirect bool) (json.RawMessage, error) {
	resp, err := c.httpClient(noRedirect).Do(req)
	if err != nil {
		return nil, wrapNetErr(op, err, apiKey)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, wrapNetErr(op, err, apiKey)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("torbox: %s: response exceeded %d bytes", op, maxResponseBytes)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrRateLimited)
	}

	var env envelope
	decodeErr := json.Unmarshal(body, &env)

	if mapNotCached && (resp.StatusCode == http.StatusNotFound || (decodeErr == nil && strings.EqualFold(strings.TrimSpace(env.Error), "DOWNLOAD_NOT_CACHED"))) {
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrNotCached)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decodeErr == nil {
			if msg := formatEnvError(env); msg != "" {
				return nil, fmt.Errorf("torbox: %s: HTTP %d: %s", op, resp.StatusCode, scrub(msg, apiKey))
			}
		}
		return nil, fmt.Errorf("torbox: %s: HTTP %d", op, resp.StatusCode)
	}

	if decodeErr != nil {
		return nil, fmt.Errorf("torbox: %s: decode response: %s", op, scrub(decodeErr.Error(), apiKey))
	}

	if !env.Success {
		msg := formatEnvError(env)
		if msg == "" {
			msg = "request failed"
		}
		return nil, fmt.Errorf("torbox: %s: %s", op, scrub(msg, apiKey))
	}

	return env.Data, nil
}

func formatEnvError(env envelope) string {
	code := strings.TrimSpace(env.Error)
	detail := strings.TrimSpace(env.Detail)
	switch {
	case code != "" && detail != "":
		return code + ": " + detail
	case code != "":
		return code
	default:
		return detail
	}
}

func requireKey(apiKey string) (string, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return "", debrid.ErrUnauthorized
	}
	return key, nil
}

func wrapNetErr(op string, err error, apiKey string) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("torbox: %s: %w", op, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("torbox: %s: %w", op, context.DeadlineExceeded)
	}
	return fmt.Errorf("torbox: %s: %s", op, scrub(err.Error(), apiKey))
}

func scrub(s, apiKey string) string {
	if apiKey != "" {
		s = strings.ReplaceAll(s, apiKey, "[REDACTED]")
		if esc := url.QueryEscape(apiKey); esc != apiKey {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
		if esc := url.PathEscape(apiKey); esc != apiKey {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
	}
	return logging.RedactAuth(s)
}
