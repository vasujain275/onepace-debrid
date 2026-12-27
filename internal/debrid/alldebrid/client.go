package alldebrid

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
	// DefaultBaseURL is the AllDebrid v4 API root.
	DefaultBaseURL = "https://api.alldebrid.com/v4"

	agentName            = "onepace-debrid"
	defaultTimeout       = debrid.DefaultHTTPTimeout
	maxResponseBytes     = debrid.MaxResponseBytes
	checkCachedBatchSize = 50
	defaultMaxRetries    = 2
)

var _ debrid.Provider = (*Client)(nil)

// Client talks to the AllDebrid v4 API.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient returns an AllDebrid client targeting baseURL (or DefaultBaseURL if empty).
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
	return debrid.ProviderAllDebrid
}

func (c *Client) Code() string {
	return "AD"
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type envelope struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data"`
	Error  *apiError       `json:"error"`
}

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

type rawLink struct {
	Link     string    `json:"link"`
	Filename string    `json:"filename"`
	Size     int64     `json:"size"`
	Files    []rawFile `json:"files"`
}

type rawFile struct {
	Name    string    `json:"n"`
	Size    int64     `json:"s"`
	Link    string    `json:"l"`
	Entries []rawFile `json:"e"`
}

type rawMagnet struct {
	ID         flexID    `json:"id"`
	Filename   string    `json:"filename"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	Hash       string    `json:"hash"`
	Status     string    `json:"status"`
	StatusCode int       `json:"statusCode"`
	Downloaded int64     `json:"downloaded"`
	Ready      bool      `json:"ready"`
	Links      []rawLink `json:"links"`
	Error      *apiError `json:"error"`
}

func (r rawMagnet) toInfo() debrid.TorrentInfo {
	files, _ := r.extractFiles()
	name := strings.TrimSpace(r.Filename)
	if name == "" {
		name = strings.TrimSpace(r.Name)
	}
	status := normalizeStatus(r.Status, r.StatusCode, r.Ready)
	var prog float64
	switch {
	case status == debrid.StatusReady:
		prog = 1.0
	case r.Size > 0 && r.Downloaded > 0:
		prog = float64(r.Downloaded) / float64(r.Size)
		if prog > 1 {
			prog = 1
		}
	}
	return debrid.TorrentInfo{
		ID:            string(r.ID),
		Hash:          strings.ToLower(strings.TrimSpace(r.Hash)),
		Name:          name,
		Size:          r.Size,
		Progress:      prog,
		DownloadState: r.Status,
		Status:        status,
		Cached:        status == debrid.StatusReady || r.Ready,
		Files:         files,
	}
}

func (r rawMagnet) extractFiles() ([]debrid.TorrentFile, map[string]string) {
	files := make([]debrid.TorrentFile, 0, len(r.Links))
	linkByID := make(map[string]string, len(r.Links))

	for i, l := range r.Links {
		link := strings.TrimSpace(l.Link)
		if len(l.Files) > 0 {
			var flat []debrid.TorrentFile
			flattenRawFiles(l.Files, "", link, &flat, linkByID)
			if len(flat) > 0 {
				files = append(files, flat...)
				continue
			}
		}
		id := link
		if id == "" {
			id = strconv.Itoa(i)
		}
		files = append(files, debrid.TorrentFile{
			ID:   id,
			Name: l.Filename,
			Size: l.Size,
		})
		if link != "" {
			linkByID[id] = link
			linkByID[strconv.Itoa(i)] = link
		}
	}
	return files, linkByID
}

func flattenRawFiles(nodes []rawFile, prefix, parentLink string, out *[]debrid.TorrentFile, linkByID map[string]string) {
	for _, n := range nodes {
		name := strings.TrimSpace(n.Name)
		full := name
		if prefix != "" && name != "" {
			full = prefix + "/" + name
		}
		if len(n.Entries) > 0 {
			flattenRawFiles(n.Entries, full, parentLink, out, linkByID)
			continue
		}
		link := strings.TrimSpace(n.Link)
		if link == "" {
			link = parentLink
		}
		id := link
		if id == "" {
			id = strconv.Itoa(len(*out))
		}
		*out = append(*out, debrid.TorrentFile{
			ID:   id,
			Name: full,
			Size: n.Size,
		})
		if link != "" {
			linkByID[id] = link
			linkByID[strconv.Itoa(len(*out)-1)] = link
		}
	}
}

func normalizeStatus(status string, statusCode int, ready bool) debrid.TorrentStatus {
	if ready || statusCode == 4 {
		return debrid.StatusReady
	}
	if statusCode >= 5 {
		return debrid.StatusError
	}
	s := strings.ToLower(strings.TrimSpace(status))
	switch s {
	case "ready":
		return debrid.StatusReady
	case "error", "failed", "expired":
		return debrid.StatusError
	case "":
		if statusCode >= 0 && statusCode <= 3 {
			return debrid.StatusUnknown
		}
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
	_, err = c.doEnvelope(ctx, "verifykey", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "verifykey", http.MethodGet, "/user", nil, nil, key)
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
		for _, h := range unique[start:end] {
			q.Add("magnets[]", h)
		}

		data, err := c.doEnvelope(ctx, "checkcached", key, false, func() (*http.Request, error) {
			return c.newRequest(ctx, "checkcached", http.MethodGet, "/magnet/instant", q, nil, key)
		})
		if err != nil {
			return nil, err
		}

		var payload struct {
			Magnets []struct {
				Hash    string `json:"hash"`
				Magnet  string `json:"magnet"`
				Instant bool   `json:"instant"`
			} `json:"magnets"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(data), &payload); err != nil {
			return nil, fmt.Errorf("alldebrid: checkcached: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		for _, m := range payload.Magnets {
			h := strings.ToLower(strings.TrimSpace(m.Hash))
			if h == "" {
				h = strings.ToLower(strings.TrimSpace(m.Magnet))
			}
			if _, ok := results[h]; ok {
				results[h] = debrid.CachedResult{InfoHash: h, Cached: m.Instant}
			}
		}
	}

	return results, nil
}

func (c *Client) ListTorrents(ctx context.Context, apiKey string) ([]debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	data, err := c.doEnvelope(ctx, "listtorrents", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "listtorrents", http.MethodGet, "/magnet/status", nil, nil, key)
	})
	if err != nil {
		return nil, err
	}

	var payload struct {
		Magnets []rawMagnet `json:"magnets"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &payload); err != nil {
		return nil, fmt.Errorf("alldebrid: listtorrents: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	out := make([]debrid.TorrentInfo, 0, len(payload.Magnets))
	for _, m := range payload.Magnets {
		out = append(out, m.toInfo())
	}
	return out, nil
}

func (c *Client) GetTorrent(ctx context.Context, apiKey string, torrentID string) (*debrid.TorrentInfo, error) {
	raw, err := c.getRawMagnet(ctx, apiKey, torrentID)
	if err != nil {
		return nil, err
	}
	info := raw.toInfo()
	return &info, nil
}

func (c *Client) getRawMagnet(ctx context.Context, apiKey, torrentID string) (*rawMagnet, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(torrentID)
	if tid == "" {
		return nil, fmt.Errorf("alldebrid: gettorrent: empty torrent id")
	}

	q := url.Values{}
	q.Set("id", tid)

	data, err := c.doEnvelope(ctx, "gettorrent", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "gettorrent", http.MethodGet, "/magnet/status", q, nil, key)
	})
	if err != nil {
		return nil, err
	}

	var payload struct {
		Magnets json.RawMessage `json:"magnets"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &payload); err != nil {
		return nil, fmt.Errorf("alldebrid: gettorrent: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}

	rawJSON := bytes.TrimSpace(payload.Magnets)
	if len(rawJSON) == 0 || bytes.Equal(rawJSON, []byte("null")) {
		return nil, fmt.Errorf("alldebrid: gettorrent: torrent %s not found", tid)
	}

	var m rawMagnet
	if rawJSON[0] == '[' {
		var list []rawMagnet
		if err := json.Unmarshal(rawJSON, &list); err != nil {
			return nil, fmt.Errorf("alldebrid: gettorrent: invalid list payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		if len(list) == 0 {
			return nil, fmt.Errorf("alldebrid: gettorrent: torrent %s not found", tid)
		}
		m = list[0]
	} else {
		if err := json.Unmarshal(rawJSON, &m); err != nil {
			return nil, fmt.Errorf("alldebrid: gettorrent: invalid object payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
	}
	if string(m.ID) == "" && strings.TrimSpace(m.Hash) == "" {
		return nil, fmt.Errorf("alldebrid: gettorrent: torrent %s not found", tid)
	}
	return &m, nil
}

func (c *Client) CreateTorrent(ctx context.Context, apiKey string, magnet string, _ debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	form := url.Values{}
	form.Add("magnets[]", magnet)
	encoded := form.Encode()

	data, err := c.doEnvelope(ctx, "createtorrent", key, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "createtorrent", http.MethodPost, "/magnet/upload", nil, strings.NewReader(encoded), key)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	if err != nil {
		return nil, err
	}

	var payload struct {
		Magnets []rawMagnet `json:"magnets"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &payload); err != nil {
		return nil, fmt.Errorf("alldebrid: createtorrent: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if len(payload.Magnets) == 0 {
		return nil, fmt.Errorf("alldebrid: createtorrent: empty magnets response")
	}

	m := payload.Magnets[0]
	if m.Error != nil {
		return nil, mapAPIError("createtorrent", m.Error, key)
	}
	if strings.TrimSpace(string(m.ID)) == "" {
		return nil, fmt.Errorf("alldebrid: createtorrent: empty torrent id")
	}
	if m.Ready {
		m.StatusCode = 4
		if m.Status == "" {
			m.Status = "Ready"
		}
	}
	info := m.toInfo()
	if info.Status == debrid.StatusUnknown {
		info.Status = debrid.StatusDownloading
	}
	return &info, nil
}

// SelectFiles is a no-op on AllDebrid.
func (c *Client) SelectFiles(_ context.Context, apiKey string, _ string, _ []string) error {
	_, err := requireKey(apiKey)
	return err
}

func (c *Client) RequestDownloadLink(ctx context.Context, apiKey string, torrentID string, fileID string, _ string) (string, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return "", err
	}
	fid := strings.TrimSpace(fileID)
	if fid == "" {
		return "", debrid.ErrFileNotFound
	}

	targetLink := fid
	if !strings.HasPrefix(fid, "http://") && !strings.HasPrefix(fid, "https://") {
		raw, err := c.getRawMagnet(ctx, key, torrentID)
		if err != nil {
			return "", err
		}
		_, linkByID := raw.extractFiles()
		resolved, ok := linkByID[fid]
		if !ok || resolved == "" {
			return "", debrid.ErrFileNotFound
		}
		targetLink = resolved
	}

	q := url.Values{}
	q.Set("link", targetLink)

	data, err := c.doEnvelope(ctx, "requestdl", key, true, func() (*http.Request, error) {
		return c.newRequest(ctx, "requestdl", http.MethodGet, "/link/unlock", q, nil, key)
	})
	if err != nil {
		return "", err
	}

	var payload struct {
		Link string `json:"link"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &payload); err != nil {
		return "", fmt.Errorf("alldebrid: requestdl: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	dlURL := strings.TrimSpace(payload.Link)
	if err := debrid.ValidateDownloadURL(dlURL); err != nil {
		return "", fmt.Errorf("alldebrid: requestdl: %w", err)
	}
	return dlURL, nil
}

func (c *Client) baseURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return DefaultBaseURL
	}
	return base
}

func (c *Client) newRequest(ctx context.Context, op, method, path string, query url.Values, body io.Reader, apiKey string) (*http.Request, error) {
	q := url.Values{}
	for k, vals := range query {
		q[k] = append([]string(nil), vals...)
	}
	q.Set("agent", agentName)

	endpoint := c.baseURL() + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("alldebrid: %s: build request: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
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
			return nil, fmt.Errorf("alldebrid: %s: %s", op, err.Error())
		}
		return nil, wrapNetErr(op, err, apiKey)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("alldebrid: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("alldebrid: %s: %w", op, debrid.ErrRateLimited)
	case 509:
		return nil, fmt.Errorf("alldebrid: %s: %w", op, debrid.ErrQuotaExceeded)
	}

	var env envelope
	decodeErr := json.Unmarshal(body, &env)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decodeErr == nil && env.Error != nil {
			return nil, mapAPIError(op, env.Error, apiKey)
		}
		return nil, fmt.Errorf("alldebrid: %s: HTTP %d", op, resp.StatusCode)
	}

	if decodeErr != nil {
		return nil, fmt.Errorf("alldebrid: %s: decode response: %s", op, debrid.ScrubSecret(decodeErr.Error(), apiKey))
	}

	if !strings.EqualFold(strings.TrimSpace(env.Status), "success") {
		return nil, mapAPIError(op, env.Error, apiKey)
	}

	return env.Data, nil
}

func mapAPIError(op string, ae *apiError, apiKey string) error {
	if ae == nil {
		return fmt.Errorf("alldebrid: %s: request failed", op)
	}
	code := strings.ToUpper(strings.TrimSpace(ae.Code))
	switch code {
	case "AUTH_BAD_APIKEY", "AUTH_MISSING_APIKEY", "AUTH_USER_BANNED", "AUTH_BLOCKED":
		return fmt.Errorf("alldebrid: %s: %w", op, debrid.ErrUnauthorized)
	case "LIMIT_EXCEEDED", "MAGNET_TOO_MANY", "NO_SERVER":
		return fmt.Errorf("alldebrid: %s: %w", op, debrid.ErrQuotaExceeded)
	case "RATE_LIMIT":
		return fmt.Errorf("alldebrid: %s: %w", op, debrid.ErrRateLimited)
	}
	msg := strings.TrimSpace(ae.Message)
	if msg == "" {
		msg = code
	}
	if msg == "" {
		msg = "request failed"
	}
	return fmt.Errorf("alldebrid: %s: %s", op, debrid.ScrubSecret(msg, apiKey))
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
		return fmt.Errorf("alldebrid: %s: %w", op, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("alldebrid: %s: %w", op, context.DeadlineExceeded)
	}
	return fmt.Errorf("alldebrid: %s: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
}
