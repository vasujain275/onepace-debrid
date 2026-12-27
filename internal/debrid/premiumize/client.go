package premiumize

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
	// DefaultBaseURL is the Premiumize REST API root.
	DefaultBaseURL = "https://www.premiumize.me/api"

	defaultTimeout       = debrid.DefaultHTTPTimeout
	maxResponseBytes     = debrid.MaxResponseBytes
	checkCachedBatchSize = 50
	defaultMaxRetries    = 2
)

var _ debrid.Provider = (*Client)(nil)

// Client talks to the Premiumize API.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient returns a Premiumize client targeting baseURL (or DefaultBaseURL if empty).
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
	return debrid.ProviderPremiumize
}

func (c *Client) Code() string {
	return "PM"
}

type baseResp struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type rawTransfer struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	FolderID string  `json:"folder_id"`
	FileID   string  `json:"file_id"`
	Src      string  `json:"src"`
}

func (r rawTransfer) toInfo() debrid.TorrentInfo {
	status := normalizeStatus(r.Status)
	prog := r.Progress
	if prog > 1 {
		prog /= 100.0
	}
	if status == debrid.StatusReady && prog == 0 {
		prog = 1.0
	}
	return debrid.TorrentInfo{
		ID:            strings.TrimSpace(r.ID),
		Hash:          extractBTIH(r.Src),
		Name:          r.Name,
		Progress:      prog,
		DownloadState: r.Status,
		Status:        status,
		Cached:        status == debrid.StatusReady,
	}
}

func normalizeStatus(state string) debrid.TorrentStatus {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "finished", "seeding":
		return debrid.StatusReady
	case "error", "timeout", "deleted":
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
		return c.newRequest(ctx, "verifykey", http.MethodGet, "/account/info", nil, nil, key)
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
		batch := unique[start:end]
		q := url.Values{}
		for _, h := range batch {
			q.Add("items[]", h)
		}

		body, err := c.doRequest(ctx, "checkcached", key, false, func() (*http.Request, error) {
			return c.newRequest(ctx, "checkcached", http.MethodGet, "/cache/check", q, nil, key)
		})
		if err != nil {
			return nil, err
		}

		var payload struct {
			Response []bool `json:"response"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil {
			return nil, fmt.Errorf("premiumize: checkcached: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
		}
		for i, cached := range payload.Response {
			if i >= len(batch) {
				break
			}
			results[batch[i]] = debrid.CachedResult{InfoHash: batch[i], Cached: cached}
		}
	}

	return results, nil
}

func (c *Client) ListTorrents(ctx context.Context, apiKey string) ([]debrid.TorrentInfo, error) {
	raws, err := c.listRawTransfers(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	out := make([]debrid.TorrentInfo, 0, len(raws))
	for _, r := range raws {
		out = append(out, r.toInfo())
	}
	return out, nil
}

func (c *Client) listRawTransfers(ctx context.Context, apiKey string) ([]rawTransfer, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	body, err := c.doRequest(ctx, "listtorrents", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "listtorrents", http.MethodGet, "/transfer/list", nil, nil, key)
	})
	if err != nil {
		return nil, err
	}

	var payload struct {
		Transfers []rawTransfer `json:"transfers"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil {
		return nil, fmt.Errorf("premiumize: listtorrents: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	return payload.Transfers, nil
}

func (c *Client) GetTorrent(ctx context.Context, apiKey string, torrentID string) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(torrentID)
	if tid == "" {
		return nil, fmt.Errorf("premiumize: gettorrent: empty torrent id")
	}

	transfers, err := c.listRawTransfers(ctx, key)
	if err != nil {
		return nil, err
	}

	for _, tr := range transfers {
		if strings.TrimSpace(tr.ID) != tid {
			continue
		}
		info := tr.toInfo()
		if info.Status == debrid.StatusReady {
			files, err := c.resolveTransferFiles(ctx, key, tr)
			if err != nil {
				return nil, err
			}
			info.Files = files
		}
		return &info, nil
	}

	// Fallback: allow directdl lookup when torrentID is a magnet or 40-char infohash.
	if src := normalizeDirectSrc(tid); src != "" {
		files, err := c.directDLFiles(ctx, key, src)
		if err != nil {
			return nil, err
		}
		return &debrid.TorrentInfo{
			ID:       tid,
			Hash:     extractBTIH(src),
			Status:   debrid.StatusReady,
			Progress: 1.0,
			Cached:   true,
			Files:    files,
		}, nil
	}

	return nil, fmt.Errorf("premiumize: gettorrent: torrent %s not found", tid)
}

func (c *Client) resolveTransferFiles(ctx context.Context, key string, tr rawTransfer) ([]debrid.TorrentFile, error) {
	if strings.TrimSpace(tr.FolderID) != "" {
		items, err := c.listFolder(ctx, key, tr.FolderID)
		if err == nil && len(items) > 0 {
			files := make([]debrid.TorrentFile, 0, len(items))
			for _, it := range items {
				id := strings.TrimSpace(it.Link)
				if id == "" {
					id = strings.TrimSpace(it.ID)
				}
				files = append(files, debrid.TorrentFile{
					ID:       id,
					Name:     it.Name,
					Size:     it.Size,
					MimeType: it.MimeType,
				})
			}
			return files, nil
		}
	}

	if strings.TrimSpace(tr.FileID) != "" {
		item, err := c.itemDetails(ctx, key, tr.FileID)
		if err == nil {
			id := strings.TrimSpace(item.Link)
			if id == "" {
				id = strings.TrimSpace(tr.FileID)
			}
			name := item.Name
			if name == "" {
				name = tr.Name
			}
			return []debrid.TorrentFile{{
				ID:       id,
				Name:     name,
				Size:     item.Size,
				MimeType: item.MimeType,
			}}, nil
		}
		return []debrid.TorrentFile{{
			ID:   strings.TrimSpace(tr.FileID),
			Name: tr.Name,
		}}, nil
	}

	if src := strings.TrimSpace(tr.Src); src != "" {
		return c.directDLFiles(ctx, key, src)
	}
	return nil, nil
}

type folderItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type"`
	Link     string `json:"link"`
}

func (c *Client) listFolder(ctx context.Context, key, folderID string) ([]folderItem, error) {
	q := url.Values{}
	q.Set("id", strings.TrimSpace(folderID))

	body, err := c.doRequest(ctx, "folderlist", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "folderlist", http.MethodGet, "/folder/list", q, nil, key)
	})
	if err != nil {
		return nil, err
	}

	var payload struct {
		Content []folderItem `json:"content"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil {
		return nil, fmt.Errorf("premiumize: folderlist: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	var out []folderItem
	for _, it := range payload.Content {
		if strings.EqualFold(it.Type, "folder") && strings.TrimSpace(it.ID) != "" {
			sub, err := c.listFolder(ctx, key, it.ID)
			if err == nil {
				for _, s := range sub {
					if it.Name != "" && s.Name != "" {
						s.Name = it.Name + "/" + s.Name
					}
					out = append(out, s)
				}
			}
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

func (c *Client) itemDetails(ctx context.Context, key, itemID string) (folderItem, error) {
	q := url.Values{}
	q.Set("id", strings.TrimSpace(itemID))

	body, err := c.doRequest(ctx, "itemdetails", key, false, func() (*http.Request, error) {
		return c.newRequest(ctx, "itemdetails", http.MethodGet, "/item/details", q, nil, key)
	})
	if err != nil {
		return folderItem{}, err
	}

	var item folderItem
	if err := json.Unmarshal(bytes.TrimSpace(body), &item); err != nil {
		return folderItem{}, fmt.Errorf("premiumize: itemdetails: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	return item, nil
}

type directDLItem struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Link string `json:"link"`
}

func (c *Client) directDL(ctx context.Context, key, src string) ([]directDLItem, error) {
	form := url.Values{}
	form.Set("src", src)
	encoded := form.Encode()

	body, err := c.doRequest(ctx, "directdl", key, true, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "directdl", http.MethodPost, "/transfer/directdl", nil, strings.NewReader(encoded), key)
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
		Content []directDLItem `json:"content"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil {
		return nil, fmt.Errorf("premiumize: directdl: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	return payload.Content, nil
}

func (c *Client) directDLFiles(ctx context.Context, key, src string) ([]debrid.TorrentFile, error) {
	content, err := c.directDL(ctx, key, src)
	if err != nil {
		return nil, err
	}
	files := make([]debrid.TorrentFile, 0, len(content))
	for _, it := range content {
		id := strings.TrimSpace(it.Link)
		if id == "" {
			id = strings.TrimSpace(it.Path)
		}
		files = append(files, debrid.TorrentFile{
			ID:   id,
			Name: strings.TrimPrefix(it.Path, "/"),
			Size: it.Size,
		})
	}
	return files, nil
}

func (c *Client) CreateTorrent(ctx context.Context, apiKey string, magnet string, _ debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	key, err := requireKey(apiKey)
	if err != nil {
		return nil, err
	}

	form := url.Values{}
	form.Set("src", magnet)
	encoded := form.Encode()

	body, err := c.doRequest(ctx, "createtorrent", key, false, func() (*http.Request, error) {
		req, err := c.newRequest(ctx, "createtorrent", http.MethodPost, "/transfer/create", nil, strings.NewReader(encoded), key)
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
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &res); err != nil {
		return nil, fmt.Errorf("premiumize: createtorrent: invalid payload: %s", debrid.ScrubSecret(err.Error(), key))
	}
	if strings.TrimSpace(res.ID) == "" {
		return nil, fmt.Errorf("premiumize: createtorrent: empty transfer id")
	}

	return &debrid.TorrentInfo{
		ID:     strings.TrimSpace(res.ID),
		Hash:   extractBTIH(magnet),
		Name:   res.Name,
		Status: debrid.StatusDownloading,
	}, nil
}

// SelectFiles is a no-op on Premiumize.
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

	if strings.HasPrefix(fid, "http://") || strings.HasPrefix(fid, "https://") {
		if err := debrid.ValidateDownloadURL(fid); err != nil {
			return "", fmt.Errorf("premiumize: requestdl: %w", err)
		}
		return fid, nil
	}

	tid := strings.TrimSpace(torrentID)
	if tid != "" {
		if src := normalizeDirectSrc(tid); src != "" {
			items, err := c.directDL(ctx, key, src)
			if err != nil {
				return "", err
			}
			for _, it := range items {
				if strings.TrimSpace(it.Link) == fid || strings.TrimPrefix(it.Path, "/") == strings.TrimPrefix(fid, "/") {
					if err := debrid.ValidateDownloadURL(it.Link); err != nil {
						return "", fmt.Errorf("premiumize: requestdl: %w", err)
					}
					return strings.TrimSpace(it.Link), nil
				}
			}
			if len(items) == 1 && items[0].Link != "" {
				if err := debrid.ValidateDownloadURL(items[0].Link); err == nil {
					return strings.TrimSpace(items[0].Link), nil
				}
			}
			return "", debrid.ErrFileNotFound
		}

		transfers, err := c.listRawTransfers(ctx, key)
		if err != nil {
			return "", err
		}
		for _, tr := range transfers {
			if strings.TrimSpace(tr.ID) != tid {
				continue
			}
			if tr.FolderID != "" {
				items, err := c.listFolder(ctx, key, tr.FolderID)
				if err != nil {
					return "", err
				}
				for _, it := range items {
					if it.ID == fid || it.Name == fid {
						if strings.TrimSpace(it.Link) != "" {
							if err := debrid.ValidateDownloadURL(it.Link); err != nil {
								return "", fmt.Errorf("premiumize: requestdl: %w", err)
							}
							return strings.TrimSpace(it.Link), nil
						}
					}
				}
			}
			if tr.Src != "" {
				items, err := c.directDL(ctx, key, tr.Src)
				if err != nil {
					return "", err
				}
				for _, it := range items {
					if strings.TrimSpace(it.Link) == fid || strings.TrimPrefix(it.Path, "/") == strings.TrimPrefix(fid, "/") {
						if err := debrid.ValidateDownloadURL(it.Link); err != nil {
							return "", fmt.Errorf("premiumize: requestdl: %w", err)
						}
						return strings.TrimSpace(it.Link), nil
					}
				}
			}
			break
		}
	}

	item, err := c.itemDetails(ctx, key, fid)
	if err != nil {
		return "", err
	}
	dlURL := strings.TrimSpace(item.Link)
	if err := debrid.ValidateDownloadURL(dlURL); err != nil {
		return "", fmt.Errorf("premiumize: requestdl: %w", err)
	}
	return dlURL, nil
}

func normalizeDirectSrc(v string) string {
	v = strings.TrimSpace(v)
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "magnet:") {
		return v
	}
	if len(lower) == 40 && isHex(lower) {
		return "magnet:?xt=urn:btih:" + lower
	}
	return ""
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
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
		return nil, fmt.Errorf("premiumize: %s: build request: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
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
			return nil, fmt.Errorf("premiumize: %s: %s", op, err.Error())
		}
		return nil, wrapNetErr(op, err, apiKey)
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("premiumize: %s: %w", op, debrid.ErrUnauthorized)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("premiumize: %s: %w", op, debrid.ErrRateLimited)
	case 509:
		return nil, fmt.Errorf("premiumize: %s: %w", op, debrid.ErrQuotaExceeded)
	}

	var base baseResp
	decodeErr := json.Unmarshal(body, &base)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decodeErr == nil && strings.TrimSpace(base.Message) != "" {
			return nil, fmt.Errorf("premiumize: %s: HTTP %d: %s", op, resp.StatusCode, debrid.ScrubSecret(base.Message, apiKey))
		}
		return nil, fmt.Errorf("premiumize: %s: HTTP %d", op, resp.StatusCode)
	}

	if decodeErr != nil {
		return nil, fmt.Errorf("premiumize: %s: decode response: %s", op, debrid.ScrubSecret(decodeErr.Error(), apiKey))
	}

	if !strings.EqualFold(strings.TrimSpace(base.Status), "success") {
		msg := strings.TrimSpace(base.Message)
		lower := strings.ToLower(msg)
		switch {
		case strings.Contains(lower, "not logged in"), strings.Contains(lower, "auth"), strings.Contains(lower, "invalid api"):
			return nil, fmt.Errorf("premiumize: %s: %w", op, debrid.ErrUnauthorized)
		case strings.Contains(lower, "fair use"), strings.Contains(lower, "limit"), strings.Contains(lower, "quota"):
			return nil, fmt.Errorf("premiumize: %s: %w", op, debrid.ErrQuotaExceeded)
		}
		if msg == "" {
			msg = "request failed"
		}
		return nil, fmt.Errorf("premiumize: %s: %s", op, debrid.ScrubSecret(msg, apiKey))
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
		return fmt.Errorf("premiumize: %s: %w", op, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("premiumize: %s: %w", op, context.DeadlineExceeded)
	}
	return fmt.Errorf("premiumize: %s: %s", op, debrid.ScrubSecret(err.Error(), apiKey))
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
