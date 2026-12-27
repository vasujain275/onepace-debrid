package scraper

import "time"

const (
	EpisodesSpreadsheetID     = "1HQRMJgu_zArp-sLnvFMDzOyjdsht87eFLECxMK858lA"
	DescriptionsSpreadsheetID = "1M0Aa2p5x7NioaH9-u8FyHq6rH3t5s6Sccs8GoC6pHAM"
	DefaultSheetsBaseURL      = "https://sheets.googleapis.com/v4/spreadsheets"
	DefaultNyaaBaseURL        = "https://nyaa.si"
	DefaultRSSURL             = "https://onepace.net/en/releases/rss.xml"
)

type SheetDownload struct {
	CRC32   string
	NyaaURL string
}

type SheetEpisode struct {
	Arc           string
	Number        int
	Title         string
	Overview      string
	AnimeEpisodes string
	MangaChapters string
	ReleaseDate   time.Time
	Download      SheetDownload
	Unreleased    bool
}

type EpisodeMetadata struct {
	Arc      string
	Episode  int
	Title    string
	Overview string
}

type TorrentFile struct {
	Index int
	Name  string
	Size  int64
}

type TorrentInfo struct {
	InfoHash string
	Name     string
	Files    []TorrentFile
	Trackers []string
}

type RSSItem struct {
	Title          string
	Link           string
	PubDate        time.Time
	PublishedAt    time.Time
	InfoHash       string
	MagnetURI      string
	FileName       string
	TorrentURL     string
	Cut            string // "regular" | "extended"
	CRC32          string
	Resolution     string
	AudioTracks    []string
	SubtitleTracks []string
	Dubtitles      []string
	MangaChapters  string
	AnimeEpisodes  string
	Trackers       []string
	IsBatch        bool
	Outdated       bool
	ArcTitle       string
	EpisodeNumber  int
}
