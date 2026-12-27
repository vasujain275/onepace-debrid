package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/logging"
)

const (
	sheetsGridFields  = "sheets(properties.title,data.rowData.values(formattedValue,hyperlink))"
	sheetsHTTPTimeout = 15 * time.Second
)

var (
	reArcStatusSuffix  = regexp.MustCompile(`\s+\((TBR|WIP)\)$`)
	reG8Episode        = regexp.MustCompile(` \(G8\)$`)
	reUnreleasedMarker = regexp.MustCompile(`(?i)\b(forward|tba|wip)\b`)
	reKeyQueryParam    = regexp.MustCompile(`(?i)([?&])key=[^&\s"']+`)
	releaseDateLayouts = []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02",
		"2006/01/02",
		"January 2, 2006",
		"Jan 2, 2006",
		"Jan 2 2006",
		"2 Jan 2006",
		"2 January 2006",
		"01/02/2006",
		"1/2/2006",
	}
)

// SheetsClient fetches One Pace episode and metadata spreadsheets via Google Sheets REST v4.
type SheetsClient struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

// NewSheetsClient constructs a SheetsClient with default base URL and HTTP timeout.
func NewSheetsClient(apiKey string) *SheetsClient {
	return &SheetsClient{
		BaseURL: DefaultSheetsBaseURL,
		APIKey:  apiKey,
		HTTPClient: &http.Client{
			Timeout: sheetsHTTPTimeout,
		},
	}
}

type sheetsResponse struct {
	Sheets []sheetData `json:"sheets"`
}

type sheetData struct {
	Properties sheetProperties `json:"properties"`
	Data       []gridData      `json:"data"`
}

type sheetProperties struct {
	Title string `json:"title"`
}

type gridData struct {
	RowData []rowData `json:"rowData"`
}

type rowData struct {
	Values []cellData `json:"values"`
}

type cellData struct {
	FormattedValue string `json:"formattedValue"`
	Hyperlink      string `json:"hyperlink"`
}

// FetchEpisodes retrieves the overview, per-arc episode rows (batched), and descriptions,
// merging metadata onto each episode.
func (c *SheetsClient) FetchEpisodes(ctx context.Context) ([]SheetEpisode, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return nil, errors.New("sheets: API key is required")
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type metaResult struct {
		data map[string]map[int]EpisodeMetadata
		err  error
	}
	metaCh := make(chan metaResult, 1)
	go func() {
		data, err := c.fetchDescriptions(reqCtx)
		metaCh <- metaResult{data: data, err: err}
	}()

	overviewResp, err := c.getSpreadsheet(reqCtx, EpisodesSpreadsheetID, []string{"B2:B"})
	if err != nil {
		cancel()
		<-metaCh
		return nil, fmt.Errorf("sheets: fetch overview: %w", err)
	}

	arcTitles := extractArcTitles(overviewResp)
	if len(arcTitles) == 0 {
		meta := <-metaCh
		if meta.err != nil {
			return nil, fmt.Errorf("sheets: fetch descriptions: %w", meta.err)
		}
		return []SheetEpisode{}, nil
	}

	ranges := make([]string, len(arcTitles))
	for i, title := range arcTitles {
		escaped := strings.ReplaceAll(title, "'", "''")
		ranges[i] = fmt.Sprintf("'%s'!B2:G", escaped)
	}

	arcsResp, err := c.getSpreadsheet(reqCtx, EpisodesSpreadsheetID, ranges)
	if err != nil {
		cancel()
		<-metaCh
		return nil, fmt.Errorf("sheets: fetch arcs: %w", err)
	}

	meta := <-metaCh
	if meta.err != nil {
		return nil, fmt.Errorf("sheets: fetch descriptions: %w", meta.err)
	}

	return parseArcEpisodes(arcTitles, arcsResp, meta.data), nil
}

func (c *SheetsClient) fetchDescriptions(ctx context.Context) (map[string]map[int]EpisodeMetadata, error) {
	resp, err := c.getSpreadsheet(ctx, DescriptionsSpreadsheetID, []string{"A2:D"})
	if err != nil {
		return nil, err
	}

	result := make(map[string]map[int]EpisodeMetadata)
	rows := firstSheetRows(resp)
	for _, row := range rows {
		arc := cellValue(row.Values, 0)
		if arc == "" {
			continue
		}
		epNum, err := strconv.Atoi(cellValue(row.Values, 1))
		if err != nil {
			continue
		}
		if result[arc] == nil {
			result[arc] = make(map[int]EpisodeMetadata)
		}
		result[arc][epNum] = EpisodeMetadata{
			Arc:      arc,
			Episode:  epNum,
			Title:    cellValue(row.Values, 2),
			Overview: cellValue(row.Values, 3),
		}
	}
	return result, nil
}

func (c *SheetsClient) getSpreadsheet(ctx context.Context, spreadsheetID string, ranges []string) (*sheetsResponse, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultSheetsBaseURL
	}

	q := url.Values{}
	q.Set("includeGridData", "true")
	q.Set("fields", sheetsGridFields)
	q.Set("key", c.APIKey)
	for _, r := range ranges {
		q.Add("ranges", r)
	}

	endpoint := fmt.Sprintf("%s/%s?%s", base, url.PathEscape(spreadsheetID), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %s", c.redact(err.Error()))
	}

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: sheetsHTTPTimeout}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %s", c.redact(err.Error()))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := strings.TrimSpace(c.redact(string(snippet)))
		if msg != "" {
			return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var decoded sheetsResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode response: %s", c.redact(err.Error()))
	}
	return &decoded, nil
}

func (c *SheetsClient) redact(s string) string {
	s = logging.RedactAuth(s)
	s = reKeyQueryParam.ReplaceAllString(s, "${1}key=[REDACTED]")
	if c.APIKey != "" {
		s = strings.ReplaceAll(s, url.QueryEscape(c.APIKey), "[REDACTED]")
		s = strings.ReplaceAll(s, c.APIKey, "[REDACTED]")
	}
	return s
}

func extractArcTitles(resp *sheetsResponse) []string {
	rows := firstSheetRows(resp)
	titles := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row.Values) == 0 || strings.TrimSpace(row.Values[0].Hyperlink) == "" {
			continue
		}
		title := strings.TrimSpace(row.Values[0].FormattedValue)
		title = reArcStatusSuffix.ReplaceAllString(title, "")
		if title == "" {
			continue
		}
		titles = append(titles, title)
	}
	return titles
}

func parseArcEpisodes(arcTitles []string, resp *sheetsResponse, meta map[string]map[int]EpisodeMetadata) []SheetEpisode {
	episodes := make([]SheetEpisode, 0)
	for i, sheet := range resp.Sheets {
		var arcName string
		if t := strings.TrimSpace(sheet.Properties.Title); t != "" {
			arcName = reArcStatusSuffix.ReplaceAllString(t, "")
		} else if i < len(arcTitles) {
			arcName = arcTitles[i]
		}
		if len(sheet.Data) == 0 {
			continue
		}
		for rowIdx, row := range sheet.Data[0].RowData {
			epNum := rowIdx + 1
			title := cellValue(row.Values, 0)
			if reG8Episode.MatchString(title) {
				continue
			}

			torrent := cellAt(row.Values, 5)
			rawTorrent := strings.TrimSpace(torrent.FormattedValue)
			crc32 := strings.ToUpper(rawTorrent)
			hyperlink := strings.TrimSpace(torrent.Hyperlink)
			mangaChapters := normalizeDashes(cellValue(row.Values, 1))
			animeEpisodes := normalizeDashes(cellValue(row.Values, 2))
			releaseDateRaw := cellValue(row.Values, 3)
			notesRaw := cellValue(row.Values, 4)

			hasDownload := hyperlink != "" || (crc32 != "" && !isUnreleasedMarker(rawTorrent))
			if !hasDownload {
				if !hasUnreleasedLabel(title, releaseDateRaw, notesRaw, rawTorrent) || (mangaChapters == "" && animeEpisodes == "") {
					continue
				}
				ep := SheetEpisode{
					Arc:           arcName,
					Number:        epNum,
					Title:         title,
					AnimeEpisodes: animeEpisodes,
					MangaChapters: mangaChapters,
					ReleaseDate:   ParseReleaseDate(releaseDateRaw),
					Unreleased:    true,
				}
				if arcMeta, ok := lookupArcMeta(meta, arcName); ok {
					if m, ok := arcMeta[epNum]; ok {
						if m.Title != "" {
							ep.Title = m.Title
						}
						ep.Overview = m.Overview
					}
				}
				episodes = append(episodes, ep)
				continue
			}
			if isUnreleasedMarker(rawTorrent) {
				crc32 = ""
			}

			ep := SheetEpisode{
				Arc:           arcName,
				Number:        epNum,
				Title:         title,
				AnimeEpisodes: animeEpisodes,
				MangaChapters: mangaChapters,
				ReleaseDate:   ParseReleaseDate(releaseDateRaw),
				Download: SheetDownload{
					CRC32:   crc32,
					NyaaURL: hyperlink,
				},
			}
			if arcMeta, ok := lookupArcMeta(meta, arcName); ok {
				if m, ok := arcMeta[epNum]; ok {
					if m.Title != "" {
						ep.Title = m.Title
					}
					ep.Overview = m.Overview
				}
			}
			episodes = append(episodes, ep)
		}
	}
	return episodes
}

func isUnreleasedMarker(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.EqualFold(trimmed, "forward") ||
		strings.EqualFold(trimmed, "tba") ||
		strings.EqualFold(trimmed, "wip")
}

func hasUnreleasedLabel(cells ...string) bool {
	for _, c := range cells {
		if reUnreleasedMarker.MatchString(c) {
			return true
		}
	}
	return false
}

func lookupArcMeta(meta map[string]map[int]EpisodeMetadata, arcName string) (map[int]EpisodeMetadata, bool) {
	if arcMeta, ok := meta[arcName]; ok {
		return arcMeta, true
	}
	target, aliased := arcAliases[strings.ToLower(strings.TrimSpace(arcName))]
	if !aliased {
		return nil, false
	}
	for name, arcMeta := range meta {
		if strings.EqualFold(name, target) {
			return arcMeta, true
		}
	}
	return nil, false
}

func firstSheetRows(resp *sheetsResponse) []rowData {
	if resp == nil || len(resp.Sheets) == 0 || len(resp.Sheets[0].Data) == 0 {
		return nil
	}
	return resp.Sheets[0].Data[0].RowData
}

func cellAt(values []cellData, idx int) cellData {
	if idx < 0 || idx >= len(values) {
		return cellData{}
	}
	return values[idx]
}

func cellValue(values []cellData, idx int) string {
	return strings.TrimSpace(cellAt(values, idx).FormattedValue)
}

// ParseReleaseDate parses common Google Sheets formatted dates, returning zero time.Time
// if the input is empty or unparseable.
func ParseReleaseDate(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range releaseDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
