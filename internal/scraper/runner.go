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
	"strings"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

const (
	catalogSchemaVersion = 1
	indexRelPath         = "data/index.json"
	metaRelPath          = "meta/series/onepace.json"
	catalogRelPath       = "catalog/series/seriesCatalog.json"
)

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
		for _, item := range rssIdx.BatchItems() {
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
	DataDir      string
	CacheDir     string
	SubtitlesDir string
	ArcsPath     string
	KaiPath      string
	EditsPath    string
	SpecialsPath string
	RSSEnabled   bool
	RSSURL       string
	WatchEnabled bool
	WatchURL     string
	APIKey       string
	Logger       *slog.Logger
	Now          func() time.Time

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
	Episodes           int      `json:"episodes"`
	OnePaceEpisodes    int      `json:"onePaceEpisodes"`
	KaiEpisodes        int      `json:"kaiEpisodes"`
	AdditionalSeries   int      `json:"additionalSeries,omitempty"`
	ExtendedVariants   int      `json:"extendedVariants"`
	RemovedSubtitles   int      `json:"removedSubtitles"`
	RSSEnriched        int      `json:"rssEnriched"`
	ThumbnailsAttached int      `json:"thumbnailsAttached"`
	PixeldrainLinked   int      `json:"pixeldrainLinked"`
	GeneratedAt        string   `json:"generatedAt"`
	Warnings           []string `json:"warnings,omitempty"`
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
		subtitles = NewSubtitleConverter(subtitlesDir, staticDir)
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

	generatedAt := nowFn().UTC().Format(time.RFC3339)
	summary := &ScrapeSummary{GeneratedAt: generatedAt}
	warn := func(msg string, args ...any) {
		summary.Warnings = append(summary.Warnings, msg)
		logger.Warn(msg, args...)
	}

	episodes := make(map[string]catalog.EpisodeEntry, len(sheetEps))
	videos := make([]catalog.Video, 0, len(sheetEps))
	seenIDs := make(map[string]bool, len(sheetEps))
	coveredAnime := make(map[int]bool)
	maxEpBySeason := make(map[int]int, len(arcOrder))
	keepPaths := make(map[string]bool)
	var batches batchIndex

	for _, ep := range sheetEps {
		canonArc, prefix, ok := canonicalArcName(ep.Arc, prefixes)
		if !ok {
			return nil, fmt.Errorf("unknown arc %q for episode %d", ep.Arc, ep.Number)
		}
		season := seasonByArc[canonArc]
		id := fmt.Sprintf("%s_%d", prefix, ep.Number)
		if seenIDs[id] {
			return nil, fmt.Errorf("duplicate episode id %q", id)
		}
		seenIDs[id] = true

		regCRC := strings.ToUpper(strings.TrimSpace(ep.Download.CRC32))
		nyaaURL := strings.TrimSpace(ep.Download.NyaaURL)

		var (
			infoHash    string
			rssItem     RSSItem
			hasRSS      bool
			torrentInfo *TorrentInfo
			resolved    bool
		)

		// 1. Non-outdated single-episode RSS match by CRC32.
		if regCRC != "" {
			if item, ok := rssIdx.ByCRC32[regCRC]; ok && !item.Outdated && !item.IsBatch && strings.TrimSpace(item.InfoHash) != "" {
				h := strings.ToLower(strings.TrimSpace(item.InfoHash))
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

		// 2. Explicit NyaaURL fallback (backwards compatibility).
		if !resolved && nyaaURL != "" {
			nyaaID, resolvedHash, nErr := nyaa.ResolveURL(ctx, nyaaURL)
			if nErr != nil {
				return nil, fmt.Errorf("resolve nyaa url for %s: %w", id, nErr)
			}
			h := strings.ToLower(strings.TrimSpace(resolvedHash))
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
				return nil, fmt.Errorf("fetch torrent for %s (%s): %w", id, h, fetchErr)
			}
			infoHash, rssItem, hasRSS, torrentInfo, resolved = h, item, ok, info, true
		}

		// 3. Lazy RSS batch torrent match by uppercase CRC32.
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

		fileIdx, fileName, fileSize, matched := MatchCRC32(torrentInfo, regCRC)
		if !matched {
			warn("crc32 not found in torrent; skipping episode",
				"id", id, "arc", canonArc, "episode", ep.Number, "crc32", regCRC, "infoHash", infoHash)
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

		variant := catalog.StreamVariant{
			Variant:   "regular",
			Source:    "onepace",
			InfoHash:  infoHash,
			FileIdx:   fileIdx,
			FileName:  fileName,
			CRC32:     regCRC,
			FileSize:  fileSize,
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

		if regCRC != "" {
			if we, hasWatch := watchIdx.ByCRC32[regCRC]; hasWatch && we.PixeldrainHref != "" && watch != nil {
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
			if extHash != "" && (extHash != infoHash || (extCRC != "" && extCRC != regCRC)) {
				extTorrent, extErr := fetchTorrentWithFallback(ctx, extHash, extItem.TorrentURL, extItem.Link, nyaa, torrents)
				if extErr != nil {
					warn("extended cut fetch failed; keeping regular variant",
						"id", id, "extInfoHash", extHash, "error", extErr)
				} else {
					extIdx, extFileName, extFileSize, extMatched := matchExtendedFile(extTorrent, extCRC)
					if !extMatched {
						warn("extended cut torrent had no matching file; keeping regular variant",
							"id", id, "extInfoHash", extHash, "extCRC32", extCRC)
					} else {
						extVariant := catalog.StreamVariant{
							Variant:        "extended",
							Source:         "onepace",
							InfoHash:       extHash,
							FileIdx:        extIdx,
							FileName:       extFileName,
							CRC32:          extCRC,
							FileSize:       extFileSize,
							Resolution:     extItem.Resolution,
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

		var epThumb string
		if ep.AnimeEpisodes != "" {
			nums, parseErr := GetCoveredAnimeEpisodes(ep.AnimeEpisodes)
			if parseErr != nil {
				warn("failed to parse covered anime episodes",
					"id", id, "animeEpisodes", ep.AnimeEpisodes, "error", parseErr)
			} else {
				for _, n := range nums {
					coveredAnime[n] = true
				}
				if len(nums) > 0 {
					epThumb = thumbs[nums[0]]
				}
			}
		}

		animeEpisodes := ep.AnimeEpisodes
		if animeEpisodes == "" && hasRSS && !rssItem.IsBatch {
			animeEpisodes = rssItem.AnimeEpisodes
		}
		var mangaChapters string
		if hasRSS && !rssItem.IsBatch {
			mangaChapters = rssItem.MangaChapters
		}

		var released string
		if !ep.ReleaseDate.IsZero() {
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

	if len(sheetEps) > 0 && summary.OnePaceEpisodes == 0 {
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

	videos = ApplySpecialsAndCoverStories(videos, episodes, specialsCfg)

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
