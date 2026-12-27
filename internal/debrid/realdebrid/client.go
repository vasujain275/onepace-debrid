package realdebrid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/debrid"
)

const (
	// DefaultBaseURL is the Real-Debrid REST v1.0 API root.
	DefaultBaseURL = "https://api.real-debrid.com/rest/1.0"

	defaultTimeout       = debrid.DefaultHTTPTimeout
	maxResponseBytes     = debrid.MaxResponseBytes
	checkCachedBatchSize = 50
	defaultMaxRetries    = 2
)

var _ debrid.Provider = (*Client)(nil)

// Client talks to the Real-Debrid REST v1.0 API.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient returns a Real-Debrid client targeting baseURL (or DefaultBaseURL if empty).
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
	return debrid.ProviderRealDebrid
}

func (c *Client) Code() string {
	return "RD"
}

type apiError struct {
	Error     string `json:"error"`
	ErrorCode int    `json:"error_code"`
}

type rawFile struct {
	ID       int    `json:"id"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Selected int    `json:"selected"`
}

type rawTorrent struct {
	ID       string    `json:"id"`
	Filename string    `json:"filename"`
	Hash     string    `json:"hash"`
	Bytes    int64     `json:"bytes"`
	Progress float64   `json:"progress"`
	Status   string    `json:"status"`
	Files    []rawFile `json:"files"`
	Links    []string  `json:"links"`
}

func (r rawTorrent) toInfo() debrid.TorrentInfo {
	files := make([]debrid.TorrentFile, 0, len(r.Files))
	for _, f := range r.Files {
		name := strings.TrimPrefix(f.Path, "/")
		files = append(files, debrid.TorrentFile{
			ID:   strconv.Itoa(f.ID),
			Name: name,
			Size: f.Bytes,
		})
	}
	prog := r.Progress / 100.0
	if prog < 0 {
		prog = 0
	}
	if prog > 1 {
		prog = 1
	}
	status := normalizeStatus(r.Status)
	return debrid.TorrentInfo{
		ID:            strings.TrimSpace(r.ID),
		Hash:          strings.ToLower(strings.TrimSpace(r.Hash)),
		Name:          r.Filename,
		Size:          r.Bytes,
		Progress:      prog,
		DownloadState: r.Status,
		Status:        status,
		Cached:        status == debrid.StatusReady,
		Files:         files,
	}
}

func normalizeStatus(state string) debrid.TorrentStatus {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "downloaded":
		return debrid.StatusReady
	case "magnet_error", "error", "virus", "dead":
		return debrid.StatusError
	case "":
		return debrid.StatusUnknown
	default:
		return debrid.StatusDownloading
	}
}

func (c *Client) VerifyKey(ctx context.Context, apiKey string) error {
	key, err := requireKey(apiKey)
	if err != nil {
		return err
	}
	_, err = c.doRequest(ctx, "verifykey", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "verifykey", http.MethodGet, "/user", nil, key)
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
		path := "/torrents/instantAvailability/" + strings.Join(unique[start:end], "/")

		body, err := c.doRequestAllowDisabled(ctx, "checkcached", key, func() (*http.Request, error) {
			return c.newRequest(ctx, "checkcached", http.MethodGet, path, nil, key)
		})
		if err != nil {
			return nil, err
		}
		if body == nil {
			// Endpoint disabled/empty on Real-Debrid; treat gracefully as uncached.
			continue
		}

		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) || bytes.Equal(trimmed, []byte("{}")) {
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("realdebrid: checkcached: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		for k, rawHosters := range obj {
			norm := strings.ToLower(strings.TrimSpace(k))
			if _, ok := results[norm]; !ok {
				continue
			}
			results[norm] = debrid.CachedResult{
				InfoHash: norm,
				Cached:   hasInstantVariants(rawHosters),
			}
		}
	}

	return results, nil
}

func hasInstantVariants(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) || bytes.Equal(trimmed, []byte("{}")) {
		return false
	}
	var hosters map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &hosters); err != nil {
		return false
	}
	rdRaw, ok := hosters["rd"]
	if !ok {
		return false
	}
	var variants []map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(rdRaw), &variants); err != nil {
		return false
	}
	for _, v := range variants {
		if len(v) > 0 {
			return true
		}
	}
	return false
}

func (c *Client) ListTorrents(ctx context.Context, apiKey string) ([]debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	body, err := c.doRequest(ctx, "listtorrents", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "listtorrents", http.MethodGet, "/torrents", nil, key)
	})
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []debrid.TorrentInfo{}, nil
	}

	var raws []rawTorrent
	if err := json.Unmarshal(trimmed, &raws); err != nil {
		return nil, fmt.Errorf("realdebrid: listtorrents: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	out := make([]debrid.TorrentInfo, 0, len(raws))
	for _, r := range raws {
		out = append(out, r.toInfo())
	}
	return out, nil
}

func (c *Client) GetTorrent(ctx context.Context, apiKey string, torrentID string) (*debrid.TorrentInfo, error) {
	raw, err := c.getRawTorrent(ctx, apiKey, torrentID)
	if err != nil {
		return nil, err
	}
	info := raw.toInfo()
	return &info, nil
}

func (c *Client) getRawTorrent(ctx context.Context, apiKey, torrentID string) (*rawTorrent, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(torrentID)
	if tid == "" {
		return nil, fmt.Errorf("realdebrid: gettorrent: empty torrent id")
	}

	body, err := c.doRequest(ctx, "gettorrent", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "gettorrent", http.MethodGet, "/torrents/info/"+url.PathEscape(tid), nil, key)
	})
	if err != nil {
		return nil, err
	}

	var raw rawTorrent
	if err := json.Unmarshal(bytes.TrimSpace(body), &raw); err != nil {
		return nil, fmt.Errorf("realdebrid: gettorrent: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if strings.TrimSpace(raw.ID) == "" && strings.TrimSpace(raw.Hash) == "" {
		return nil, fmt.Errorf("realdebrid: gettorrent: torrent %s not found", tid)
	}
	return &raw, nil
}

func (c *Client) CreateTorrent(ctx context.Context, apiKey string, magnet string, _ debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	form := url.Values{}
	form.Set("magnet", magnet)
	encoded := form.Encode()

	body, err := c.doRequest(ctx, "createtorrent", key, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "createtorrent", http.MethodPost, "/torrents/addMagnet", strings.NewReader(encoded), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	if err != nil {
		return nil, err
	}

	var res struct {
		ID  string `json:"id"`
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &res); err != nil {
		return nil, fmt.Errorf("realdebrid: createtorrent: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if strings.TrimSpace(res.ID) == "" {
		return nil, fmt.Errorf("realdebrid: createtorrent: empty torrent id")
	}

	return &debrid.TorrentInfo{
		ID:     strings.TrimSpace(res.ID),
		Hash:   extractBTIH(magnet),
		Status: debrid.StatusDownloading,
	}, nil
}

func (c *Client) SelectFiles(ctx context.Context, apiKey string, torrentID string, fileIDs []string) error {
	key, err := requireKey(apiKey)
	if err != nil {
		return err
	}
	tid := strings.TrimSpace(torrentID)
	if tid == "" {
		return fmt.Errorf("realdebrid: selectfiles: empty torrent id")
	}

	filesVal := "all"
	var clean []string
	for _, id := range fileIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			clean = append(clean, id)
		}
	}
	if len(clean) > 0 {
		filesVal = strings.Join(clean, ",")
	}

	form := url.Values{}
	form.Set("files", filesVal)
	encoded := form.Encode()

	_, err = c.doRequest(ctx, "selectfiles", key, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "selectfiles", http.MethodPost, "/torrents/selectFiles/"+url.PathEscape(tid), strings.NewReader(encoded), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	return err
}

func (c *Client) RequestDownloadLink(ctx context.Context, apiKey string, torrentID string, fileID string, userIP string) (string, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return "", err
	}
	raw, err := c.getRawTorrent(ctx, key, torrentID)
	if err != nil {
		return "", err
	}
	if normalizeStatus(raw.Status) != debrid.StatusReady {
		return "", debrid.ErrNotReady
	}

	hosterLink, ok := matchFileLink(raw, strings.TrimSpace(fileID))
	if !ok {
		return "", debrid.ErrFileNotFound
	}

	form := url.Values{}
	form.Set("link", hosterLink)
	if ip := strings.TrimSpace(userIP); ip != "" {
		form.Set("remote", "0")
	}
	encoded := form.Encode()

	body, err := c.doRequest(ctx, "requestdl", key, true, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "requestdl", http.MethodPost, "/unrestrict/link", strings.NewReader(encoded), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	if err != nil {
		return "", err
	}

	var res struct {
		Download string `json:"download"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &res); err != nil {
		return "", fmt.Errorf("realdebrid: requestdl: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	dlURL := strings.TrimSpace(res.Download)
	if err := debrid.ValidateDownloadURL(dlURL); err != nil {
		return "", fmt.Errorf("realdebrid: requestdl: %w", err)
	}
	return dlURL, nil
}

func matchFileLink(raw *rawTorrent, fileID string) (string, bool) {
	if len(raw.Links) == 0 {
		return "", false
	}

	selectedIdx := 0
	for _, f := range raw.Files {
		if f.Selected != 1 {
			continue
		}
		if strconv.Itoa(f.ID) == fileID {
			if selectedIdx < len(raw.Links) {
				return raw.Links[selectedIdx], true
			}
			return "", false
		}
		selectedIdx++
	}

	if len(raw.Links) == 1 && len(raw.Files) <= 1 {
		return raw.Links[0], true
	}
	return "", false
}

func (c *Client) baseURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return DefaultBaseURL
	}
	return base
}

func (c *Client) newRequest(ctx context.Context, op, method, path string, body io.Reader, apiKey string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, body)
	if err != nil {
		return nil, fmt.Errorf("realdebrid: %s: build request: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return req, nil
}

func (c *Client) doRequest(ctx context.Context, op, apiKey string, noRedirect bool, reqBuilder func() (*http.Request, error)) ([]byte, error) {
	client := debrid.ClientWithRedirectPolicy(c.HTTPClient, noRedirect)
	resp, err := debrid.DoWithRetry(ctx, client, reqBuilder, defaultMaxRetries)
	if err != nil {
		return nil, wrapNetErr(op, err, apiKey)
	}
	defer resp.Body.Close()

	body, err := debrid.ReadBodyLimited(resp.Body, maxResponseBytes)
	if err != nil {
		if strings.Contains(err.Error(), "exceeded") {
			return nil, fmt.Errorf("realdebrid: %s: %s", op, err.Error())
		}
		return nil, wrapNetErr(op, err, apiKey)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrRateLimited)
	case 509:
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrQuotaExceeded)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var ae apiError
		if json.Unmarshal(body, &ae) == nil && strings.TrimSpace(ae.Error) != "" {
			return nil, fmt.Errorf("realdebrid: %s: HTTP %d: %s", op, resp.StatusCode, debrid.ScrubSecret(ae.Error, apiKey))
		}
		return nil, fmt.Errorf("realdebrid: %s: HTTP %d", op, resp.StatusCode)
	}

	return body, nil
}

func (c *Client) doRequestAllowDisabled(ctx context.Context, op, apiKey string, reqBuilder func() (*http.Request, error)) ([]byte, error) {
	client := debrid.ClientWithRedirectPolicy(c.HTTPClient, false)
	resp, err := debrid.DoWithRetry(ctx, client, reqBuilder, defaultMaxRetries)
	if err != nil {
		return nil, wrapNetErr(op, err, apiKey)
	}
	defer resp.Body.Close()

	body, err := debrid.ReadBodyLimited(resp.Body, maxResponseBytes)
	if err != nil {
		if strings.Contains(err.Error(), "exceeded") {
			return nil, fmt.Errorf("realdebrid: %s: %s", op, err.Error())
		}
		return nil, wrapNetErr(op, err, apiKey)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrRateLimited)
	case 509:
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrQuotaExceeded)
	case http.StatusForbidden:
		var ae apiError
		if json.Unmarshal(body, &ae) == nil && (ae.ErrorCode == 37 || strings.Contains(strings.ToLower(ae.Error), "disabled")) {
			return nil, nil
		}
		return nil, fmt.Errorf("realdebrid: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusUnavailableForLegalReasons, http.StatusNotFound:
		return nil, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var ae apiError
		if json.Unmarshal(body, &ae) == nil && strings.TrimSpace(ae.Error) != "" {
			return nil, fmt.Errorf("realdebrid: %s: HTTP %d: %s", op, resp.StatusCode, debrid.ScrubSecret(ae.Error, apiKey))
		}
		return nil, fmt.Errorf("realdebrid: %s: HTTP %d", op, resp.StatusCode)
	}

	return body, nil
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
		return fmt.Errorf("realdebrid: %s: %w", op, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("realdebrid: %s: %w", op, context.DeadlineExceeded)
	}
	return fmt.Errorf("realdebrid: %s: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
}

func extractBTIH(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		lower := strings.ToLower(strings.TrimSpace(xt))
		if strings.HasPrefix(lower, "urn:btih:") {
			return strings.TrimPrefix(lower, "urn:btih:")
		}
	}
	return ""
}
