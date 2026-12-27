# Data Pipeline & Scraper

This document covers the **implemented** `v0.4` data pipeline: Google Sheets ingest, Nyaa lookup/cache, pure-Go `.torrent` bencode parser/fetcher, One Pace RSS enrichment (with outdated tracking, release-ahead feed, and release tags), `onepace.net/en/watch` Pixeldrain resolution, TVMaze anime thumbnails, multi-edit catalogs (specials, cover stories, and alternative edits), subtitle hardening (ASS pre-filtering, RTL BiDi fix, cue dedupe, SRT/WebVTT, parallel conversion), Kai gap-filling, semantic diffs, and Cloudflare Pages static publishing.

## Module Map

- [`internal/scraper/types.go`](../internal/scraper/types.go) — Shared spreadsheet/URL constants and DTOs (`SheetDownload`, `SheetEpisode`, `EpisodeMetadata`, `TorrentFile`, `TorrentInfo`, `RSSItem`).
- [`internal/scraper/sheets.go`](../internal/scraper/sheets.go) — Google Sheets REST v4 client (`SheetsClient`, `ParseReleaseDate`, unreleased row guidance).
- [`internal/scraper/nyaa.go`](../internal/scraper/nyaa.go) — Rate-limited Nyaa resolver and atomic bidirectional `cache/nyaa.json` cache (`NyaaClient`).
- [`internal/scraper/torrent.go`](../internal/scraper/torrent.go) — Pure-Go bencode decoder, SHA-1 `infoHash` computation, tracker extraction, CRC32 file matcher, and atomic `.torrent` fetcher/cache (`ParseTorrent`, `MatchCRC32`, `TorrentFetcher`).
- [`internal/scraper/rss.go`](../internal/scraper/rss.go) — Stdlib `encoding/xml` One Pace RSS enrichment parser, `outdated` filtering, batch pack detection, and release-ahead window (`RSSIndex`, `NewRSSIndex`, `LookupByEpisode`, `LookupExtendedCut`, `ParseRSS`, `RSSClient`).
- [`internal/scraper/tags.go`](../internal/scraper/tags.go) — Release filename tag parser (`ParseReleaseTags`: `Codec`, `BitDepth`, `HDR`, `Resolution`).
- [`internal/scraper/edits.go`](../internal/scraper/edits.go) — Multi-edit catalog generator (`config/edits.json`, `config/specials.json`, `config/seasons.json`, `config/ratings.json`) producing `catalog/series/seriesCatalog.json` and `meta/series/<id>.json`.
- [`internal/scraper/watch.go`](../internal/scraper/watch.go) — `onepace.net/en/watch` Next.js RSC parser and rate-limited Pixeldrain redirect resolver with atomic `cache/pixeldrain.json`.
- [`internal/scraper/thumbnails.go`](../internal/scraper/thumbnails.go) — TVMaze One Piece anime (`id=1505`) episode thumbnail fetcher with clean fallbacks.
- [`internal/scraper/ass.go`](../internal/scraper/ass.go) — ASS event parser & bloated typesetting pre-filter before `ffmpeg`.
- [`internal/scraper/bidi.go`](../internal/scraper/bidi.go) — RTL visual-typing normalizer and Unicode BiDi isolation (`\u202B...\u202C`) for Arabic/Hebrew/Persian/Urdu tracks.
- [`internal/scraper/subtitles.go`](../internal/scraper/subtitles.go) — Bounded parallel `ffmpeg` subtitle converter (`SUBTITLE_WORKERS`), `{...}` tag stripper, cue deduplication, `srt` / `vtt` / `both` output (`SUBTITLE_FORMAT`), `20 MiB` post-strip cap, and `CleanStaleSubtitles`.
- [`internal/scraper/kai.go`](../internal/scraper/kai.go) — Anime episode range parser and config loaders (`KaiEpisode`, `KaiDataset`, `LoadKaiDataset`, `LoadArcPrefixes`, `GetCoveredAnimeEpisodes`).
- [`internal/scraper/diff.go`](../internal/scraper/diff.go) — Semantic diff calculator (`ComputeDiff`, `ScrapeDiff`) reporting added, replaced, removed, extended-added, unreleased, Kai, Pixeldrain, and subtitle counts.
- [`internal/scraper/runner.go`](../internal/scraper/runner.go) — End-to-end orchestrator (`Run`, `ScrapeOptions`, `ScrapeSummary`, release-ahead RSS synthesis, multi-edit assembly, Kai gap-fill, atomic JSON output writes, `version.json` SHA-256 manifest).

---

## Constants

Source: [`internal/scraper/types.go`](../internal/scraper/types.go), [`internal/scraper/runner.go`](../internal/scraper/runner.go)

| Constant | Value |
|---|---|
| `EpisodesSpreadsheetID` | `1HQRMJgu_zArp-sLnvFMDzOyjdsht87eFLECxMK858lA` |
| `DescriptionsSpreadsheetID` | `1M0Aa2p5x7NioaH9-u8FyHq6rH3t5s6Sccs8GoC6pHAM` |
| `DefaultSheetsBaseURL` | `https://sheets.googleapis.com/v4/spreadsheets` |
| `DefaultNyaaBaseURL` | `https://nyaa.si` |
| `DefaultRSSURL` | `https://onepace.net/en/releases/rss.xml` |
| `DefaultWatchBaseURL` | `https://onepace.net` |
| `DefaultWatchURL` | `https://onepace.net/en/watch` |
| `DefaultTVMazeEpisodesURL` | `https://api.tvmaze.com/shows/1505/episodes` |
| `DefaultReleaseWindowDays` | `7` |

---

## Live Data Sources

1. **Google Sheets (`sheets.go`)** — Canonical arc/episode ordering, titles, overviews, release dates, CRC32 values, and unreleased arc/episode placeholders (carrying manga/anime guidance when no torrent has shipped yet).
2. **`onepace.net/en/releases/rss.xml` (`rss.go`)** — Torrent URLs/hashes, trackers, audio/subtitle tracks, dubtitles, covered manga chapters, Extended Cuts, `outdated` filtering, batch packs, and newly published episodes inside the `RELEASE_WINDOW_DAYS` release-ahead window before Sheets catches up.
3. **`onepace.net/en/watch` (`watch.go`)** — Parses Next.js RSC `self.__next_f.push([1,"..."])` payloads and resolves `/go/<slug>?crc32=<HEX>` redirects to Pixeldrain file IDs into incremental `cache/pixeldrain.json` (`500ms` delay, `429` retry honoring `Retry-After` capped at `10s`).
4. **TVMaze anime `id=1505` (`thumbnails.go`)** — Single HTTP call returning anime episode stills attached across One Pace and Kai episodes.
5. **`one-pace/one-pace-public-subtitles` (`ass.go`, `bidi.go`, `subtitles.go`)** — Pre-filtered `.ass` files converted via bounded worker pool (`SUBTITLE_WORKERS`) to `.srt`, `.vtt`, or both (`SUBTITLE_FORMAT`), with cue dedupe, RTL BiDi normalization, and a `20 MiB` per-file cap.

---

## End-to-End Pipeline Flow (`scraper.Run`)

1. **Config loading:**
   - `parseArcOrder` decodes `config/arcs.json` preserving arc order for 1-based season numbers and `<PREFIX>_<num>` episode IDs.
   - `LoadKaiDataset` reads `config/kai.json` (`infoHash` + ordered `episodes[]`).
   - Optional `config/edits.json`, `config/specials.json`, `config/seasons.json`, and `config/ratings.json` configure multi-edit series (`onepace`, `muhnpace`, `onigashima`, `kumashaved`), specials/cover stories, season labels, and episode ratings.
2. **Upstream fetch:**
   - `SheetsClient.FetchEpisodes` retrieves canonical rows and descriptions (fatal on failure).
   - When `RSS_ENABLED=true`, `RSSClient.Fetch` retrieves `RSS_URL` (degrades gracefully with a warning to an empty `*RSSIndex`).
   - When `WATCH_ENABLED=true`, `WatchClient.FetchIndex` fetches `WATCH_URL` and resolves Pixeldrain IDs into `cache/pixeldrain.json` (warnings only on failure).
   - `TVMazeClient.FetchThumbnails` fetches anime `id=1505` stills (warnings only on failure).
3. **Per-episode assembly & release-ahead feed:**
   - Resolves torrent + RSS metadata across single-episode RSS match (`CRC32`), `NyaaURL`, or lazy `batchIndex` scan, skipping `outdated` RSS entries.
   - Unreleased sheet rows are surfaced cleanly with manga/anime guidance rather than broken streams.
   - Recent RSS items within `RELEASE_WINDOW_DAYS` that do not yet have a Google Sheets row are synthesized via the release-ahead path so new releases appear promptly.
   - Parses technical metadata via `ParseReleaseTags` (`Codec`, `BitDepth`, `HDR`, `Resolution`) and pairs Extended Cut variants when present.
4. **Subtitle hardening & conversion:**
   - `ass.go` pre-filters excessive typesetting events/drawing commands before invoking `ffmpeg`.
   - `SubtitleConverter` runs a bounded parallel worker pool (`SUBTITLE_WORKERS`, default `min(4, NumCPU)`), strips `{...}` override blocks, deduplicates overlapping/repeated cues, applies `FixRTLVisualTyping` for Arabic/Hebrew/Persian/Urdu tracks, writes `.srt` and/or `.vtt` according to `SUBTITLE_FORMAT`, enforces the `20 MiB` post-strip cap, and prunes orphaned files via `CleanStaleSubtitles`.
5. **Coverage tracking, Kai gap-fill & multi-edit assembly:**
   - `GetCoveredAnimeEpisodes` computes anime coverage from One Pace episodes and fills remaining uncovered ranges from `config/kai.json`.
   - `edits.go` builds `catalog/series/seriesCatalog.json` and per-edit `meta/series/<id>.json` files (including Specials and Cover Stories from `config/specials.json`).
6. **Atomic outputs, semantic diff & manifest:**
   - Computes `ScrapeDiff` (`ComputeDiff`) against the prior `data/index.json` snapshot.
   - Atomically writes `data/index.json`, `catalog/series/seriesCatalog.json`, `meta/series/*.json`, and `version.json` (`DataVersionManifest` with per-file lowercase SHA-256 digests and byte sizes for `RemoteSyncer` ETag/hash-verified sync).

---

## CLI Wiring (`onepace scrape`)

Source: [`cmd/onepace/main.go`](../cmd/onepace/main.go)

- `GOOGLE_API_KEY` *(required)* — Google Sheets API v4 key.
- `DATA_DIR` *(default `.`)* — Output root (`data/`, `catalog/`, `meta/`, `static/`, `cache/`, `version.json`).
- `SUBTITLES_DIR` *(default `./scripts/subtitles/main/Release/Final Subs`)* — Source `.ass` directory.
- `SUBTITLE_FORMAT` *(default `srt`)* — `srt`, `vtt`, or `both`.
- `SUBTITLE_WORKERS` *(default `0`)* — Parallel worker pool size (`<= 0` uses `min(4, NumCPU)`).
- `RSS_URL` *(default `https://onepace.net/en/releases/rss.xml`)* and `RSS_ENABLED` *(default `true`)*.
- `RELEASE_WINDOW_DAYS` *(default `7`)* — Release-ahead window in days (`<= 0` disables the age cutoff / unlimited).
- `WATCH_URL` *(default `https://onepace.net/en/watch`)* and `WATCH_ENABLED` *(default `true`)*.
- `LOG_LEVEL` *(default `info`)* and `LOG_FORMAT` *(default `json`)*.
