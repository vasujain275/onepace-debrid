package scraper

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRSSTimeout = 15 * time.Second
	maxRSSBodyBytes   = 8 << 20 // 8 MiB
)

var (
	crc32Pattern    = regexp.MustCompile(`\[([0-9A-Fa-f]{8})\]`)
	rssTitlePattern = regexp.MustCompile(`^\[One Pace\]\[[^\]]+\]\s+(.+?)\s+(\d+)(?:\s*-\s*(\d+))?(?:\s*-\s*(?i:Extended Cut)|\s+(?i:Extended))?(?:\s*\[|$)`)
	dtOpenPattern   = regexp.MustCompile(`(?i)<dt[^>]*>`)
	dtClosePattern  = regexp.MustCompile(`(?i)</dt>`)
	ddPattern       = regexp.MustCompile(`(?is)^\s*<dd[^>]*>(.*?)</dd>`)
	htmlTagPattern  = regexp.MustCompile(`<[^>]*>`)
	whitespaceRun   = regexp.MustCompile(`\s+`)
	dashReplacer    = strings.NewReplacer("\u2013", "-", "\u2014", "-")
	pubDateLayouts  = []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822}
)

type EpisodeCutKey struct {
	Arc     string
	Episode int
	Cut     string
}

type RSSIndex struct {
	Items          []RSSItem
	ByInfoHash     map[string]RSSItem
	ByCRC32        map[string]RSSItem
	ByEpisodeCut   map[EpisodeCutKey]RSSItem
	OutdatedHashes map[string]bool
	OutdatedURLs   map[string]bool
	OutdatedCRC32s map[string]bool
	OutdatedTagged bool
}

func NewRSSIndex() *RSSIndex {
	return &RSSIndex{
		ByInfoHash:     make(map[string]RSSItem),
		ByCRC32:        make(map[string]RSSItem),
		ByEpisodeCut:   make(map[EpisodeCutKey]RSSItem),
		OutdatedHashes: make(map[string]bool),
		OutdatedURLs:   make(map[string]bool),
		OutdatedCRC32s: make(map[string]bool),
	}
}

func (idx *RSSIndex) LookupByEpisode(infoHash, crc32 string) (RSSItem, bool) {
	if idx == nil {
		return RSSItem{}, false
	}
	if h := strings.ToLower(strings.TrimSpace(infoHash)); h != "" {
		if item, ok := idx.ByInfoHash[h]; ok {
			return item, true
		}
	}
	if c := strings.ToUpper(strings.TrimSpace(crc32)); c != "" {
		if item, ok := idx.ByCRC32[c]; ok {
			return item, true
		}
	}
	return RSSItem{}, false
}

func (idx *RSSIndex) LookupByEpisodeCut(arcTitle string, episodeNum int, cut string) (RSSItem, bool) {
	if idx == nil {
		return RSSItem{}, false
	}
	key := EpisodeCutKey{
		Arc:     normalizeArc(arcTitle),
		Episode: episodeNum,
		Cut:     strings.ToLower(strings.TrimSpace(cut)),
	}
	item, ok := idx.ByEpisodeCut[key]
	return item, ok
}

func (idx *RSSIndex) LookupExtendedCut(arcTitle string, episodeNum int) (RSSItem, bool) {
	return idx.LookupByEpisodeCut(arcTitle, episodeNum, "extended")
}

func (idx *RSSIndex) LookupRegularCut(arcTitle string, episodeNum int) (RSSItem, bool) {
	return idx.LookupByEpisodeCut(arcTitle, episodeNum, "regular")
}

func (idx *RSSIndex) IsOutdatedHash(infoHash string) bool {
	if idx == nil || len(idx.OutdatedHashes) == 0 {
		return false
	}
	return idx.OutdatedHashes[strings.ToLower(strings.TrimSpace(infoHash))]
}

func (idx *RSSIndex) IsOutdatedCRC32(crc32 string) bool {
	if idx == nil || len(idx.OutdatedCRC32s) == 0 {
		return false
	}
	return idx.OutdatedCRC32s[strings.ToUpper(strings.TrimSpace(crc32))]
}

func (idx *RSSIndex) IsOutdatedURL(rawURL string) bool {
	if idx == nil || len(idx.OutdatedURLs) == 0 {
		return false
	}
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return false
	}
	if idx.OutdatedURLs[u] {
		return true
	}
	norm := strings.TrimRight(strings.ToLower(u), "/")
	for k := range idx.OutdatedURLs {
		if strings.TrimRight(strings.ToLower(strings.TrimSpace(k)), "/") == norm {
			return true
		}
	}
	return false
}

// BatchItems returns all non-outdated batch RSS items with an infoHash.
func (idx *RSSIndex) BatchItems() []RSSItem {
	if idx == nil {
		return nil
	}
	var out []RSSItem
	for _, item := range idx.Items {
		if !item.Outdated && item.IsBatch && item.InfoHash != "" {
			out = append(out, item)
		}
	}
	return out
}

// AllBatchItems returns all batch RSS items with an infoHash, ordering
// non-outdated batches first and sinking outdated batches to the end so
// legacy CRC32 hashes can still resolve when no fresh batch matches.
func (idx *RSSIndex) AllBatchItems() []RSSItem {
	if idx == nil {
		return nil
	}
	var fresh, outdated []RSSItem
	for _, item := range idx.Items {
		if !item.IsBatch || strings.TrimSpace(item.InfoHash) == "" {
			continue
		}
		if item.Outdated {
			outdated = append(outdated, item)
		} else {
			fresh = append(fresh, item)
		}
	}
	return append(fresh, outdated...)
}

type rssFeedXML struct {
	Channel rssChannelXML `xml:"channel"`
}

type rssChannelXML struct {
	Items []rssItemXML `xml:"item"`
}

type rssItemXML struct {
	Title       string            `xml:"title"`
	Link        string            `xml:"link"`
	Description string            `xml:"description"`
	PubDate     string            `xml:"pubDate"`
	Categories  []string          `xml:"category"`
	Enclosures  []rssEnclosureXML `xml:"enclosure"`
	InfoHash    string            `xml:"http://xmlns.ezrss.it/0.1/ infoHash"`
	MagnetURI   string            `xml:"http://xmlns.ezrss.it/0.1/ magnetURI"`
	FileName    string            `xml:"http://xmlns.ezrss.it/0.1/ fileName"`
}

type rssEnclosureXML struct {
	URL  string `xml:"url,attr"`
	Type string `xml:"type,attr"`
}

func ParseRSS(data []byte) (*RSSIndex, error) {
	var feed rssFeedXML
	if err := xml.Unmarshal(data, &feed); err != nil {
		return nil, fmt.Errorf("parse rss xml: %w", err)
	}

	idx := NewRSSIndex()
	for _, raw := range feed.Channel.Items {
		item := convertRSSItem(raw)
		idx.Items = append(idx.Items, item)
		if item.Outdated {
			idx.OutdatedTagged = true
			if item.InfoHash != "" {
				idx.OutdatedHashes[strings.ToLower(strings.TrimSpace(item.InfoHash))] = true
			}
			if item.Link != "" {
				idx.OutdatedURLs[item.Link] = true
			}
			if item.TorrentURL != "" {
				idx.OutdatedURLs[item.TorrentURL] = true
			}
			if item.CRC32 != "" {
				idx.OutdatedCRC32s[strings.ToUpper(strings.TrimSpace(item.CRC32))] = true
			}
			continue
		}

		if item.InfoHash != "" {
			if _, exists := idx.ByInfoHash[item.InfoHash]; !exists {
				idx.ByInfoHash[item.InfoHash] = item
			}
		}
		if item.CRC32 != "" {
			if _, exists := idx.ByCRC32[item.CRC32]; !exists {
				idx.ByCRC32[item.CRC32] = item
			}
		}
		if !item.IsBatch && item.ArcTitle != "" && item.EpisodeNumber > 0 {
			key := EpisodeCutKey{
				Arc:     normalizeArc(item.ArcTitle),
				Episode: item.EpisodeNumber,
				Cut:     item.Cut,
			}
			if _, exists := idx.ByEpisodeCut[key]; !exists {
				idx.ByEpisodeCut[key] = item
			}
		}
	}
	return idx, nil
}

func convertRSSItem(raw rssItemXML) RSSItem {
	title := strings.TrimSpace(raw.Title)
	torrentFileName := strings.TrimSpace(raw.FileName)
	magnetURI := strings.TrimSpace(raw.MagnetURI)
	infoHash := strings.ToLower(strings.TrimSpace(raw.InfoHash))

	dn, trackers, magnetHash := parseMagnetParams(magnetURI)
	if infoHash == "" && magnetHash != "" {
		infoHash = magnetHash
	}
	pub := parsePubDate(raw.PubDate)

	item := RSSItem{
		Title:       title,
		Link:        strings.TrimSpace(raw.Link),
		PubDate:     pub,
		PublishedAt: pub,
		InfoHash:    infoHash,
		MagnetURI:   magnetURI,
		FileName:    chooseFileName(title, torrentFileName),
		TorrentURL:  chooseTorrentURL(raw.Enclosures),
		Cut:         parseCut(raw.Categories, title),
		CRC32:       parseCRC32(title, dn, torrentFileName),
		Trackers:    trackers,
		Outdated:    hasCategory(raw.Categories, "outdated"),
	}

	if m := rssTitlePattern.FindStringSubmatch(title); m != nil {
		arcTitle := strings.TrimSpace(m[1])
		if m[3] != "" || (item.CRC32 == "" && !strings.HasSuffix(strings.ToLower(title), ".mkv")) || strings.HasSuffix(strings.ToLower(arcTitle), " act") {
			item.IsBatch = true
		} else if ep, err := strconv.Atoi(m[2]); err == nil {
			item.ArcTitle = arcTitle
			item.EpisodeNumber = ep
		}
	} else if item.CRC32 == "" && !strings.HasSuffix(strings.ToLower(title), ".mkv") {
		item.IsBatch = true
	}

	parseDescriptionDL(raw.Description, &item)
	return item
}

func parseMagnetParams(magnetURI string) (dn string, trackers []string, infoHash string) {
	if magnetURI == "" {
		return "", nil, ""
	}
	u, err := url.Parse(magnetURI)
	if err != nil {
		return "", nil, ""
	}
	q := u.Query()
	dn = strings.TrimSpace(q.Get("dn"))
	for _, xt := range q["xt"] {
		const prefix = "urn:btih:"
		if strings.HasPrefix(strings.ToLower(xt), prefix) {
			h := strings.ToLower(strings.TrimSpace(xt[len(prefix):]))
			if len(h) == 40 {
				infoHash = h
				break
			}
		}
	}

	seen := make(map[string]struct{})
	for _, tr := range q["tr"] {
		tr = strings.TrimSpace(tr)
		if tr == "" {
			continue
		}
		if _, exists := seen[tr]; exists {
			continue
		}
		seen[tr] = struct{}{}
		trackers = append(trackers, tr)
	}
	return dn, trackers, infoHash
}

func parseCRC32(candidates ...string) string {
	for _, s := range candidates {
		if m := crc32Pattern.FindStringSubmatch(s); len(m) == 2 {
			return strings.ToUpper(m[1])
		}
	}
	return ""
}

func hasCategory(categories []string, target string) bool {
	for _, cat := range categories {
		if strings.EqualFold(strings.TrimSpace(cat), target) {
			return true
		}
	}
	return false
}

func parseCut(categories []string, title string) string {
	for _, cat := range categories {
		switch strings.ToLower(strings.TrimSpace(cat)) {
		case "cut/extended":
			return "extended"
		case "cut/regular":
			return "regular"
		}
	}
	lower := strings.ToLower(title)
	if strings.Contains(lower, "extended cut") || strings.Contains(lower, " extended [") || strings.HasSuffix(lower, " extended") {
		return "extended"
	}
	return "regular"
}

func chooseFileName(title, torrentFileName string) string {
	if strings.HasSuffix(strings.ToLower(title), ".mkv") {
		return title
	}
	return strings.TrimSuffix(torrentFileName, ".torrent")
}

func chooseTorrentURL(enclosures []rssEnclosureXML) string {
	var fallback string
	for _, enc := range enclosures {
		u := strings.TrimSpace(enc.URL)
		if u == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(enc.Type), "application/x-bittorrent") {
			return u
		}
		if fallback == "" {
			fallback = u
		}
	}
	return fallback
}

func parseDescriptionDL(desc string, item *RSSItem) {
	if desc == "" {
		return
	}
	parts := dtOpenPattern.Split(desc, -1)
	for _, part := range parts[1:] {
		loc := dtClosePattern.FindStringIndex(part)
		if loc == nil {
			continue
		}
		label := strings.ToLower(cleanHTMLText(part[:loc[0]]))
		m := ddPattern.FindStringSubmatch(part[loc[1]:])
		if m == nil {
			continue
		}
		value := cleanHTMLText(m[1])
		if value == "" {
			continue
		}
		switch label {
		case "covered manga chapters":
			item.MangaChapters = normalizeDashes(value)
		case "covered anime episodes":
			item.AnimeEpisodes = normalizeDashes(value)
		case "resolution":
			item.Resolution = value
		case "subtitle tracks":
			item.SubtitleTracks = splitList(value)
		case "dubtitles":
			item.Dubtitles = splitList(value)
		case "audio tracks":
			item.AudioTracks = splitList(value)
		}
	}
}

func cleanHTMLText(s string) string {
	s = htmlTagPattern.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(whitespaceRun.ReplaceAllString(s, " "))
}

func normalizeDashes(s string) string {
	return dashReplacer.Replace(s)
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parsePubDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range pubDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func normalizeArc(arc string) string {
	return strings.ToLower(strings.TrimSpace(arc))
}

type RSSClient struct {
	URL        string
	HTTPClient *http.Client
	Logger     *slog.Logger
}

func NewRSSClient(rssURL string, logger *slog.Logger) *RSSClient {
	if strings.TrimSpace(rssURL) == "" {
		rssURL = DefaultRSSURL
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RSSClient{
		URL:        rssURL,
		HTTPClient: &http.Client{Timeout: defaultRSSTimeout},
		Logger:     logger,
	}
}

func (c *RSSClient) Fetch(ctx context.Context) *RSSIndex {
	logger := c.Logger
	if logger == nil {
		logger = slog.Default()
	}
	rssURL := strings.TrimSpace(c.URL)
	if rssURL == "" {
		rssURL = DefaultRSSURL
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultRSSTimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rssURL, nil)
	if err != nil {
		logger.Warn("rss enrichment unavailable; continuing without RSS", "url", rssURL, "error", err)
		return NewRSSIndex()
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		logger.Warn("rss enrichment unavailable; continuing without RSS", "url", rssURL, "error", err)
		return NewRSSIndex()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logger.Warn("rss enrichment unavailable; continuing without RSS", "url", rssURL, "status", resp.StatusCode)
		return NewRSSIndex()
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRSSBodyBytes+1))
	if err != nil {
		logger.Warn("rss enrichment unavailable; continuing without RSS", "url", rssURL, "error", err)
		return NewRSSIndex()
	}
	if len(body) > maxRSSBodyBytes {
		logger.Warn("rss enrichment unavailable; continuing without RSS", "url", rssURL, "error", "response body exceeded size limit")
		return NewRSSIndex()
	}

	idx, err := ParseRSS(body)
	if err != nil {
		logger.Warn("rss enrichment unavailable; continuing without RSS", "url", rssURL, "error", err)
		return NewRSSIndex()
	}
	return idx
}
