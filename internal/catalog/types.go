package catalog

// Index is the canonical data/index.json payload.
type Index struct {
	SchemaVersion int                     `json:"schemaVersion"`
	GeneratedAt   string                  `json:"generatedAt"`
	Episodes      map[string]EpisodeEntry `json:"episodes"`
}

// EpisodeEntry holds canonical metadata and playable stream variants for one episode.
type EpisodeEntry struct {
	ID            string          `json:"id"`
	SeriesID      string          `json:"seriesId,omitempty"`
	Season        int             `json:"season"`
	Episode       int             `json:"episode"`
	Arc           string          `json:"arc"`
	Title         string          `json:"title"`
	AnimeEpisodes string          `json:"animeEpisodes,omitempty"`
	MangaChapters string          `json:"mangaChapters,omitempty"`
	Variants      []StreamVariant `json:"variants"`
}

// EffectiveSeriesID returns SeriesID, defaulting to "onepace" when empty.
func (e EpisodeEntry) EffectiveSeriesID() string {
	if e.SeriesID != "" {
		return e.SeriesID
	}
	return "onepace"
}

// StreamVariant describes one torrent-backed release variant (e.g. regular or extended).
type StreamVariant struct {
	Variant        string        `json:"variant"`
	Source         string        `json:"source"`
	InfoHash       string        `json:"infoHash"`
	FileIdx        *int          `json:"fileIdx,omitempty"`
	FileName       string        `json:"fileName,omitempty"`
	CRC32          string        `json:"crc32,omitempty"`
	FileSize       int64         `json:"fileSize,omitempty"`
	Resolution     string        `json:"resolution,omitempty"`
	Codec          string        `json:"codec,omitempty"`
	HDR            string        `json:"hdr,omitempty"`
	BitDepth       string        `json:"bitDepth,omitempty"`
	DurationSec    int           `json:"durationSec,omitempty"`
	AudioTracks    []string      `json:"audioTracks,omitempty"`
	SubtitleTracks []string      `json:"subtitleTracks,omitempty"`
	Dubtitles      []string      `json:"dubtitles,omitempty"`
	Trackers       []string      `json:"trackers,omitempty"`
	Subtitles      []SubtitleRef `json:"subtitles,omitempty"`
	PixeldrainID   string        `json:"pixeldrainId,omitempty"`
}

// SubtitleRef references a generated subtitle file by path relative to DATA_DIR.
type SubtitleRef struct {
	ID   string `json:"id"`
	Lang string `json:"lang"`
	Path string `json:"path"`
}

// CatalogResponse matches Stremio catalog/series/seriesCatalog.json.
type CatalogResponse struct {
	Metas []CatalogItem `json:"metas"`
}

// CatalogItem is one series entry in CatalogResponse.
type CatalogItem struct {
	Type        string   `json:"type"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Poster      string   `json:"poster,omitempty"`
	Description string   `json:"description,omitempty"`
	Genres      []string `json:"genres,omitempty"`
}

// MetaResponse matches Stremio meta/series/<id>.json.
type MetaResponse struct {
	Meta Meta `json:"meta"`
}

// Meta contains series metadata and its episode list.
type Meta struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Name        string   `json:"name"`
	Poster      string   `json:"poster,omitempty"`
	Website     string   `json:"website,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	Description string   `json:"description,omitempty"`
	Director    []string `json:"director,omitempty"`
	Logo        string   `json:"logo,omitempty"`
	Background  string   `json:"background,omitempty"`
	Videos      []Video  `json:"videos"`
}

// Video represents a single episode entry in Stremio Meta.Videos.
type Video struct {
	Season         int     `json:"season"`
	Episode        int     `json:"episode"`
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Overview       string  `json:"overview,omitempty"`
	Released       string  `json:"released,omitempty"`
	Thumbnail      string  `json:"thumbnail,omitempty"`
	Rating         float64 `json:"rating,omitempty"`
	SeasonOverview string  `json:"seasonOverview,omitempty"`
	SeasonPoster   string  `json:"seasonPoster,omitempty"`
	IsSpecial      bool    `json:"isSpecial,omitempty"`
	IsCoverStory   bool    `json:"isCoverStory,omitempty"`
	Unreleased     bool    `json:"unreleased,omitempty"`
}
