package debridlink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/debrid"
)

const (
	// DefaultBaseURL is the Debrid-Link v2 API root.
	DefaultBaseURL = "https://debrid-link.com/api/v2"

	defaultTimeout       = debrid.DefaultHTTPTimeout
	maxResponseBytes     = debrid.MaxResponseBytes
	checkCachedBatchSize = 50
	defaultMaxRetries    = 2
)

var _ debrid.Provider = (*Client)(nil)

// Client talks to the Debrid-Link v2 API.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient returns a Debrid-Link client targeting baseURL (or DefaultBaseURL if empty).
func NewClient(baseURL string) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return &Client{
		BaseURL:    base,
		HTTPClient: debrid.NewHTTPClient(defaultTimeout, false),
	}
}

func (c *Client) Name() string {
	return debrid.ProviderDebridLink
}

func (c *Client) Code() string {
	return "DL"
}

type envelope struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Value   json.RawMessage `json:"value"`
}

type rawFile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"downloadUrl"`
}

type rawTorrent struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	HashString      string    `json:"hashString"`
	TotalSize       int64     `json:"totalSize"`
	DownloadPercent float64   `json:"downloadPercent"`
	Status          int       `json:"status"`
	Files           []rawFile `json:"files"`
}

func (r rawTorrent) toInfo() debrid.TorrentInfo {
	files := make([]debrid.TorrentFile, 0, len(r.Files))
	for _, f := range r.Files {
		id := strings.TrimSpace(f.ID)
		if id == "" {
			id = strings.TrimSpace(f.DownloadURL)
		}
		files = append(files, debrid.TorrentFile{
			ID:   id,
			Name: f.Name,
			Size: f.Size,
		})
	}
	prog := r.DownloadPercent / 100.0
	if prog < 0 {
		prog = 0
	}
	if prog > 1 {
		prog = 1
	}
	status := normalizeStatus(r.Status, r.DownloadPercent)
	return debrid.TorrentInfo{
		ID:            strings.TrimSpace(r.ID),
		Hash:          strings.ToLower(strings.TrimSpace(r.HashString)),
		Name:          r.Name,
		Size:          r.TotalSize,
		Progress:      prog,
		DownloadState: fmt.Sprintf("%d", r.Status),
		Status:        status,
		Cached:        status == debrid.StatusReady,
		Files:         files,
	}
}

func normalizeStatus(status int, downloadPercent float64) debrid.TorrentStatus {
	if status < 0 {
		return debrid.StatusError
	}
	if status == 100 || status == 6 || downloadPercent >= 100 {
		return debrid.StatusReady
	}
	if status == 0 && downloadPercent == 0 {
		return debrid.StatusDownloading
	}
	return debrid.StatusDownloading
}

func (c *Client) VerifyKey(ctx context.Context, apiKey string) error {
	key, err := requireKey(apiKey)
	if err != nil {
		return err
	}
	_, err = c.doEnvelope(ctx, "verifykey", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "verifykey", http.MethodGet, "/account/infos", nil, nil, key)
	})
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
		q.Set("url", strings.Join(unique[start:end], ","))

		val, err := c.doEnvelope(ctx, "checkcached", key, false, func() (*http.Request, error) {
			return c.newRequest(ctx, "checkcached", http.MethodGet, "/seedbox/cached", q, nil, key)
		})
		if err != nil {
			return nil, err
		}

		trimmed := bytes.TrimSpace(val)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) || bytes.Equal(trimmed, []byte("{}")) {
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("debridlink: checkcached: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		for k, v := range obj {
			norm := strings.ToLower(strings.TrimSpace(k))
			if _, ok := results[norm]; !ok {
				continue
			}
			vt := bytes.TrimSpace(v)
			cached := len(vt) > 0 && !bytes.Equal(vt, []byte("null")) && !bytes.Equal(vt, []byte("false")) && !bytes.Equal(vt, []byte("[]")) && !bytes.Equal(vt, []byte("{}"))
			results[norm] = debrid.CachedResult{InfoHash: norm, Cached: cached}
		}
	}

	return results, nil
}

func (c *Client) ListTorrents(ctx context.Context, apiKey string) ([]debrid.TorrentInfo, error) {
	raws, err := c.listRawTorrents(ctx, apiKey, "")
	if err != nil {
		return nil, err
	}
	out := make([]debrid.TorrentInfo, 0, len(raws))
	for _, r := range raws {
		out = append(out, r.toInfo())
	}
	return out, nil
}

func (c *Client) listRawTorrents(ctx context.Context, apiKey, ids string) ([]rawTorrent, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	var q url.Values
	if strings.TrimSpace(ids) != "" {
		q = url.Values{}
		q.Set("ids", strings.TrimSpace(ids))
	}
	op := "listtorrents"
	if ids != "" {
		op = "gettorrent"
	}

	val, err := c.doEnvelope(ctx, op, key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, op, http.MethodGet, "/seedbox/list", q, nil, key)
	})
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(val)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []rawTorrent{}, nil
	}

	var raws []rawTorrent
	if err := json.Unmarshal(trimmed, &raws); err != nil {
		return nil, fmt.Errorf("debridlink: %s: invalid payload: %s", op, debrid.ScrubSecret(err.Error(), key))
	}
	return raws, nil
}

func (c *Client) GetTorrent(ctx context.Context, apiKey string, torrentID string) (*debrid.TorrentInfo, error) {
	tid := strings.TrimSpace(torrentID)
	if tid == "" {
		return nil, fmt.Errorf("debridlink: gettorrent: empty torrent id")
	}
	raws, err := c.listRawTorrents(ctx, apiKey, tid)
	if err != nil {
		return nil, err
	}
	for _, r := range raws {
		if strings.TrimSpace(r.ID) == tid {
			info := r.toInfo()
			return &info, nil
		}
	}
	if len(raws) > 0 {
		info := raws[0].toInfo()
		return &info, nil
	}
	return nil, fmt.Errorf("debridlink: gettorrent: torrent %s not found", tid)
}

func (c *Client) CreateTorrent(ctx context.Context, apiKey string, magnet string, _ debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	payloadBytes, err := json.Marshal(struct {
		URL   string `json:"url"`
		Async bool   `json:"async"`
	}{
		URL:   magnet,
		Async: true,
	})
	if err != nil {
		return nil, fmt.Errorf("debridlink: createtorrent: encode body: %s", debrid.ScrubSecret(err.Error(), key))
	}

	val, err := c.doEnvelope(ctx, "createtorrent", key, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "createtorrent", http.MethodPost, "/seedbox/add", nil, bytes.NewReader(payloadBytes), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(val)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("debridlink: createtorrent: empty response value")
	}

	var raw rawTorrent
	if trimmed[0] == '[' {
		var raws []rawTorrent
		if err := json.Unmarshal(trimmed, &raws); err != nil || len(raws) == 0 {
			return nil, fmt.Errorf("debridlink: createtorrent: invalid array response")
		}
		raw = raws[0]
	} else if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("debridlink: createtorrent: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}

	info := raw.toInfo()
	if info.Status == debrid.StatusUnknown {
		info.Status = debrid.StatusDownloading
	}
	return &info, nil
}

// SelectFiles is a no-op on Debrid-Link.
func (c *Client) SelectFiles(_ context.Context, apiKey string, _ string, _ []string) error {
	_, err := requireKey(apiKey)
	return err
}

func (c *Client) RequestDownloadLink(ctx context.Context, apiKey string, torrentID string, fileID string, _ string) (string, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return "", err
	}
	tid := strings.TrimSpace(torrentID)
	fid := strings.TrimSpace(fileID)
	if tid == "" || fid == "" {
		return "", debrid.ErrFileNotFound
	}

	raws, err := c.listRawTorrents(ctx, key, tid)
	if err != nil {
		return "", err
	}
	var matched *rawTorrent
	for i := range raws {
		if strings.TrimSpace(raws[i].ID) == tid {
			matched = &raws[i]
			break
		}
	}
	if matched == nil && len(raws) > 0 {
		matched = &raws[0]
	}
	if matched == nil {
		return "", debrid.ErrFileNotFound
	}

	var targetFile *rawFile
	for i := range matched.Files {
		f := &matched.Files[i]
		if strings.TrimSpace(f.ID) == fid || strings.TrimSpace(f.DownloadURL) == fid {
			targetFile = f
			break
		}
	}
	if targetFile == nil {
		return "", debrid.ErrFileNotFound
	}

	dlURL := strings.TrimSpace(targetFile.DownloadURL)
	if dlURL != "" {
		if err := debrid.ValidateDownloadURL(dlURL); err == nil {
			return dlURL, nil
		}
	}

	// Fallback: unlock via /downloader/add.
	linkToAdd := dlURL
	if linkToAdd == "" {
		linkToAdd = fid
	}
	payloadBytes, err := json.Marshal(struct {
		URL string `json:"url"`
	}{URL: linkToAdd})
	if err != nil {
		return "", fmt.Errorf("debridlink: requestdl: encode body: %s", debrid.ScrubSecret(err.Error(), key))
	}

	val, err := c.doEnvelope(ctx, "requestdl", key, true, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "requestdl", http.MethodPost, "/downloader/add", nil, bytes.NewReader(payloadBytes), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return "", err
	}

	type dlEntry struct {
		DownloadURL string `json:"downloadUrl"`
	}
	trimmed := bytes.TrimSpace(val)
	var outURL string
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var entries []dlEntry
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return "", fmt.Errorf("debridlink: requestdl: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		if len(entries) > 0 {
			outURL = entries[0].DownloadURL
		}
	} else {
		var entry dlEntry
		if err := json.Unmarshal(trimmed, &entry); err != nil {
			return "", fmt.Errorf("debridlink: requestdl: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		outURL = entry.DownloadURL
	}

	outURL = strings.TrimSpace(outURL)
	if err := debrid.ValidateDownloadURL(outURL); err != nil {
		return "", fmt.Errorf("debridlink: requestdl: %w", err)
	}
	return outURL, nil
}

func (c *Client) baseURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return DefaultBaseURL
	}
	return base
}

func (c *Client) newRequest(ctx context.Context, op, method, path string, query url.Values, body io.Reader, apiKey string) (*http.Request, error) {
	endpoint := c.baseURL() + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("debridlink: %s: build request: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return req, nil
}

func (c *Client) doEnvelope(ctx context.Context, op, apiKey string, noRedirect bool, reqBuilder func() (*http.Request, error)) (json.RawMessage, error) {
	client := debrid.ClientWithRedirectPolicy(c.HTTPClient, noRedirect)
	resp, err := debrid.DoWithRetry(ctx, client, reqBuilder, defaultMaxRetries)
	if err != nil {
		return nil, wrapNetErr(op, err, apiKey)
	}
	defer resp.Body.Close()

	body, err := debrid.ReadBodyLimited(resp.Body, maxResponseBytes)
	if err != nil {
		if strings.Contains(err.Error(), "exceeded") {
			return nil, fmt.Errorf("debridlink: %s: %s", op, err.Error())
		}
		return nil, wrapNetErr(op, err, apiKey)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("debridlink: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("debridlink: %s: %w", op, debrid.ErrRateLimited)
	case 509:
		return nil, fmt.Errorf("debridlink: %s: %w", op, debrid.ErrQuotaExceeded)
	}

	var env envelope
	decodeErr := json.Unmarshal(body, &env)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decodeErr == nil && strings.TrimSpace(env.Error) != "" {
			return nil, mapAPIError(op, env.Error, resp.StatusCode, apiKey)
		}
		return nil, fmt.Errorf("debridlink: %s: HTTP %d", op, resp.StatusCode)
	}

	if decodeErr != nil {
		return nil, fmt.Errorf("debridlink: %s: decode response: %s", op, debrid.ScrubSecret(decodeErr.Error(), apiKey))
	}

	if !env.Success {
		return nil, mapAPIError(op, env.Error, resp.StatusCode, apiKey)
	}

	return env.Value, nil
}

func mapAPIError(op, errCode string, status int, apiKey string) error {
	norm := strings.ToLower(strings.TrimSpace(errCode))
	switch norm {
	case "badtoken", "expired_token", "invalid_token", "unauthorized":
		return fmt.Errorf("debridlink: %s: %w", op, debrid.ErrUnauthorized)
	case "maxtorrent", "maxlink", "maxdl", "quota_exceeded":
		return fmt.Errorf("debridlink: %s: %w", op, debrid.ErrQuotaExceeded)
	case "ratelimit":
		return fmt.Errorf("debridlink: %s: %w", op, debrid.ErrRateLimited)
	}
	if errCode == "" {
		return fmt.Errorf("debridlink: %s: HTTP %d", op, status)
	}
	return fmt.Errorf("debridlink: %s: %s", op, debrid.ScrubSecret(errCode, apiKey))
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
		return fmt.Errorf("debridlink: %s: %w", op, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("debridlink: %s: %w", op, context.DeadlineExceeded)
	}
	return fmt.Errorf("debridlink: %s: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
}
