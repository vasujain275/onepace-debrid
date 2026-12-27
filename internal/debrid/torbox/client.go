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

	"github.com/vasujain275/onepace-debrid/internal/debrid"
)

const (
	// DefaultBaseURL is the TorBox REST v1 API root.
	DefaultBaseURL = "https://api.torbox.app/v1/api"

	defaultTimeout       = debrid.DefaultHTTPTimeout
	maxResponseBytes     = debrid.MaxResponseBytes
	checkCachedBatchSize = 100
	defaultMaxRetries    = 2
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
		BaseURL:    base,
		HTTPClient: debrid.NewHTTPClient(defaultTimeout, false),
	}
}

func (c *Client) Name() string {
	return debrid.ProviderTorBox
}

func (c *Client) Code() string {
	return "TB"
}

type envelope struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Detail  string          `json:"detail"`
	Data    json.RawMessage `json:"data"`
}

// flexID unmarshals either a JSON number or a JSON string into a string ID.
type flexID string

func (f *flexID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = flexID(strings.TrimSpace(s))
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(trimmed, &num); err != nil {
		return err
	}
	*f = flexID(num.String())
	return nil
}

type rawTorrentFile struct {
	ID        flexID `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"short_name"`
	Size      int64  `json:"size"`
	MimeType  string `json:"mimetype"`
}

type rawTorrent struct {
	ID            flexID           `json:"id"`
	TorrentID     flexID           `json:"torrent_id"`
	Hash          string           `json:"hash"`
	Name          string           `json:"name"`
	Size          int64            `json:"size"`
	Progress      float64          `json:"progress"`
	DownloadState string           `json:"download_state"`
	Cached        bool             `json:"cached"`
	Files         []rawTorrentFile `json:"files"`
}

func (r rawTorrent) toInfo() debrid.TorrentInfo {
	id := string(r.ID)
	if (id == "" || id == "0") && string(r.TorrentID) != "" && string(r.TorrentID) != "0" {
		id = string(r.TorrentID)
	}
	if id == "0" {
		id = ""
	}
	files := make([]debrid.TorrentFile, 0, len(r.Files))
	for _, f := range r.Files {
		name := f.Name
		if strings.TrimSpace(name) == "" {
			name = f.ShortName
		}
		files = append(files, debrid.TorrentFile{
			ID:       string(f.ID),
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
		Status:        normalizeStatus(r.DownloadState, r.Progress, r.Cached),
		Cached:        r.Cached,
		Files:         files,
	}
}

func normalizeStatus(state string, progress float64, cached bool) debrid.TorrentStatus {
	s := strings.ToLower(strings.TrimSpace(state))
	switch s {
	case "error", "failed", "dead":
		return debrid.StatusError
	case "completed", "cached", "seeding", "uploading", "paused":
		if progress >= 1 || s == "cached" || cached {
			return debrid.StatusReady
		}
		return debrid.StatusDownloading
	case "":
		if progress >= 1 || cached {
			return debrid.StatusReady
		}
		return debrid.StatusUnknown
	default:
		if progress >= 1 {
			return debrid.StatusReady
		}
		return debrid.StatusDownloading
	}
}

func (c *Client) VerifyKey(ctx context.Context, apiKey string) error {
	key, err := requireKey(apiKey)
	if err != nil {
		return err
	}
	_, err = c.doEnvelope(ctx, "verifykey", key, false, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "verifykey", http.MethodGet, "/user/me", nil, nil, key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		return req, nil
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
		q.Set("hash", strings.Join(unique[start:end], ","))
		q.Set("format", "object")
		q.Set("list_files", "true")

		data, err := c.doEnvelope(ctx, "checkcached", key, false, false, func() (*http.Request, error) {
			req, err := c.newRequest(ctx, "checkcached", http.MethodGet, "/torrents/checkcached", q, nil, key)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+key)
			return req, nil
		})
		if err != nil {
			return nil, err
		}

		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) {
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("torbox: checkcached: invalid data payload: %s", debrid.ScrubSecret(err.Error(), key))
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

	data, err := c.doEnvelope(ctx, "listtorrents", key, false, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "listtorrents", http.MethodGet, "/torrents/mylist", nil, nil, key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		return req, nil
	})
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []debrid.TorrentInfo{}, nil
	}

	var raws []rawTorrent
	if err := json.Unmarshal(trimmed, &raws); err != nil {
		return nil, fmt.Errorf("torbox: listtorrents: invalid data payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	out := make([]debrid.TorrentInfo, 0, len(raws))
	for _, r := range raws {
		out = append(out, r.toInfo())
	}
	return out, nil
}

func (c *Client) GetTorrent(ctx context.Context, apiKey string, torrentID string) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(torrentID)
	if tid == "" {
		return nil, fmt.Errorf("torbox: gettorrent: empty torrent id")
	}

	q := url.Values{}
	q.Set("id", tid)

	data, err := c.doEnvelope(ctx, "gettorrent", key, false, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "gettorrent", http.MethodGet, "/torrents/mylist", q, nil, key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		return req, nil
	})
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("torbox: gettorrent: torrent %s not found", tid)
	}

	var raw rawTorrent
	if trimmed[0] == '[' {
		var raws []rawTorrent
		if err := json.Unmarshal(trimmed, &raws); err != nil {
			return nil, fmt.Errorf("torbox: gettorrent: invalid data payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		if len(raws) == 0 {
			return nil, fmt.Errorf("torbox: gettorrent: torrent %s not found", tid)
		}
		raw = raws[0]
	} else {
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, fmt.Errorf("torbox: gettorrent: invalid data payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
	}

	info := raw.toInfo()
	if info.ID == "" && info.Hash == "" && strings.TrimSpace(info.Name) == "" {
		return nil, fmt.Errorf("torbox: gettorrent: torrent %s not found", tid)
	}
	return &info, nil
}

func (c *Client) CreateTorrent(ctx context.Context, apiKey string, magnet string, opts debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	seed := opts.Seed
	if seed != debrid.SeedAuto && seed != debrid.SeedYes && seed != debrid.SeedNo {
		seed = debrid.SeedAuto
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("magnet", magnet); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: encode magnet: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if err := mw.WriteField("seed", strconv.Itoa(int(seed))); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: encode seed: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if err := mw.WriteField("add_only_if_cached", strconv.FormatBool(opts.CachedOnly)); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: encode add_only_if_cached: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: finalize multipart: %s", debrid.ScrubSecret(err.Error(), key))
	}

	contentType := mw.FormDataContentType()
	payloadBytes := body.Bytes()

	data, err := c.doEnvelope(ctx, "createtorrent", key, true, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "createtorrent", http.MethodPost, "/torrents/createtorrent", nil, bytes.NewReader(payloadBytes), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", contentType)
		return req, nil
	})
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("torbox: createtorrent: empty response data")
	}

	var raw rawTorrent
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("torbox: createtorrent: invalid data payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	info := raw.toInfo()
	return &info, nil
}

// SelectFiles is a no-op on TorBox because TorBox exposes all torrent files directly.
func (c *Client) SelectFiles(_ context.Context, apiKey string, _ string, _ []string) error {
	_, err := requireKey(apiKey)
	return err
}

func (c *Client) RequestDownloadLink(ctx context.Context, apiKey string, torrentID string, fileID string, userIP string) (string, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return "", err
	}
	tid := strings.TrimSpace(torrentID)
	fid := strings.TrimSpace(fileID)
	if tid == "" || fid == "" {
		return "", fmt.Errorf("torbox: requestdl: missing torrent or file id")
	}

	q := url.Values{}
	q.Set("token", key)
	q.Set("torrent_id", tid)
	q.Set("file_id", fid)
	q.Set("redirect", "false")
	if ip := strings.TrimSpace(userIP); ip != "" {
		q.Set("user_ip", ip)
	}

	// Do not follow redirects on requestdl so token= is never forwarded.
	data, err := c.doEnvelope(ctx, "requestdl", key, false, true, func() (*http.Request, error) {
		return c.newRequest(ctx, "requestdl", http.MethodGet, "/torrents/requestdl", q, nil, key)
	})
	if err != nil {
		return "", err
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", fmt.Errorf("torbox: requestdl: empty download link")
	}

	var cdnURL string
	if err := json.Unmarshal(trimmed, &cdnURL); err != nil {
		return "", fmt.Errorf("torbox: requestdl: invalid download link payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	cdnURL = strings.TrimSpace(cdnURL)
	if err := debrid.ValidateDownloadURL(cdnURL); err != nil {
		return "", fmt.Errorf("torbox: requestdl: %w", err)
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

func (c *Client) newRequest(ctx context.Context, op, method, path string, query url.Values, body io.Reader, apiKey string) (*http.Request, error) {
	endpoint := c.baseURL() + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("torbox: %s: build request: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
	}
	return req, nil
}

func (c *Client) doEnvelope(ctx context.Context, op, apiKey string, mapNotCached, noRedirect bool, reqBuilder func() (*http.Request, error)) (json.RawMessage, error) {
	client := debrid.ClientWithRedirectPolicy(c.HTTPClient, noRedirect)
	resp, err := debrid.DoWithRetry(ctx, client, reqBuilder, defaultMaxRetries)
	if err != nil {
		return nil, wrapNetErr(op, err, apiKey)
	}
	defer resp.Body.Close()

	body, err := debrid.ReadBodyLimited(resp.Body, maxResponseBytes)
	if err != nil {
		if strings.Contains(err.Error(), "exceeded") {
			return nil, fmt.Errorf("torbox: %s: %s", op, err.Error())
		}
		return nil, wrapNetErr(op, err, apiKey)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrRateLimited)
	case 509:
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrQuotaExceeded)
	}

	var env envelope
	decodeErr := json.Unmarshal(body, &env)

	if mapNotCached && (resp.StatusCode == http.StatusNotFound || (decodeErr == nil && strings.EqualFold(strings.TrimSpace(env.Error), "DOWNLOAD_NOT_CACHED"))) {
		return nil, fmt.Errorf("torbox: %s: %w", op, debrid.ErrNotCached)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decodeErr == nil {
			if msg := formatEnvError(env); msg != "" {
				return nil, fmt.Errorf("torbox: %s: HTTP %d: %s", op, resp.StatusCode, debrid.ScrubSecret(msg, apiKey))
			}
		}
		return nil, fmt.Errorf("torbox: %s: HTTP %d", op, resp.StatusCode)
	}

	if decodeErr != nil {
		return nil, fmt.Errorf("torbox: %s: decode response: %s", op, debrid.ScrubSecret(decodeErr.Error(), apiKey))
	}

	if !env.Success {
		msg := formatEnvError(env)
		if msg == "" {
			msg = "request failed"
		}
		return nil, fmt.Errorf("torbox: %s: %s", op, debrid.ScrubSecret(msg, apiKey))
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
	return fmt.Errorf("torbox: %s: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
}
