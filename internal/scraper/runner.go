package scraper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

const (
	catalogSchemaVersion     = 1
	indexRelPath             = "data/index.json"
	metaRelPath              = "meta/series/onepace.json"
	catalogRelPath           = "catalog/series/seriesCatalog.json"
	DefaultReleaseWindowDays = 7
)

// SeasonConfig describes optional per-season metadata loaded from config/seasons.json.
type SeasonConfig struct {
	Arc      string `json:"arc,omitempty"`
	Overview string `json:"overview,omitempty"`
	Poster   string `json:"poster,omitempty"`
}

// DataVersionFile records the relative path, SHA-256 hex digest, and byte size of a data file.
type DataVersionFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// DataVersionManifest describes the generated catalog bundle in version.json.
type DataVersionManifest struct {
	SchemaVersion int                        `json:"schemaVersion"`
	GeneratedAt   string                     `json:"generatedAt"`
	Episodes      int                        `json:"episodes"`
	Files         map[string]DataVersionFile `json:"files"`
}

var arcAliases = map[string]string{
	"alabasta": "arabasta",
}

func canonicalArcName(arc string, prefixes map[string]string) (canonArc, prefix string, ok bool) {
	if p, exists := prefixes[arc]; exists {
		return arc, p, true
	}
	target, aliased := arcAliases[strings.ToLower(strings.TrimSpace(arc))]
	if !aliased {
		return "", "", false
	}
	for name, p := range prefixes {
		if strings.EqualFold(name, target) {
			return name, p, true
		}
	}
	return "", "", false
}

type batchMatch struct {
	item        RSSItem
	torrentInfo *TorrentInfo
}

type batchIndex struct {
	loaded bool
	byCRC  map[string]batchMatch
}

func (b *batchIndex) lookup(ctx context.Context, crc32 string, rssIdx *RSSIndex, torrents TorrentStore, nyaa NyaaResolver, warn func(string, ...any)) (batchMatch, bool) {
	if crc32 == "" {
		return batchMatch{}, false
	}
	if !b.loaded {
		b.loaded = true
		b.byCRC = make(map[string]batchMatch)
		seenHash := make(map[string]struct{})
		for _, item := range rssIdx.AllBatchItems() {
			h := strings.ToLower(strings.TrimSpace(item.InfoHash))
			if h == "" {
				continue
			}
			if _, seen := seenHash[h]; seen {
				continue
			}
			seenHash[h] = struct{}{}

			info, err := fetchTorrentWithFallback(ctx, h, item.TorrentURL, item.Link, nyaa, torrents)
			if err != nil {
				warn("batch torrent fetch failed; skipping batch pack",
					"infoHash", h, "title", item.Title, "error", err)
				continue
			}
			if info == nil {
				continue
			}
			for _, f := range info.Files {
				if m := crc32Pattern.FindStringSubmatch(f.Name); len(m) == 2 {
					c := strings.ToUpper(m[1])
					if _, exists := b.byCRC[c]; !exists {
						b.byCRC[c] = batchMatch{item: item, torrentInfo: info}
					}
				}
			}
		}
	}
	m, ok := b.byCRC[crc32]
	return m, ok
}

// EpisodeSource fetches One Pace episode rows from Google Sheets.
type EpisodeSource interface {
	FetchEpisodes(ctx context.Context) ([]SheetEpisode, error)
}

// NyaaResolver resolves Nyaa URLs and infohashes into Nyaa IDs and download URLs.
type NyaaResolver interface {
	ResolveURL(ctx context.Context, rawURL string) (string, string, error)
	LookupIDByHash(ctx context.Context, infoHash string) (string, error)
	DownloadURL(nyaaID string) string
}

// TorrentStore fetches and caches parsed .torrent metadata.
type TorrentStore interface {
	Fetch(ctx context.Context, infoHash string, downloadURLs ...string) (*TorrentInfo, error)
}

// RSSSource fetches the One Pace RSS enrichment index.
type RSSSource interface {
	Fetch(ctx context.Context) *RSSIndex
}

// WatchSource fetches Pixeldrain redirect IDs for episodes.
type WatchSource interface {
	FetchIndex(ctx context.Context) *WatchIndex
	ResolvePixeldrainID(ctx context.Context, entry WatchEntry) string
}

// SubtitleSource converts ASS subtitles for an episode into SRT references.
type SubtitleSource interface {
	ConvertEpisode(ctx context.Context, arcTitle string, episodeNum int, videoID string) ([]catalog.SubtitleRef, error)
}

// ScrapeOptions configures a full catalog scrape run.
type ScrapeOptions struct {
	DataDir           string
	CacheDir          string
	SubtitlesDir      string
	ArcsPath          string
	KaiPath           string
	EditsPath         string
	SpecialsPath      string
	SeasonsPath       string
	RatingsPath       string
	RSSEnabled        bool
	RSSURL            string
	ReleaseWindowDays int
	WatchEnabled      bool
	WatchURL          string
	APIKey            string
	SubtitleFormat    string
	SubtitleWorkers   int
	Logger            *slog.Logger
	Now               func() time.Time

	Sheets     EpisodeSource
	Nyaa       NyaaResolver
	Torrents   TorrentStore
	RSS        RSSSource
	Watch      WatchSource
	Thumbnails ThumbnailSource
	Subtitles  SubtitleSource
}

// ScrapeSummary reports counts and non-fatal warnings from a scrape run.
type ScrapeSummary struct {
	Episodes           int        `json:"episodes"`
	OnePaceEpisodes    int        `json:"onePaceEpisodes"`
	KaiEpisodes        int        `json:"kaiEpisodes"`
	AdditionalSeries   int        `json:"additionalSeries,omitempty"`
	ExtendedVariants   int        `json:"extendedVariants"`
	RemovedSubtitles   int        `json:"removedSubtitles"`
	RSSEnriched        int        `json:"rssEnriched"`
	ThumbnailsAttached int        `json:"thumbnailsAttached"`
	PixeldrainLinked   int        `json:"pixeldrainLinked"`
	GeneratedAt        string     `json:"generatedAt"`
	Diff               ScrapeDiff `json:"diff"`
	Warnings           []string   `json:"warnings,omitempty"`
}

// Run executes the end-to-end One Pace catalog scrape, writing data/index.json
// and meta/series/onepace.json atomically and pruning stale subtitle files.
func Run(ctx context.Context, opts ScrapeOptions) (*ScrapeSummary, error) {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = "."
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(dataDir, "cache")
	}
	subtitlesDir := opts.SubtitlesDir
	if subtitlesDir == "" {
		subtitlesDir = filepath.Join(dataDir, "scripts", "subtitles", "main", "Release", "Final Subs")
	}
	arcsPath := opts.ArcsPath
	if arcsPath == "" {
		arcsPath = filepath.Join("config", "arcs.json")
	}
	kaiPath := opts.KaiPath
	if kaiPath == "" {
		kaiPath = filepath.Join("config", "kai.json")
	}
	rssURL := opts.RSSURL
	if strings.TrimSpace(rssURL) == "" {
		rssURL = DefaultRSSURL
	}
	watchURL := strings.TrimSpace(opts.WatchURL)
	if watchURL == "" {
		watchURL = DefaultWatchURL
	}
	staticDir := filepath.Join(dataDir, "static")

	arcOrder, prefixes, err := parseArcOrder(arcsPath)
	if err != nil {
		return nil, err
	}
	seasonByArc := make(map[string]int, len(arcOrder))
	for i, arc := range arcOrder {
		seasonByArc[arc] = i + 1
	}

	kai, err := LoadKaiDataset(kaiPath)
	if err != nil {
		return nil, err
	}

	var editsCfg *EditsConfig
	if strings.TrimSpace(opts.EditsPath) != "" {
		editsCfg, err = LoadEditsConfig(opts.EditsPath)
		if err != nil {
			return nil, err
		}
	} else {
		defaultEditsPath := filepath.Join("config", "edits.json")
		editsCfg, err = LoadEditsConfig(defaultEditsPath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			editsCfg = defaultEditsConfig()
		}
	}

	var specialsCfg *SpecialsConfig
	if strings.TrimSpace(opts.SpecialsPath) != "" {
		specialsCfg, err = LoadSpecialsConfig(opts.SpecialsPath)
		if err != nil {
			return nil, err
		}
	} else {
		defaultSpecialsPath := filepath.Join("config", "specials.json")
		specialsCfg, err = LoadSpecialsConfig(defaultSpecialsPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}

	seasonsPath := strings.TrimSpace(opts.SeasonsPath)
	if seasonsPath == "" {
		seasonsPath = filepath.Join("config", "seasons.json")
	}
	seasonsCfg, err := loadSeasonsConfig(seasonsPath)
	if err != nil {
		return nil, err
	}

	ratingsPath := strings.TrimSpace(opts.RatingsPath)
	if ratingsPath == "" {
		ratingsPath = filepath.Join("config", "ratings.json")
	}
	ratingsCfg, err := loadRatingsConfig(ratingsPath)
	if err != nil {
		return nil, err
	}

	sheets := opts.Sheets
	if sheets == nil {
		sheets = NewSheetsClient(opts.APIKey)
	}
	nyaa := opts.Nyaa
	if nyaa == nil {
		nyaa = NewNyaaClient(cacheDir)
	}
	torrents := opts.Torrents
	if torrents == nil {
		torrents = NewTorrentFetcher(cacheDir)
	}
	rss := opts.RSS
	if rss == nil && opts.RSSEnabled {
		rss = NewRSSClient(rssURL, logger)
	}
	watch := opts.Watch
	watchEnabled := opts.WatchEnabled || watch != nil
	if watch == nil && watchEnabled {
		watch = NewWatchClient(watchURL, cacheDir, logger)
	}
	thumbSource := opts.Thumbnails
	if thumbSource == nil && opts.Sheets == nil {
		thumbSource = NewTVMazeClient(DefaultTVMazeEpisodesURL, logger)
	}
	subtitles := opts.Subtitles
	if subtitles == nil {
		subFormat, err := ValidateSubtitleFormat(opts.SubtitleFormat)
		if err != nil {
			return nil, err
		}
		conv := NewSubtitleConverter(subtitlesDir, staticDir)
		conv.SubtitleFormat = subFormat
		if opts.SubtitleWorkers > 0 {
			conv.SubtitleWorkers = opts.SubtitleWorkers
		}
		subtitles = conv
	}

	sheetEps, err := sheets.FetchEpisodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch episodes: %w", err)
	}

	rssIdx := NewRSSIndex()
	if opts.RSSEnabled && rss != nil {
		if fetched := rss.Fetch(ctx); fetched != nil {
			rssIdx = fetched
		}
	}

	watchIdx := NewWatchIndex()
	if watchEnabled && watch != nil {
		if fetched := watch.FetchIndex(ctx); fetched != nil {
			watchIdx = fetched
		}
	}

	thumbs := map[int]string{}
	if thumbSource != nil {
		if fetched := thumbSource.FetchThumbnails(ctx); fetched != nil {
			thumbs = fetched
		}
	}

	generatedAt := now.UTC().Format(time.RFC3339)
	summary := &ScrapeSummary{GeneratedAt: generatedAt}
	warn := func(msg string, args ...any) {
		summary.Warnings = append(summary.Warnings, msg)
		logger.Warn(msg, args...)
	}

	episodes := make(map[string]catalog.EpisodeEntry, len(sheetEps))
	videos := make([]catalog.Video, 0, len(sheetEps))
	videoIdxByID := make(map[string]int, len(sheetEps))
	seenIDs := make(map[string]bool, len(sheetEps))
	sheetReleaseDates := make(map[string]time.Time, len(sheetEps))
	coveredAnime := make(map[int]bool)
	epAnimeNums := make(map[string][]int, len(sheetEps))
	maxEpBySeason := make(map[int]int, len(arcOrder))
	keepPaths := make(map[string]bool)
	var batches batchIndex

	type pendingUnreleased struct {
		id            string
		title         string
		descOverview  string
		animeEpisodes string
		mangaChapters string
		animeNums     []int
		video         catalog.Video
	}
	var unreleasedStubs []pendingUnreleased
	unreleasedByID := make(map[string]pendingUnreleased)

	for _, ep := range sheetEps {
		canonArc, prefix, ok := canonicalArcName(ep.Arc, prefixes)
		if !ok {
			return nil, fmt.Errorf("unknown arc %q for episode %d", ep.Arc, ep.Number)
		}
		season := seasonByArc[canonArc]
		id := fmt.Sprintf("%s_%d", prefix, ep.Number)

		if ep.Unreleased {
			if seenIDs[id] {
				continue
			}
			var nums []int
			if ep.AnimeEpisodes != "" {
				parsed, parseErr := GetCoveredAnimeEpisodes(ep.AnimeEpisodes)
				if parseErr != nil {
					warn("failed to parse unreleased covered anime episodes",
						"id", id, "animeEpisodes", ep.AnimeEpisodes, "error", parseErr)
				} else {
					nums = parsed
				}
			}
			if len(nums) > 0 {
				epAnimeNums[id] = nums
			}
			title := strings.TrimSpace(ep.Title)
			if title == "" || isUnreleasedMarker(title) {
				title = fmt.Sprintf("%s %02d", canonArc, ep.Number)
			}
			var released string
			if !ep.ReleaseDate.IsZero() {
				released = ep.ReleaseDate.UTC().Format(time.RFC3339)
			}
			stub := pendingUnreleased{
				id:            id,
				title:         title,
				descOverview:  strings.TrimSpace(ep.Overview),
				animeEpisodes: ep.AnimeEpisodes,
				mangaChapters: ep.MangaChapters,
				animeNums:     nums,
				video: catalog.Video{
					Season:     season,
					Episode:    ep.Number,
					ID:         id,
					Title:      title,
					Overview:   buildUnreleasedOverview(ep.MangaChapters, ep.AnimeEpisodes),
					Released:   released,
					Unreleased: true,
				},
			}
			if _, exists := unreleasedByID[id]; !exists {
				unreleasedStubs = append(unreleasedStubs, stub)
				unreleasedByID[id] = stub
			}
			if ep.Number > maxEpBySeason[season] {
				maxEpBySeason[season] = ep.Number
			}
			continue
		}

		if seenIDs[id] {
			return nil, fmt.Errorf("duplicate episode id %q", id)
		}
		seenIDs[id] = true
		sheetReleaseDates[id] = ep.ReleaseDate

		regCRC := strings.ToUpper(strings.TrimSpace(ep.Download.CRC32))
		nyaaURL := strings.TrimSpace(ep.Download.NyaaURL)
		effectiveCRC := regCRC

		var (
			infoHash    string
			rssItem     RSSItem
			hasRSS      bool
			torrentInfo *TorrentInfo
			resolved    bool
			fromFresh   bool
		)

		// 0. If sheet row points to an outdated URL or CRC32 and a non-outdated RSS item exists
		// for the same (arc, episode, regular), prefer the fresh RSS release.
		if (nyaaURL != "" && rssIdx.IsOutdatedURL(nyaaURL)) || (regCRC != "" && rssIdx.IsOutdatedCRC32(regCRC)) {
			if freshItem, ok := lookupFreshRegularRSS(rssIdx, ep.Arc, canonArc, ep.Number); ok {
				fh := strings.ToLower(strings.TrimSpace(freshItem.InfoHash))
				if fh != "" {
					if info, fetchErr := fetchTorrentWithFallback(ctx, fh, freshItem.TorrentURL, freshItem.Link, nyaa, torrents); fetchErr == nil {
						infoHash, rssItem, hasRSS, torrentInfo, resolved = fh, freshItem, true, info, true
						effectiveCRC = strings.ToUpper(strings.TrimSpace(freshItem.CRC32))
						fromFresh = true
					} else {
						warn("fresh rss torrent fetch failed for outdated sheet row; trying fallbacks",
							"id", id, "infoHash", fh, "error", fetchErr)
					}
				}
			}
		}

		// 1. Non-outdated single-episode RSS match by CRC32.
		if !resolved && regCRC != "" {
			if item, ok := rssIdx.ByCRC32[regCRC]; ok && !item.Outdated && !item.IsBatch && strings.TrimSpace(item.InfoHash) != "" {
				h := strings.ToLower(strings.TrimSpace(item.InfoHash))
				if !rssIdx.IsOutdatedHash(h) {
					if nyaaURL == "" {
						info, fetchErr := fetchTorrentWithFallback(ctx, h, item.TorrentURL, item.Link, nyaa, torrents)
						if fetchErr != nil {
							warn("rss torrent fetch failed; trying fallbacks",
								"id", id, "crc32", regCRC, "infoHash", h, "error", fetchErr)
						} else {
							infoHash, rssItem, hasRSS, torrentInfo, resolved = h, item, true, info, true
						}
					} else if nyaaID, _, nErr := nyaa.ResolveURL(ctx, nyaaURL); nErr == nil {
						var downloadURLs []string
						if u := strings.TrimSpace(item.TorrentURL); u != "" {
							downloadURLs = append(downloadURLs, u)
						}
						if dl := strings.TrimSpace(nyaa.DownloadURL(nyaaID)); dl != "" {
							downloadURLs = append(downloadURLs, dl)
						}
						if info, fetchErr := torrents.Fetch(ctx, h, downloadURLs...); fetchErr == nil {
							infoHash, rssItem, hasRSS, torrentInfo, resolved = h, item, true, info, true
						}
					}
				}
			}
		}

		// 2. Explicit NyaaURL fallback (non-fatal on single-episode error so batch/Kai can recover).
		if !resolved && nyaaURL != "" {
			nyaaID, resolvedHash, nErr := nyaa.ResolveURL(ctx, nyaaURL)
			if nErr != nil {
				warn("nyaa url resolution failed; trying fallbacks",
					"id", id, "nyaaURL", nyaaURL, "error", nErr)
			} else {
				h := strings.ToLower(strings.TrimSpace(resolvedHash))
				if rssIdx.IsOutdatedHash(h) {
					if freshItem, ok := lookupFreshRegularRSS(rssIdx, ep.Arc, canonArc, ep.Number); ok {
						fh := strings.ToLower(strings.TrimSpace(freshItem.InfoHash))
						if fh != "" && fh != h {
							if info, fetchErr := fetchTorrentWithFallback(ctx, fh, freshItem.TorrentURL, freshItem.Link, nyaa, torrents); fetchErr == nil {
								infoHash, rssItem, hasRSS, torrentInfo, resolved = fh, freshItem, true, info, true
								effectiveCRC = strings.ToUpper(strings.TrimSpace(freshItem.CRC32))
								fromFresh = true
							} else {
								warn("fresh rss torrent fetch failed for outdated infohash; trying sheet torrent",
									"id", id, "freshInfoHash", fh, "error", fetchErr)
							}
						}
					}
				}
				if !resolved {
					item, ok := rssIdx.LookupByEpisode(h, regCRC)

					var downloadURLs []string
					if u := strings.TrimSpace(item.TorrentURL); u != "" {
						downloadURLs = append(downloadURLs, u)
					}
					if dl := strings.TrimSpace(nyaa.DownloadURL(nyaaID)); dl != "" {
						downloadURLs = append(downloadURLs, dl)
					}

					info, fetchErr := torrents.Fetch(ctx, h, downloadURLs...)
					if fetchErr != nil {
						warn("nyaa torrent fetch failed; trying fallbacks",
							"id", id, "infoHash", h, "error", fetchErr)
					} else {
						infoHash, rssItem, hasRSS, torrentInfo, resolved = h, item, ok, info, true
					}
				}
			}
		}

		// 3. Lazy RSS batch torrent match by uppercase CRC32 (non-outdated batches first, outdated sunk last).
		if !resolved && regCRC != "" {
			if bm, ok := batches.lookup(ctx, regCRC, rssIdx, torrents, nyaa, warn); ok {
				infoHash = strings.ToLower(strings.TrimSpace(bm.item.InfoHash))
				rssItem = bm.item
				hasRSS = true
				torrentInfo = bm.torrentInfo
				resolved = true
			}
		}

		// 4. Unmatched: warn and skip so Kai can fill if applicable.
		if !resolved {
			warn("no torrent match found for episode; skipping",
				"id", id, "arc", canonArc, "episode", ep.Number, "crc32", regCRC)
			continue
		}

		var (
			fileIdx  *int
			fileName string
			fileSize int64
			matched  bool
		)
		if fromFresh && effectiveCRC == "" {
			fileIdx, fileName, fileSize, matched = matchSingleEpisodeFile(torrentInfo, "")
		} else {
			fileIdx, fileName, fileSize, matched = MatchCRC32(torrentInfo, effectiveCRC)
		}
		if !matched {
			warn("crc32 not found in torrent; skipping episode",
				"id", id, "arc", canonArc, "episode", ep.Number, "crc32", effectiveCRC, "infoHash", infoHash)
			continue
		}

		subs, err := subtitles.ConvertEpisode(ctx, canonArc, ep.Number, id)
		if err != nil {
			warn("subtitle conversion failed; continuing without subtitles",
				"id", id, "arc", canonArc, "episode", ep.Number, "error", err)
			subs = nil
		}
		for _, s := range subs {
			keepPaths[s.Path] = true
		}

		tags := ParseReleaseTags(fileName)
		variant := catalog.StreamVariant{
			Variant:   "regular",
			Source:    "onepace",
			InfoHash:  infoHash,
			FileIdx:   fileIdx,
			FileName:  fileName,
			CRC32:     effectiveCRC,
			FileSize:  fileSize,
			Codec:     tags.Codec,
			HDR:       tags.HDR,
			BitDepth:  tags.BitDepth,
			Trackers:  mergeTrackers(torrentInfo.Trackers, rssItem.Trackers),
			Subtitles: subs,
		}
		if hasRSS {
			variant.Resolution = rssItem.Resolution
			variant.AudioTracks = rssItem.AudioTracks
			variant.SubtitleTracks = rssItem.SubtitleTracks
			variant.Dubtitles = rssItem.Dubtitles
			summary.RSSEnriched++
		}
		if variant.Resolution == "" && tags.Resolution != "" {
			variant.Resolution = tags.Resolution
		}

		pdCRC := effectiveCRC
		if pdCRC == "" {
			pdCRC = regCRC
		}
		if pdCRC != "" {
			if we, hasWatch := watchIdx.ByCRC32[pdCRC]; hasWatch && we.PixeldrainHref != "" && watch != nil {
				if pdID := watch.ResolvePixeldrainID(ctx, we); pdID != "" {
					variant.PixeldrainID = pdID
					summary.PixeldrainLinked++
				}
			}
		}

		variants := []catalog.StreamVariant{variant}

		extItem, hasExt := rssIdx.LookupExtendedCut(ep.Arc, ep.Number)
		if !hasExt && canonArc != ep.Arc {
			extItem, hasExt = rssIdx.LookupExtendedCut(canonArc, ep.Number)
		}
		if hasExt {
			extHash := strings.ToLower(strings.TrimSpace(extItem.InfoHash))
			extCRC := strings.ToUpper(strings.TrimSpace(extItem.CRC32))
			if extHash != "" && (extHash != infoHash || (extCRC != "" && extCRC != effectiveCRC)) {
				extTorrent, extErr := fetchTorrentWithFallback(ctx, extHash, extItem.TorrentURL, extItem.Link, nyaa, torrents)
				if extErr != nil {
					warn("extended cut fetch failed; keeping regular variant",
						"id", id, "extInfoHash", extHash, "error", extErr)
				} else {
					extIdx, extFileName, extFileSize, extMatched := matchSingleEpisodeFile(extTorrent, extCRC)
					if !extMatched {
						warn("extended cut torrent had no matching file; keeping regular variant",
							"id", id, "extInfoHash", extHash, "extCRC32", extCRC)
					} else {
						extTags := ParseReleaseTags(extFileName)
						extRes := extItem.Resolution
						if extRes == "" {
							extRes = extTags.Resolution
						}
						extVariant := catalog.StreamVariant{
							Variant:        "extended",
							Source:         "onepace",
							InfoHash:       extHash,
							FileIdx:        extIdx,
							FileName:       extFileName,
							CRC32:          extCRC,
							FileSize:       extFileSize,
							Resolution:     extRes,
							Codec:          extTags.Codec,
							HDR:            extTags.HDR,
							BitDepth:       extTags.BitDepth,
							AudioTracks:    extItem.AudioTracks,
							SubtitleTracks: extItem.SubtitleTracks,
							Dubtitles:      extItem.Dubtitles,
							Trackers:       mergeTrackers(extTorrent.Trackers, extItem.Trackers),
							Subtitles:      subs,
						}
						if extCRC != "" {
							if we, hasWatch := watchIdx.ByCRC32[extCRC]; hasWatch && we.PixeldrainHref != "" && watch != nil {
								if pdID := watch.ResolvePixeldrainID(ctx, we); pdID != "" {
									extVariant.PixeldrainID = pdID
									summary.PixeldrainLinked++
								}
							}
						}
						variants = append(variants, extVariant)
						summary.ExtendedVariants++
					}
				}
			}
		}

		animeEpisodes := ep.AnimeEpisodes
		if (animeEpisodes == "" || fromFresh) && hasRSS && !rssItem.IsBatch && rssItem.AnimeEpisodes != "" {
			animeEpisodes = rssItem.AnimeEpisodes
		}
		mangaChapters := ep.MangaChapters
		if hasRSS && !rssItem.IsBatch && rssItem.MangaChapters != "" {
			mangaChapters = rssItem.MangaChapters
		}

		var epThumb string
		if animeEpisodes != "" {
			nums, parseErr := GetCoveredAnimeEpisodes(animeEpisodes)
			if parseErr != nil {
				warn("failed to parse covered anime episodes",
					"id", id, "animeEpisodes", animeEpisodes, "error", parseErr)
			} else {
				epAnimeNums[id] = nums
				for _, n := range nums {
					coveredAnime[n] = true
				}
				if len(nums) > 0 {
					epThumb = thumbs[nums[0]]
				}
			}
		}

		var released string
		if fromFresh {
			if pub := rssItemPublishedAt(rssItem); !pub.IsZero() {
				released = pub.UTC().Format(time.RFC3339)
			}
		}
		if released == "" && !ep.ReleaseDate.IsZero() {
			released = ep.ReleaseDate.UTC().Format(time.RFC3339)
		}

		episodes[id] = catalog.EpisodeEntry{
			ID:            id,
			Season:        season,
			Episode:       ep.Number,
			Arc:           canonArc,
			Title:         ep.Title,
			AnimeEpisodes: animeEpisodes,
			MangaChapters: mangaChapters,
			Variants:      variants,
		}
		if epThumb != "" {
			summary.ThumbnailsAttached++
		}
		videoIdxByID[id] = len(videos)
		videos = append(videos, catalog.Video{
			Season:    season,
			Episode:   ep.Number,
			ID:        id,
			Title:     ep.Title,
			Overview:  ep.Overview,
			Released:  released,
			Thumbnail: epThumb,
		})
		if ep.Number > maxEpBySeason[season] {
			maxEpBySeason[season] = ep.Number
		}
		summary.OnePaceEpisodes++
	}

	// Release-feed-ahead-of-spreadsheet: ingest recent non-outdated single-episode
	// RSS releases published within ReleaseWindowDays of now, and replace older/outdated
	// sheet variants when a newer release exists for the same (arc, episode, cut).
	releaseWindowDays := opts.ReleaseWindowDays
	if releaseWindowDays == 0 {
		releaseWindowDays = DefaultReleaseWindowDays
	}
	if releaseWindowDays > 0 {
		cutoff := now.Add(-time.Duration(releaseWindowDays) * 24 * time.Hour)
		candidates := collectRecentRSSReleases(rssIdx, cutoff)
		processedCut := make(map[EpisodeCutKey]bool)
		for _, item := range candidates {
			canonArc, prefix, ok := canonicalArcName(item.ArcTitle, prefixes)
			if !ok {
				warn("rss release references unknown arc; skipping release-ahead ingestion",
					"arc", item.ArcTitle, "episode", item.EpisodeNumber, "title", item.Title)
				continue
			}
			cut := normalizeCutName(item.Cut)
			ck := EpisodeCutKey{
				Arc:     normalizeArc(canonArc),
				Episode: item.EpisodeNumber,
				Cut:     cut,
			}
			if processedCut[ck] {
				continue
			}
			processedCut[ck] = true

			season := seasonByArc[canonArc]
			id := fmt.Sprintf("%s_%d", prefix, item.EpisodeNumber)
			newHash := strings.ToLower(strings.TrimSpace(item.InfoHash))
			newCRC := strings.ToUpper(strings.TrimSpace(item.CRC32))
			pub := rssItemPublishedAt(item)

			if existing, exists := episodes[id]; exists {
				varIdx := findVariantIndex(existing.Variants, cut)
				if varIdx >= 0 {
					ev := existing.Variants[varIdx]
					if strings.EqualFold(strings.TrimSpace(ev.InfoHash), newHash) ||
						(newCRC != "" && strings.EqualFold(strings.TrimSpace(ev.CRC32), newCRC)) {
						continue
					}
					existingOutdated := rssIdx.IsOutdatedHash(ev.InfoHash) || rssIdx.IsOutdatedCRC32(ev.CRC32)
					sheetDate, hasSheetDate := sheetReleaseDates[id]
					isNewer := existingOutdated || !hasSheetDate || isRSSReleaseNewer(pub, sheetDate)
					if !isNewer {
						continue
					}
					info, fetchErr := fetchTorrentWithFallback(ctx, newHash, item.TorrentURL, item.Link, nyaa, torrents)
					if fetchErr != nil {
						warn("recent rss torrent fetch failed; keeping existing variant",
							"id", id, "infoHash", newHash, "error", fetchErr)
						continue
					}
					fIdx, fName, fSize, matched := matchSingleEpisodeFile(info, newCRC)
					if !matched {
						warn("recent rss torrent had no matching file; keeping existing variant",
							"id", id, "infoHash", newHash, "crc32", newCRC)
						continue
					}
					subs := ev.Subtitles
					if len(subs) == 0 {
						converted, subErr := subtitles.ConvertEpisode(ctx, canonArc, item.EpisodeNumber, id)
						if subErr != nil {
							warn("subtitle conversion failed; continuing without subtitles",
								"id", id, "arc", canonArc, "episode", item.EpisodeNumber, "error", subErr)
						} else {
							subs = converted
							for _, s := range subs {
								keepPaths[s.Path] = true
							}
						}
					}
					tags := ParseReleaseTags(fName)
					res := item.Resolution
					if res == "" {
						res = tags.Resolution
					}
					newVar := catalog.StreamVariant{
						Variant:        cut,
						Source:         "onepace",
						InfoHash:       newHash,
						FileIdx:        fIdx,
						FileName:       fName,
						CRC32:          newCRC,
						FileSize:       fSize,
						Resolution:     res,
						Codec:          tags.Codec,
						HDR:            tags.HDR,
						BitDepth:       tags.BitDepth,
						AudioTracks:    item.AudioTracks,
						SubtitleTracks: item.SubtitleTracks,
						Dubtitles:      item.Dubtitles,
						Trackers:       mergeTrackers(info.Trackers, item.Trackers),
						Subtitles:      subs,
					}
					if newCRC != "" && watch != nil {
						if we, hasWatch := watchIdx.ByCRC32[newCRC]; hasWatch && we.PixeldrainHref != "" {
							if pdID := watch.ResolvePixeldrainID(ctx, we); pdID != "" {
								newVar.PixeldrainID = pdID
								if ev.PixeldrainID == "" {
									summary.PixeldrainLinked++
								}
							}
						}
					}
					if ev.PixeldrainID != "" && newVar.PixeldrainID == "" && summary.PixeldrainLinked > 0 {
						summary.PixeldrainLinked--
					}
					existing.Variants[varIdx] = newVar
					if item.AnimeEpisodes != "" {
						existing.AnimeEpisodes = item.AnimeEpisodes
					}
					if item.MangaChapters != "" {
						existing.MangaChapters = item.MangaChapters
					}
					episodes[id] = existing

					if vIdx, hasVid := videoIdxByID[id]; hasVid {
						if !pub.IsZero() {
							videos[vIdx].Released = pub.UTC().Format(time.RFC3339)
						}
						if item.AnimeEpisodes != "" {
							if nums, parseErr := GetCoveredAnimeEpisodes(item.AnimeEpisodes); parseErr == nil {
								epAnimeNums[id] = nums
								for _, n := range nums {
									coveredAnime[n] = true
								}
								if videos[vIdx].Thumbnail == "" && len(nums) > 0 {
									if t := thumbs[nums[0]]; t != "" {
										videos[vIdx].Thumbnail = t
										summary.ThumbnailsAttached++
									}
								}
							}
						}
					}
					if ev.InfoHash == "" || len(ev.AudioTracks) == 0 {
						summary.RSSEnriched++
					}
					continue
				}

				// Existing episode does not yet have this cut (e.g. extended cut added via RSS).
				info, fetchErr := fetchTorrentWithFallback(ctx, newHash, item.TorrentURL, item.Link, nyaa, torrents)
				if fetchErr != nil {
					warn("recent rss cut fetch failed; skipping cut",
						"id", id, "cut", cut, "infoHash", newHash, "error", fetchErr)
					continue
				}
				fIdx, fName, fSize, matched := matchSingleEpisodeFile(info, newCRC)
				if !matched {
					warn("recent rss cut had no matching file; skipping cut",
						"id", id, "cut", cut, "infoHash", newHash, "crc32", newCRC)
					continue
				}
				var subs []catalog.SubtitleRef
				if len(existing.Variants) > 0 {
					subs = existing.Variants[0].Subtitles
				}
				tags := ParseReleaseTags(fName)
				res := item.Resolution
				if res == "" {
					res = tags.Resolution
				}
				newVar := catalog.StreamVariant{
					Variant:        cut,
					Source:         "onepace",
					InfoHash:       newHash,
					FileIdx:        fIdx,
					FileName:       fName,
					CRC32:          newCRC,
					FileSize:       fSize,
					Resolution:     res,
					Codec:          tags.Codec,
					HDR:            tags.HDR,
					BitDepth:       tags.BitDepth,
					AudioTracks:    item.AudioTracks,
					SubtitleTracks: item.SubtitleTracks,
					Dubtitles:      item.Dubtitles,
					Trackers:       mergeTrackers(info.Trackers, item.Trackers),
					Subtitles:      subs,
				}
				if newCRC != "" && watch != nil {
					if we, hasWatch := watchIdx.ByCRC32[newCRC]; hasWatch && we.PixeldrainHref != "" {
						if pdID := watch.ResolvePixeldrainID(ctx, we); pdID != "" {
							newVar.PixeldrainID = pdID
							summary.PixeldrainLinked++
						}
					}
				}
				existing.Variants = append(existing.Variants, newVar)
				episodes[id] = existing
				if cut == "extended" {
					summary.ExtendedVariants++
				}
				continue
			}

			// Brand-new episode published via RSS ahead of Google Sheet.
			info, fetchErr := fetchTorrentWithFallback(ctx, newHash, item.TorrentURL, item.Link, nyaa, torrents)
			if fetchErr != nil {
				warn("recent rss torrent fetch failed; skipping release-ahead episode",
					"id", id, "infoHash", newHash, "error", fetchErr)
				continue
			}
			fIdx, fName, fSize, matched := matchSingleEpisodeFile(info, newCRC)
			if !matched {
				warn("recent rss torrent had no matching file; skipping release-ahead episode",
					"id", id, "infoHash", newHash, "crc32", newCRC)
				continue
			}
			subs, subErr := subtitles.ConvertEpisode(ctx, canonArc, item.EpisodeNumber, id)
			if subErr != nil {
				warn("subtitle conversion failed; continuing without subtitles",
					"id", id, "arc", canonArc, "episode", item.EpisodeNumber, "error", subErr)
				subs = nil
			}
			for _, s := range subs {
				keepPaths[s.Path] = true
			}
			tags := ParseReleaseTags(fName)
			res := item.Resolution
			if res == "" {
				res = tags.Resolution
			}
			variant := catalog.StreamVariant{
				Variant:        cut,
				Source:         "onepace",
				InfoHash:       newHash,
				FileIdx:        fIdx,
				FileName:       fName,
				CRC32:          newCRC,
				FileSize:       fSize,
				Resolution:     res,
				Codec:          tags.Codec,
				HDR:            tags.HDR,
				BitDepth:       tags.BitDepth,
				AudioTracks:    item.AudioTracks,
				SubtitleTracks: item.SubtitleTracks,
				Dubtitles:      item.Dubtitles,
				Trackers:       mergeTrackers(info.Trackers, item.Trackers),
				Subtitles:      subs,
			}
			if newCRC != "" && watch != nil {
				if we, hasWatch := watchIdx.ByCRC32[newCRC]; hasWatch && we.PixeldrainHref != "" {
					if pdID := watch.ResolvePixeldrainID(ctx, we); pdID != "" {
						variant.PixeldrainID = pdID
						summary.PixeldrainLinked++
					}
				}
			}

			stub, hasStub := unreleasedByID[id]
			animeEpisodes := strings.TrimSpace(item.AnimeEpisodes)
			if animeEpisodes == "" && hasStub {
				animeEpisodes = stub.animeEpisodes
			}
			mangaChapters := strings.TrimSpace(item.MangaChapters)
			if mangaChapters == "" && hasStub {
				mangaChapters = stub.mangaChapters
			}

			var epThumb string
			var nums []int
			if item.AnimeEpisodes != "" {
				parsed, parseErr := GetCoveredAnimeEpisodes(item.AnimeEpisodes)
				if parseErr != nil {
					warn("failed to parse rss covered anime episodes",
						"id", id, "animeEpisodes", item.AnimeEpisodes, "error", parseErr)
				} else {
					nums = parsed
				}
			}
			if len(nums) == 0 && hasStub && len(stub.animeNums) > 0 {
				nums = stub.animeNums
			}
			if len(nums) > 0 {
				epAnimeNums[id] = nums
				for _, n := range nums {
					coveredAnime[n] = true
				}
				epThumb = thumbs[nums[0]]
			}

			title := fmt.Sprintf("%s %02d", canonArc, item.EpisodeNumber)
			var overview string
			if hasStub {
				if stub.title != "" {
					title = stub.title
				}
				if stub.descOverview != "" {
					overview = stub.descOverview
				}
			}
			var released string
			if !pub.IsZero() {
				released = pub.UTC().Format(time.RFC3339)
			}

			seenIDs[id] = true
			episodes[id] = catalog.EpisodeEntry{
				ID:            id,
				Season:        season,
				Episode:       item.EpisodeNumber,
				Arc:           canonArc,
				Title:         title,
				AnimeEpisodes: animeEpisodes,
				MangaChapters: mangaChapters,
				Variants:      []catalog.StreamVariant{variant},
			}
			if epThumb != "" {
				summary.ThumbnailsAttached++
			}
			videoIdxByID[id] = len(videos)
			videos = append(videos, catalog.Video{
				Season:    season,
				Episode:   item.EpisodeNumber,
				ID:        id,
				Title:     title,
				Overview:  overview,
				Released:  released,
				Thumbnail: epThumb,
			})
			if item.EpisodeNumber > maxEpBySeason[season] {
				maxEpBySeason[season] = item.EpisodeNumber
			}
			summary.OnePaceEpisodes++
			summary.RSSEnriched++
			if cut == "extended" {
				summary.ExtendedVariants++
			}
		}
	}

	if len(sheetEps) > 0 && summary.OnePaceEpisodes == 0 && len(unreleasedStubs) == 0 {
		warn("no One Pace episodes resolved from sheet rows", "sheetEpisodes", len(sheetEps))
	}

	kaiHash := strings.ToLower(strings.TrimSpace(kai.InfoHash))
	for i, ke := range kai.Episodes {
		if ke.AnimeEpisodes == "" {
			continue
		}
		nums, parseErr := GetCoveredAnimeEpisodes(ke.AnimeEpisodes)
		if parseErr != nil {
			warn("failed to parse kai covered anime episodes",
				"kaiIndex", i, "arc", ke.Arc, "animeEpisodes", ke.AnimeEpisodes, "error", parseErr)
			continue
		}
		if len(nums) == 0 || allCovered(nums, coveredAnime) {
			continue
		}

		canonArc, prefix, ok := canonicalArcName(ke.Arc, prefixes)
		if !ok {
			return nil, fmt.Errorf("unknown kai arc %q at index %d", ke.Arc, i)
		}
		season := seasonByArc[canonArc]
		maxEpBySeason[season]++
		epNum := maxEpBySeason[season]
		id := fmt.Sprintf("%s_%d", prefix, epNum)
		if _, exists := episodes[id]; exists {
			return nil, fmt.Errorf("duplicate episode id %q", id)
		}

		fileIdx := i
		epAnimeNums[id] = nums
		for _, n := range nums {
			coveredAnime[n] = true
		}
		episodes[id] = catalog.EpisodeEntry{
			ID:            id,
			Season:        season,
			Episode:       epNum,
			Arc:           canonArc,
			Title:         ke.Title,
			AnimeEpisodes: ke.AnimeEpisodes,
			Variants: []catalog.StreamVariant{
				{
					Variant:  "regular",
					Source:   "kai",
					InfoHash: kaiHash,
					FileIdx:  &fileIdx,
				},
			},
		}
		kaiThumb := strings.TrimSpace(ke.Thumbnail)
		if kaiThumb == "" && len(nums) > 0 {
			kaiThumb = thumbs[nums[0]]
		}
		if kaiThumb != "" {
			summary.ThumbnailsAttached++
		}
		videoIdxByID[id] = len(videos)
		videos = append(videos, catalog.Video{
			Season:    season,
			Episode:   epNum,
			ID:        id,
			Title:     ke.Title,
			Released:  ke.Released,
			Thumbnail: kaiThumb,
		})
		summary.KaiEpisodes++
	}

	// Emit remaining unreleased stubs that were not replaced by a released episode,
	// RSS release-ahead-of-sheet, or Kai gap-fill.
	unreleasedCount := 0
	for _, stub := range unreleasedStubs {
		if _, exists := episodes[stub.id]; exists {
			continue
		}
		if len(stub.animeNums) > 0 && allCovered(stub.animeNums, coveredAnime) {
			continue
		}
		v := stub.video
		if v.Thumbnail == "" && len(stub.animeNums) > 0 {
			if t := thumbs[stub.animeNums[0]]; t != "" {
				v.Thumbnail = t
				summary.ThumbnailsAttached++
			}
		}
		videos = append(videos, v)
		unreleasedCount++
	}

	videos = ApplySpecialsAndCoverStories(videos, episodes, specialsCfg)
	applySeasonMetadata(videos, seasonsCfg)
	applyRatings(videos, epAnimeNums, ratingsCfg)

	onepaceDef := defaultOnePaceEditDefinition()
	for _, def := range editsCfg.Edits {
		if def.ID == "onepace" {
			onepaceDef = def
			break
		}
	}
	onepaceMeta := buildSeriesMetaFromDef(onepaceDef, videos)
	availableMeta := map[string]*catalog.MetaResponse{
		"onepace": &onepaceMeta,
	}

	for _, def := range editsCfg.Edits {
		if !def.Enabled || def.ID == "onepace" {
			continue
		}
		editMeta, editEps, found, err := LoadOptionalEdit(dataDir, def)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		for epID, ep := range editEps {
			if _, exists := episodes[epID]; exists {
				return nil, fmt.Errorf("duplicate episode id %q across edits", epID)
			}
			episodes[epID] = ep
		}
		availableMeta[def.ID] = editMeta
		summary.AdditionalSeries++
	}

	summary.Episodes = len(episodes)
	if summary.Episodes == 0 && len(videos) > 0 {
		summary.Episodes = len(videos)
	}

	prevEpisodes := loadPreviousIndex(filepath.Join(dataDir, "data", "index.json"), warn)
	summary.Diff = ComputeDiff(prevEpisodes, episodes, videos, DiffExtra{
		Unreleased:        unreleasedCount,
		KaiCount:          summary.KaiEpisodes,
		PixeldrainCovered: summary.PixeldrainLinked,
		SubtitlesCount:    len(keepPaths),
	})

	indexPayload := catalog.Index{
		SchemaVersion: catalogSchemaVersion,
		GeneratedAt:   generatedAt,
		Episodes:      episodes,
	}
	indexBytes, err := json.MarshalIndent(indexPayload, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal index: %w", err)
	}
	indexBytes = append(indexBytes, '\n')
	if err := writeFileAtomic(filepath.Join(dataDir, "data", "index.json"), indexBytes); err != nil {
		return nil, fmt.Errorf("write index.json: %w", err)
	}

	metaDir := filepath.Join(dataDir, "meta", "series")
	metaIDs := make([]string, 0, len(availableMeta))
	for id := range availableMeta {
		metaIDs = append(metaIDs, id)
	}
	slices.Sort(metaIDs)

	writtenMetaFiles := make(map[string][]byte, len(metaIDs))
	for _, id := range metaIDs {
		relPath := "meta/series/" + id + ".json"
		metaBytes, err := json.MarshalIndent(availableMeta[id], "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshal meta %s: %w", id, err)
		}
		metaBytes = append(metaBytes, '\n')
		if err := writeFileAtomic(filepath.Join(metaDir, id+".json"), metaBytes); err != nil {
			return nil, fmt.Errorf("write %s: %w", relPath, err)
		}
		writtenMetaFiles[relPath] = metaBytes
	}

	// Remove stale meta/series/*.json files from previous runs if an optional edit was disabled/removed.
	if entries, err := os.ReadDir(metaDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			relPath := "meta/series/" + entry.Name()
			if _, keep := writtenMetaFiles[relPath]; !keep {
				_ = os.Remove(filepath.Join(metaDir, entry.Name()))
			}
		}
	}

	seriesCatalog := BuildSeriesCatalog(editsCfg.Edits, availableMeta)
	catalogBytes, err := json.MarshalIndent(seriesCatalog, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal seriesCatalog.json: %w", err)
	}
	catalogBytes = append(catalogBytes, '\n')
	if err := writeFileAtomic(filepath.Join(dataDir, filepath.FromSlash(catalogRelPath)), catalogBytes); err != nil {
		return nil, fmt.Errorf("write %s: %w", catalogRelPath, err)
	}

	removed, err := CleanStaleSubtitles(staticDir, keepPaths)
	if err != nil {
		return nil, fmt.Errorf("clean stale subtitles: %w", err)
	}
	summary.RemovedSubtitles = removed

	manifestFiles := map[string]DataVersionFile{
		indexRelPath:   dataVersionFile(indexRelPath, indexBytes),
		catalogRelPath: dataVersionFile(catalogRelPath, catalogBytes),
	}
	for relPath, metaBytes := range writtenMetaFiles {
		manifestFiles[relPath] = dataVersionFile(relPath, metaBytes)
	}
	manifest := DataVersionManifest{
		SchemaVersion: catalogSchemaVersion,
		GeneratedAt:   generatedAt,
		Episodes:      summary.Episodes,
		Files:         manifestFiles,
	}
	versionBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal version.json: %w", err)
	}
	versionBytes = append(versionBytes, '\n')
	if err := writeFileAtomic(filepath.Join(dataDir, "version.json"), versionBytes); err != nil {
		return nil, fmt.Errorf("write version.json: %w", err)
	}

	logger.Info("scrape diff",
		"summary", summary.Diff.String(),
		"added", summary.Diff.Added,
		"replaced", summary.Diff.Replaced,
		"removed", summary.Diff.Removed,
		"extendedAdded", summary.Diff.ExtendedAdded,
		"unreleased", summary.Diff.Unreleased,
		"kai", summary.Diff.KaiCount,
		"pixeldrain", summary.Diff.PixeldrainCovered,
		"subtitles", summary.Diff.SubtitlesCount,
	)
	logger.Info("scrape complete",
		"episodes", summary.Episodes,
		"onePaceEpisodes", summary.OnePaceEpisodes,
		"kaiEpisodes", summary.KaiEpisodes,
		"additionalSeries", summary.AdditionalSeries,
		"extendedVariants", summary.ExtendedVariants,
		"rssEnriched", summary.RSSEnriched,
		"thumbnailsAttached", summary.ThumbnailsAttached,
		"pixeldrainLinked", summary.PixeldrainLinked,
		"removedSubtitles", summary.RemovedSubtitles,
		"warnings", len(summary.Warnings),
	)
	return summary, nil
}

func parseArcOrder(path string) ([]string, map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read arcs config %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, fmt.Errorf("parse arcs config %s: %w", path, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, nil, fmt.Errorf("parse arcs config %s: expected JSON object", path)
	}

	order := make([]string, 0)
	prefixes := make(map[string]string)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, nil, fmt.Errorf("parse arcs config %s: read key: %w", path, err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, nil, fmt.Errorf("parse arcs config %s: expected string key", path)
		}
		var val string
		if err := dec.Decode(&val); err != nil {
			return nil, nil, fmt.Errorf("parse arcs config %s: read value for %q: %w", path, key, err)
		}
		if _, exists := prefixes[key]; exists {
			return nil, nil, fmt.Errorf("parse arcs config %s: duplicate arc key %q", path, key)
		}
		order = append(order, key)
		prefixes[key] = val
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil, fmt.Errorf("parse arcs config %s: expected closing brace: %w", path, err)
	}
	return order, prefixes, nil
}

func fetchTorrentWithFallback(ctx context.Context, infoHash, torrentURL, fallbackLink string, nyaa NyaaResolver, torrents TorrentStore) (*TorrentInfo, error) {
	torrentURL = strings.TrimSpace(torrentURL)
	var firstErr error
	if torrentURL != "" {
		info, err := torrents.Fetch(ctx, infoHash, torrentURL)
		if err == nil {
			return info, nil
		}
		firstErr = err
	}

	fallbackLink = strings.TrimSpace(fallbackLink)
	if fallbackLink != "" && strings.Contains(strings.ToLower(fallbackLink), "nyaa") {
		if nyaaID, _, err := nyaa.ResolveURL(ctx, fallbackLink); err == nil {
			if dl := strings.TrimSpace(nyaa.DownloadURL(nyaaID)); dl != "" {
				if info, fetchErr := torrents.Fetch(ctx, infoHash, dl); fetchErr == nil {
					return info, nil
				} else if firstErr == nil {
					firstErr = fetchErr
				}
			}
		}
	}

	nyaaID, err := nyaa.LookupIDByHash(ctx, infoHash)
	if err != nil {
		if firstErr != nil {
			return nil, fmt.Errorf("%v; nyaa fallback failed: %w", firstErr, err)
		}
		return nil, err
	}
	dl := strings.TrimSpace(nyaa.DownloadURL(nyaaID))
	if dl == "" {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("empty nyaa download url for id %s", nyaaID)
	}
	return torrents.Fetch(ctx, infoHash, dl)
}

func matchSingleEpisodeFile(info *TorrentInfo, crc32 string) (fileIdx *int, fileName string, fileSize int64, ok bool) {
	return matchExtendedFile(info, crc32)
}

func matchExtendedFile(info *TorrentInfo, crc32 string) (fileIdx *int, fileName string, fileSize int64, ok bool) {
	if info == nil || len(info.Files) == 0 {
		return nil, "", 0, false
	}
	if crc32 != "" {
		if idx, name, size, matched := MatchCRC32(info, crc32); matched {
			return idx, name, size, true
		}
	}
	if len(info.Files) == 1 {
		f := info.Files[0]
		return nil, f.Name, f.Size, true
	}
	for _, f := range info.Files {
		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, ".mkv") || strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".avi") || strings.HasSuffix(lower, ".webm") {
			idx := f.Index
			return &idx, f.Name, f.Size, true
		}
	}
	f := info.Files[0]
	idx := f.Index
	return &idx, f.Name, f.Size, true
}

func lookupFreshRegularRSS(rssIdx *RSSIndex, rawArc, canonArc string, epNum int) (RSSItem, bool) {
	if rssIdx == nil {
		return RSSItem{}, false
	}
	if item, ok := rssIdx.LookupRegularCut(rawArc, epNum); ok && !item.Outdated {
		return item, true
	}
	if canonArc != rawArc {
		if item, ok := rssIdx.LookupRegularCut(canonArc, epNum); ok && !item.Outdated {
			return item, true
		}
	}
	return RSSItem{}, false
}

func rssItemPublishedAt(item RSSItem) time.Time {
	if !item.PublishedAt.IsZero() {
		return item.PublishedAt
	}
	return item.PubDate
}

func isRSSReleaseNewer(pub, sheetDate time.Time) bool {
	if sheetDate.IsZero() {
		return true
	}
	pubUTC := pub.UTC()
	sheetUTC := sheetDate.UTC()
	if sheetUTC.Hour() == 0 && sheetUTC.Minute() == 0 && sheetUTC.Second() == 0 && sheetUTC.Nanosecond() == 0 {
		// Date-only sheet values parse to midnight UTC; require a later calendar day
		// so same-day sheet updates are not overwritten by older same-day RSS items.
		return !pubUTC.Before(sheetUTC.Add(24 * time.Hour))
	}
	return pubUTC.After(sheetUTC)
}

func normalizeCutName(cut string) string {
	if strings.EqualFold(strings.TrimSpace(cut), "extended") {
		return "extended"
	}
	return "regular"
}

func findVariantIndex(variants []catalog.StreamVariant, cut string) int {
	want := normalizeCutName(cut)
	for i, v := range variants {
		if normalizeCutName(v.Variant) == want {
			return i
		}
	}
	return -1
}

func collectRecentRSSReleases(rssIdx *RSSIndex, cutoff time.Time) []RSSItem {
	if rssIdx == nil {
		return nil
	}
	source := rssIdx.Items
	if len(source) == 0 && len(rssIdx.ByEpisodeCut) > 0 {
		source = make([]RSSItem, 0, len(rssIdx.ByEpisodeCut))
		for _, item := range rssIdx.ByEpisodeCut {
			source = append(source, item)
		}
	}
	var out []RSSItem
	for _, item := range source {
		if item.Outdated || item.IsBatch {
			continue
		}
		if strings.TrimSpace(item.ArcTitle) == "" || item.EpisodeNumber <= 0 || strings.TrimSpace(item.InfoHash) == "" {
			continue
		}
		pub := rssItemPublishedAt(item)
		if pub.IsZero() || pub.Before(cutoff) {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		cutI := normalizeCutName(out[i].Cut)
		cutJ := normalizeCutName(out[j].Cut)
		if cutI != cutJ {
			return cutI == "regular"
		}
		return rssItemPublishedAt(out[i]).After(rssItemPublishedAt(out[j]))
	})
	return out
}

func buildUnreleasedOverview(mangaChapters, animeEpisodes string) string {
	mc := strings.TrimSpace(mangaChapters)
	ae := strings.TrimSpace(animeEpisodes)
	switch {
	case mc != "" && ae != "":
		return fmt.Sprintf("Not released yet. Continue with manga chapters %s or original anime episodes %s.", mc, ae)
	case mc != "":
		return fmt.Sprintf("Not released yet. Continue with manga chapters %s.", mc)
	case ae != "":
		return fmt.Sprintf("Not released yet. Continue with original anime episodes %s.", ae)
	default:
		return "Not released yet."
	}
}

func loadSeasonsConfig(path string) (map[string]SeasonConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read seasons config %s: %w", path, err)
	}
	var cfg map[string]SeasonConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse seasons config %s: %w", path, err)
	}
	return cfg, nil
}

func loadRatingsConfig(path string) (map[string]float64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read ratings config %s: %w", path, err)
	}
	var cfg map[string]float64
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse ratings config %s: %w", path, err)
	}
	return cfg, nil
}

func applySeasonMetadata(videos []catalog.Video, seasonsCfg map[string]SeasonConfig) {
	if len(videos) == 0 || len(seasonsCfg) == 0 {
		return
	}
	seenSeason := make(map[int]bool)
	for i := range videos {
		s := videos[i].Season
		if seenSeason[s] {
			continue
		}
		seenSeason[s] = true
		cfg, ok := seasonsCfg[strconv.Itoa(s)]
		if !ok {
			continue
		}
		if videos[i].SeasonOverview == "" {
			if ov := strings.TrimSpace(cfg.Overview); ov != "" {
				videos[i].SeasonOverview = ov
			}
		}
		if videos[i].SeasonPoster == "" {
			if poster := strings.TrimSpace(cfg.Poster); poster != "" {
				videos[i].SeasonPoster = poster
			}
		}
	}
}

func applyRatings(videos []catalog.Video, epAnimeNums map[string][]int, ratingsCfg map[string]float64) {
	if len(videos) == 0 || len(ratingsCfg) == 0 {
		return
	}
	for i := range videos {
		if r, ok := ratingsCfg[videos[i].ID]; ok && r > 0 {
			videos[i].Rating = r
			continue
		}
		nums := epAnimeNums[videos[i].ID]
		if len(nums) == 0 {
			continue
		}
		var sum float64
		var count int
		for _, n := range nums {
			if r, ok := ratingsCfg[strconv.Itoa(n)]; ok && r > 0 {
				sum += r
				count++
			}
		}
		if count > 0 {
			videos[i].Rating = sum / float64(count)
		}
	}
}

func loadPreviousIndex(path string, warn func(string, ...any)) map[string]catalog.EpisodeEntry {
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			warn("failed to read previous index.json for diff; treating as empty", "path", path, "error", err)
		}
		return nil
	}
	var prev catalog.Index
	if err := json.Unmarshal(raw, &prev); err != nil {
		warn("failed to parse previous index.json for diff; treating as empty", "path", path, "error", err)
		return nil
	}
	return prev.Episodes
}

func allCovered(nums []int, covered map[int]bool) bool {
	for _, n := range nums {
		if !covered[n] {
			return false
		}
	}
	return true
}

func mergeTrackers(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, g := range groups {
		for _, tr := range g {
			tr = strings.TrimSpace(tr)
			if tr == "" {
				continue
			}
			if _, exists := seen[tr]; exists {
				continue
			}
			seen[tr] = struct{}{}
			out = append(out, tr)
		}
	}
	return out
}

func dataVersionFile(relPath string, content []byte) DataVersionFile {
	sum := sha256.Sum256(content)
	return DataVersionFile{
		Path:   relPath,
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(content)),
	}
}

func buildSeriesMeta(videos []catalog.Video) catalog.MetaResponse {
	return buildSeriesMetaFromDef(defaultOnePaceEditDefinition(), videos)
}

func buildSeriesMetaFromDef(def EditDefinition, videos []catalog.Video) catalog.MetaResponse {
	base := defaultOnePaceEditDefinition()
	name := strings.TrimSpace(def.Name)
	if name == "" {
		name = base.Name
	}
	poster := strings.TrimSpace(def.Poster)
	if poster == "" {
		poster = base.Poster
	}
	desc := strings.TrimSpace(def.Description)
	if desc == "" {
		desc = base.Description
	}
	logo := strings.TrimSpace(def.Logo)
	if logo == "" {
		logo = base.Logo
	}
	bg := strings.TrimSpace(def.Background)
	if bg == "" {
		bg = base.Background
	}
	genres := def.Genres
	if len(genres) == 0 {
		genres = base.Genres
	}
	return catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:          "onepace",
			Type:        "series",
			Name:        name,
			Poster:      poster,
			Website:     "https://onepace.net",
			Genres:      genres,
			Description: desc,
			Director:    []string{"Toei Animation"},
			Logo:        logo,
			Background:  bg,
			Videos:      videos,
		},
	}
}
