# Data Pipeline & Scraper

This document covers the **implemented** data pipeline (`v0.3.1`): Google Sheets ingest, Nyaa lookup/cache, pure-Go `.torrent` bencode parser/fetcher, One Pace RSS enrichment, `onepace.net/en/watch` Pixeldrain resolution, TVMaze anime thumbnails, subtitle conversion (`20 MiB` cap), Kai gap-filling, Cloudflare Pages static publishing, and CLI wiring.

## Implementation Status

- **Implemented (Slice 2.1):**
  - [`internal/scraper/types.go`](../internal/scraper/types.go) — Shared spreadsheet/URL constants and DTOs (`SheetDownload`, `SheetEpisode`, `EpisodeMetadata`, `TorrentFile`, `TorrentInfo`, `RSSItem`).
  - [`internal/scraper/sheets.go`](../internal/scraper/sheets.go) — Google Sheets REST v4 client (`SheetsClient`, `ParseReleaseDate`).
  - [`internal/scraper/nyaa.go`](../internal/scraper/nyaa.go) — Rate-limited Nyaa resolver and atomic bidirectional `cache/nyaa.json` cache (`NyaaClient`).
  - [`internal/scraper/torrent.go`](../internal/scraper/torrent.go) — Pure-Go bencode decoder, SHA-1 `infoHash` computation, tracker extraction, CRC32 file matcher, and atomic `.torrent` fetcher/cache (`ParseTorrent`, `MatchCRC32`, `TorrentFetcher`).
- **Implemented (Slice 2.2):**
  - [`internal/scraper/rss.go`](../internal/scraper/rss.go) — Stdlib `encoding/xml` One Pace RSS enrichment parser, index, and gracefully degrading HTTP client (`EpisodeCutKey`, `RSSIndex`, `NewRSSIndex`, `LookupByEpisode`, `LookupExtendedCut`, `ParseRSS`, `RSSClient`, `NewRSSClient`, `Fetch`).
  - [`internal/scraper/testdata/rss_sample.xml`](../internal/scraper/testdata/rss_sample.xml) and [`internal/scraper/rss_test.go`](../internal/scraper/rss_test.go) — Fixture and unit tests covering regular/extended cuts, legacy items without `<dl>`, batch packs, malformed HTML/changelogs, and failure fallbacks.
- **Implemented (Slice 2.3):**
  - [`internal/scraper/subtitles.go`](../internal/scraper/subtitles.go) — `ffmpeg` ASS-to-SRT converter, `{...}` tag stripper, `20 MiB` post-strip cap, language deduplication, relative `static/` paths, and stale `.srt` cleanup (`LangCodes`, `FFmpegRunner`, `SubtitleConverter`, `StripASSTags`, `CleanStaleSubtitles`).
  - [`internal/scraper/kai.go`](../internal/scraper/kai.go) — Legacy-parity anime episode range parser and config loaders (`KaiEpisode`, `KaiDataset`, `LoadKaiDataset`, `LoadArcPrefixes`, `GetCoveredAnimeEpisodes`).
  - [`internal/scraper/runner.go`](../internal/scraper/runner.go) — End-to-end orchestrator (`Run`, `ScrapeOptions`, `ScrapeSummary`, `parseArcOrder`, extended-cut pairing, Kai gap-fill, atomic JSON output writes, stale subtitle pruning).
  - [`cmd/onepace/main.go`](../cmd/onepace/main.go) — `onepace scrape` subcommand wired to environment variables and `SIGINT`/`SIGTERM`. (`serve` is also implemented; see [`OPERATIONS.md`](./OPERATIONS.md).)
- **Implemented (`v0.3.1` enrichment & hosting):**
  - [`internal/scraper/watch.go`](../internal/scraper/watch.go) & [`watch_test.go`](../internal/scraper/watch_test.go) — `onepace.net/en/watch` Next.js RSC parser and rate-limited Pixeldrain redirect resolver with atomic `cache/pixeldrain.json`.
  - [`internal/scraper/thumbnails.go`](../internal/scraper/thumbnails.go) & [`thumbnails_test.go`](../internal/scraper/thumbnails_test.go) — TVMaze One Piece anime (`id=1505`) episode thumbnail fetcher.
  - `cf-pages/assets/one-pace-logo.svg` — Static series logo deployed via Cloudflare Pages at `https://onepace-data.vasujain.me/assets/one-pace-logo.svg` (`Access-Control-Allow-Origin: *`).

---

## Constants & DTOs

Source: [`internal/scraper/types.go`](../internal/scraper/types.go)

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

---

## Live Data Sources

The 6-hour scrape workflow (`.github/workflows/scrape.yml`) combines **5 live upstream sources** plus one static brand asset hosted on Cloudflare Pages:

1. **Google Sheets** (`sheets.go`) — Canonical arc/episode ordering, titles, overviews, release dates, and CRC32 values.
2. **`onepace.net/en/releases/rss.xml`** (`rss.go`) — Torrent URLs/hashes, trackers, audio tracks, subtitle tracks, dubtitles, covered manga chapters, Extended Cuts, `outdated` filtering, and arc-batch packs.
3. **`onepace.net/en/watch`** (`watch.go`) — Extracts Next.js RSC `self.__next_f.push([1,"..."])` payloads (JSON-unescaped), reads nested `downloads[].pixeldrainHref`, and resolves `/go/<slug>?crc32=<HEX>` redirects to `pixeldrain.{net,com}/u/<id>` with a polite `500ms` delay, `429` retry (up to 2 attempts, `Retry-After` capped at `10s` with integer overflow guard), and incremental `cache/pixeldrain.json` filling ~20 IDs/run across 6h CI runs because `onepace.net` soft-redirects after ~20 DC lookups. We **do not** hotlink `onepace.net/_next/static/media/` stills because they return `403` (`vary: referer`).
4. **TVMaze anime `id=1505`** (`thumbnails.go`) — Single HTTP call to `https://api.tvmaze.com/shows/1505/episodes` returns 1,180/1,181 stills, covering **473** One Pace + **2** Crunchyroll Kai = **475/475** episodes. (Avoid `singlesearch?q=one piece`, which resolves to the live-action show `id=46065`.)
5. **`one-pace/one-pace-public-subtitles`** (`subtitles.go`, `.github/workflows/scrape.yml`) — Checked out at `path: scripts/subtitles` to match `SUBTITLES_DIR` (`./scripts/subtitles/main/Release/Final Subs`). Converted `.srt` outputs are capped at **`20 MiB` post-strip** (below Cloudflare Pages' `25 MiB` per-file limit), removing and skipping 21 oversized typesetting `.srt` files (e.g. `EH_4_ara.srt`).

- **Static logo asset:** `cf-pages/assets/one-pace-logo.svg` is copied into `dist-pages/assets/` and served from `https://onepace-data.vasujain.me/assets/one-pace-logo.svg` with `Access-Control-Allow-Origin: *` (referenced by `meta/series/onepace.json`).

---

## End-to-End Pipeline Flow (`scraper.Run`)

Source: [`internal/scraper/runner.go`](../internal/scraper/runner.go)

1. **Config loading:**
   - `parseArcOrder` decodes `config/arcs.json` token-by-token (preserving JSON key order) to assign 1-based `season` numbers and map each arc title to its episode ID prefix (e.g. `"Romance Dawn"` → `"RO"`). Rejects duplicate arc keys.
   - `LoadKaiDataset` reads `config/kai.json` (`infoHash` + ordered `episodes[]`).
2. **Upstream fetch:**
   - `SheetsClient.FetchEpisodes` retrieves canonical arc/episode rows and descriptions (fatal on failure).
   - If `RSS_ENABLED=true`, `RSSClient.Fetch` retrieves `RSS_URL`. Any network/HTTP/size/XML error logs a warning and returns an empty `*RSSIndex` so the scrape continues unaffected.
   - If `WATCH_ENABLED=true`, `WatchClient.FetchIndex` fetches `WATCH_URL` and lazily resolves Pixeldrain redirect IDs into `cache/pixeldrain.json` (warnings only on failure).
   - `TVMazeClient.FetchThumbnails` fetches anime `id=1505` stills in one request (warnings only; returns empty map on failure).
3. **Per-episode assembly (regular variant):**
   - Resolves arc aliases via `canonicalArcName` (`"alabasta"` → `"arabasta"`), validates the canonical arc exists in `config/arcs.json`, and checks `<prefix>_<num>` uniqueness.
   - Resolves the torrent & RSS metadata in 4 steps:
     1. Non-outdated single-episode RSS match by `CRC32` (prefers direct RSS `.torrent` URL, plus Nyaa when `NyaaURL` is present).
     2. Explicit `NyaaURL` fallback via `NyaaClient.ResolveURL` (backwards compatibility).
     3. Lazy single-fetch `batchIndex` scanning `rssIdx.BatchItems()` by `CRC32` inside downloaded batch torrents.
     4. Otherwise logs a warning and skips the episode.
   - Matches target file with `MatchCRC32`; if unmatched, records a warning and skips the episode.
   - Converts matching `.ass` subtitles via `SubtitleConverter.ConvertEpisode` (logs warning and continues without subtitles on failure). Tracks emitted `static/<id>_<lang>.srt` paths in `keepPaths`.
   - Builds the `"regular"` `catalog.StreamVariant` with `source: "onepace"`, merged/deduped trackers (torrent announce list + RSS magnet `tr=`), and RSS metadata (`resolution`, `audioTracks`, `subtitleTracks`, `dubtitles`, `mangaChapters`, plus fallback `animeEpisodes` for non-batch RSS items).
4. **Extended cut pairing (optional 2nd variant):**
   - Checks `rssIdx.LookupExtendedCut(ep.Arc, ep.Number)` and, if aliased (`canonArc != ep.Arc`), `rssIdx.LookupExtendedCut(canonArc, ep.Number)`.
   - If found with a distinct `infoHash` (or distinct `crc32`), fetches the extended torrent via `fetchTorrentWithFallback` (direct RSS `.torrent` URL → Nyaa link → Nyaa `LookupIDByHash`).
   - Matches the extended file via `matchExtendedFile` (CRC32 → single-file → first `.mkv`/`.mp4`/`.avi`/`.webm` → `Files[0]`).
   - Appends a second `StreamVariant` with `variant: "extended"` and `source: "onepace"`, reusing the episode's `subs`. Extended-cut fetch or match failures log a warning and keep the regular variant.
5. **Coverage tracking & Kai gap-fill:**
   - Logs a warning if `len(sheetEps) > 0 && summary.OnePaceEpisodes == 0`.
   - Parses each One Pace episode's `animeEpisodes` via `GetCoveredAnimeEpisodes` into `coveredAnime`.
   - Iterates `kai.Episodes` in slice order: skips entries without `anime_episodes`, skips episodes whose parsed anime numbers are empty or fully covered, validates the Kai arc exists in `config/arcs.json`, appends at `maxEpBySeason[season] + 1` with `source: "kai"` and `fileIdx: &i` (slice index preserved).
6. **Output & cleanup:**
   - Sorts `videos[]` by `(Season, Episode)`.
   - Atomically writes `data/index.json` (`schemaVersion: 1`, `generatedAt` UTC RFC3339, `episodes` map) and `meta/series/onepace.json` (`buildSeriesMeta(videos)`). (`catalog/series/seriesCatalog.json` is seeded and not regenerated by `Run`.)
   - Calls `CleanStaleSubtitles(staticDir, keepPaths)` to delete orphaned `*.srt` files.
   - Atomically writes `version.json` (`DataVersionManifest`: `schemaVersion: 1`, `generatedAt`, `episodes`, and `files` map with lowercase SHA-256 digest and byte size for `data/index.json`, `meta/series/onepace.json`, and `catalog/series/seriesCatalog.json` when present) for remote `ETag`/SHA-256 sync consumers.
   - Logs a `ScrapeSummary` (`episodes`, `onePaceEpisodes`, `kaiEpisodes`, `extendedVariants`, `rssEnriched`, `removedSubtitles`, `warnings`).

---

## Stage Details

### Google Sheets Ingest ([`sheets.go`](../internal/scraper/sheets.go))

- Plain `net/http` (`15s` timeout) against `spreadsheets.get` with `includeGridData=true` and `fields=sheets(properties.title,data.rowData.values(formattedValue,hyperlink))`.
- Fetches `DESCRIPTIONS` (`A2:D`) concurrently with `EPISODES` overview (`B2:B`); extracts hyperlinked arc titles stripping `\s+\((TBR|WIP)\)$`; batch-fetches all arc tabs as `'<title>'!B2:G` (escaping `'` → `''`).
- Episode numbers come from raw row index (`rowIdx + 1`). Rows with neither a plain-text `CRC32` nor a torrent hyperlink in column `G` (and titles matching ` \(G8\)$`) are skipped while preserving subsequent row-index numbers; rows with a plain-text `CRC32` are kept even when `hyperlink == ""`.
- `lookupArcMeta` checks `arcAliases` (`"alabasta"` → `"arabasta"`) so Sheets descriptions attach to canonical arc names.
- `ParseReleaseDate` tries common ISO, slash, and English month layouts (zero `time.Time` if empty/unparseable).
- `SheetsClient.redact` applies `logging.RedactAuth`, strips `key=<value>` params, and replaces raw or URL-escaped `APIKey` with `[REDACTED]` in all error messages.

### Nyaa Lookup & Cache ([`nyaa.go`](../internal/scraper/nyaa.go))

- Default `15s` timeout, `4 MiB` response cap, `1 req/s` context-aware rate limiter, `User-Agent: onepace-debrid/1.0`.
- Supports `<BaseURL>/view/<id>` (`<kbd>([0-9a-fA-F]{40})</kbd>`) and `<BaseURL>/?q=<hash>` (follows redirect to `/view/<id>` and validates hash match when 40 hex chars).
- Stores lowercase bidirectional mappings (`nyaaID ↔ infoHash`) in `<CacheDir>/nyaa.json` guarded by `sync.Mutex` and written via `writeFileAtomic`. Failed lookups are never cached.

### Torrent Bencode Parser & Fetcher ([`torrent.go`](../internal/scraper/torrent.go))

- Pure-Go stdlib bencode decoder (`ParseTorrent`): zero external deps (`CGO_ENABLED=0`), max depth `64`, rejects leading zeros, trailing bytes, non-string dict keys, and negative lengths.
- Computes lowercase SHA-1 `infoHash` from raw `info` dict bytes; supports single-file (`fileIdx = nil`) and multi-file (`&file.Index`) torrents; flattens and deduplicates `announce` + `announce-list` trackers.
- `MatchCRC32`: case-insensitive suffix match against `[<crc32>].mkv`.
- `TorrentFetcher.Fetch`: validates 40-hex `infoHash`, checks `<CacheDir>/<infoHash>.torrent` first (verifying hash), otherwise tries provided `downloadURLs` in order (`1 req/s`, `15s` timeout, `16 MiB` cap) and caches raw bytes atomically.

### RSS Enrichment ([`rss.go`](../internal/scraper/rss.go))

- Stdlib `encoding/xml` supporting default RSS and `torrent:` (`http://xmlns.ezrss.it/0.1/`) namespaces.
- Extracts `torrent:infoHash` (lowercase), `torrent:magnetURI` (`tr=` trackers + `dn=` CRC32 fallback), `torrent:fileName`, `<enclosure url="...">` (preferring `type="application/x-bittorrent"`), `<category>` (`cut/regular` / `cut/extended` with title fallback supporting both ` - Extended Cut` and short ` Extended`), `<link>`, and `<pubDate>`.
- Flags `<category>outdated</category>` items and skips indexing them; preserves first/newest keys in `ByInfoHash`, `ByCRC32`, and `ByEpisodeCut` (no overwrite by older entries).
- Parses CRC32 (`\[([0-9A-Fa-f]{8})\]`, uppercased) from title → magnet `dn=` → `torrent:fileName`.
- Parses `<description>` CDATA `<dl><dt>/<dd>` metadata (`Covered manga chapters`, `Covered anime episodes`, `Resolution`, `Subtitle tracks`, `Dubtitles`, `Audio tracks`), tolerates malformed HTML/`<details>` changelogs, and normalizes en/em-dashes (`–`/`—`) to `-`.
- Batch items (ranges like `01-24`, arc-batch packs such as `Wano Act 1` ending in ` act`, or non-outdated entries without CRC32/non-`.mkv`) are marked `IsBatch = true`, excluded from `ByEpisodeCut`, and exposed via `BatchItems()`.
- `RSSClient` (`15s` timeout, `8 MiB` cap) logs `slog.Warn` and returns an empty `*RSSIndex` on any fetch/parse failure.

### Watch Page & Pixeldrain Resolver ([`watch.go`](../internal/scraper/watch.go))

- Fetches `https://onepace.net/en/watch` (`16 MiB` cap) and unescapes Next.js RSC `self.__next_f.push([1,"..."])` string chunks; falls back to raw HTML if none are present.
- Parses part objects including nested `downloads[].pixeldrainHref` and normalizes `\u0026`, `\/`, and HTML entities.
- Resolves `/go/<slug>?crc32=<HEX>` with `http.ErrUseLastResponse` (no body download) matching `^https?://(?:www\.)?pixeldrain\.(?:net|com)/u/([A-Za-z0-9]+)`.
- Enforces `defaultWatchDelay = 500ms`, retries HTTP `429` up to `2` times honoring `Retry-After` seconds or HTTP dates (capped at `10s`, guarding against integer overflow via `secs > int(maxRetryAfter/time.Second)`).
- Persists resolved IDs atomically in `<CacheDir>/pixeldrain.json` (failures never cached). CI restores `cache/` across 6-hour runs so the map fills incrementally (~20/run) around `onepace.net`'s soft redirect after ~20 DC lookups.
- **No still hotlinking:** `onepace.net/_next/static/media/` stills return `403` (`vary: referer`), so episode thumbnails come from TVMaze instead.

### TVMaze Thumbnails ([`thumbnails.go`](../internal/scraper/thumbnails.go))

- Single request (`15s` timeout, `16 MiB` cap) to `https://api.tvmaze.com/shows/1505/episodes` (explicit anime show `id=1505`, not the live-action `id=46065`).
- Maps 1-based anime episode numbers to `image.original` (falling back to `image.medium`).
- Gracefully degrades to an empty map with a warning on any fetch/status/JSON error.

### Subtitles Converter ([`subtitles.go`](../internal/scraper/subtitles.go))

- CI checks out `one-pace/one-pace-public-subtitles` with `path: scripts/subtitles` so `SUBTITLES_DIR` (`./scripts/subtitles/main/Release/Final Subs`) resolves cleanly.
- Maps all 12 legacy language names verbatim via `LangCodes`: `Alternate`/`English`/`Extended` → `eng`, `Arabic` → `ara`, `Deutsch` → `ger`, `French` → `fre`, `Italian` → `ita`, `Japanese` → `jpn`, `Polish` → `pol`, `Portugues` → `por`, `Spanish` → `spa`, `Turkish` → `tur`.
- Directory entries are sorted deterministically (`sort.Strings`) and filtered to `.ass` files containing ` <arcTitle> <ep:02d> `.
- Language name defaults to `"English"` unless matched by `\] ([^\[\]]+?)(?: Extended)?\.ass$`. Duplicate ISO-639-2 codes per episode are skipped (first in sorted order wins).
- Invokes pluggable `FFmpegRunner` (defaults to `ffmpeg -y -i <inputASS> <outputSRT>`), strips `{...}` ASS override blocks via `StripASSTags`, enforces `maxSubtitleBytes = 20 * 1024 * 1024` (`20 MiB` post-strip cap for Cloudflare Pages' `25 MiB` per-file limit — deletes oversized `.srt` files like `EH_4_ara.srt`, logs a warning, and omits them; skips 21 oversized typesetting `.srt`s in live runs), and emits relative `static/<id>_<lang>.srt` paths (no hardcoded domain).
- Missing or empty `SubtitlesDir` returns `nil, nil` gracefully.
- `CleanStaleSubtitles` deletes any `*.srt` in `StaticDir` whose `static/<name>` path is absent from `keepPaths` (ignores missing `StaticDir`).
- **Known non-blocking caveat:** `ffmpeg` writes directly to `outputPath` before `StripASSTags` reads it back and overwrites it via `writeFileAtomic`. If `ffmpeg` fails mid-write, a partial `.srt` can sit at `outputPath` until the next run or stale cleanup (it is excluded from `keepPaths`).

### Kai Gap-Filler ([`kai.go`](../internal/scraper/kai.go))

- `GetCoveredAnimeEpisodes` ports legacy `scripts/utils.ts` verbatim: normalizes `\u00a0`/`\u202f` NBSP to ASCII space before stripping `Ep.\s*`, ` (Intro)`, and `\n`; splits on `, ?`; expands single numbers and `min-max` ranges (deduplicating); skips `Episode of (Nami|Luffy|Merry|Sabo|East Blue|Sky Island)` specials and `.+ \(movie \d+\)` movies; returns an error on unknown tokens or inverted ranges.
- `config/kai.json` contains a title-only placeholder entry (`"Natural Born King"`) at slice index `66` with no `anime_episodes`. The runner skips it for gap-filling while keeping it in place so subsequent entries preserve their exact `fileIdx` offset against the Kai batch torrent.

---

## CLI Wiring (`onepace scrape`)

Source: [`cmd/onepace/main.go`](../cmd/onepace/main.go)

- Loads optional `.env` via `godotenv.Load()` and handles `SIGINT`/`SIGTERM` via `signal.NotifyContext`.
- Environment variables:
  - `GOOGLE_API_KEY` (required)
  - `DATA_DIR` (default `"."`; cache at `<DATA_DIR>/cache`, outputs under `<DATA_DIR>/data/`, `<DATA_DIR>/meta/`, `<DATA_DIR>/static/`)
  - `SUBTITLES_DIR` (default `"./scripts/subtitles/main/Release/Final Subs"`)
  - `RSS_URL` (default `scraper.DefaultRSSURL`)
  - `RSS_ENABLED` (default `true`)
  - `WATCH_URL` (default `scraper.DefaultWatchURL`)
  - `WATCH_ENABLED` (default `true`)
  - `LOG_LEVEL` (default `"info"`)
  - `LOG_FORMAT` (default `"json"`)
- `onepace serve` is also implemented; see [`OPERATIONS.md`](./OPERATIONS.md).

---

## Invariants & Failure Modes

| Condition | Behavior |
|---|---|
| Unknown arc in Sheets or Kai (`config/arcs.json`) | Fatal error (scrape aborts before writing outputs) |
| Duplicate arc key in `config/arcs.json` | Fatal error |
| Duplicate episode ID (`<prefix>_<num>`) | Fatal error |
| Google Sheets / Nyaa / regular torrent fetch failure | Fatal error (no partial JSON written) |
| RSS fetch, HTTP error, timeout, or invalid XML | Non-fatal warning; falls back to empty `*RSSIndex` |
| Watch page / Pixeldrain redirect failure or `429` | Non-fatal warning (capped at 10 warns); uncached failures skipped |
| TVMaze fetch/status/JSON failure | Non-fatal warning; continues without thumbnails |
| Converted `.srt` exceeds `20 MiB` post-strip | Non-fatal warning; oversized file removed and omitted |
| Regular episode CRC32 missing in torrent | Non-fatal warning; episode skipped |
| Subtitle dir missing or empty | Silent no-op (`nil, nil`) |
| Subtitle `ffmpeg` conversion error | Non-fatal warning; episode kept without subtitles |
| Extended cut torrent fetch/match failure | Non-fatal warning; regular variant kept |
| Invalid `animeEpisodes` range (One Pace or Kai) | Non-fatal warning; episode kept (Kai entry skipped) |
| Unreferenced `*.srt` in `static/` | Removed after output writes via `CleanStaleSubtitles` |

---

## Live Parity Status

- **`v0.3.1` TVMaze & subtitles verified:**
  - TVMaze anime `id=1505` returns 1,180/1,181 stills in one call, attaching **475/475** thumbnails (**473** One Pace + **2** Crunchyroll Kai).
  - `one-pace/one-pace-public-subtitles` checkout fixed (`path: scripts/subtitles`); `20 MiB` post-strip cap skips 21 oversized typesetting `.srt`s (e.g. `EH_4_ara.srt`) to stay under Cloudflare Pages' `25 MiB` per-file limit.
  - Pixeldrain IDs accumulate incrementally in `cache/pixeldrain.json` (~20/run across 6h CI runs).
- **Live Parity v3 verified** (earlier isolated scratch run against live Google Sheets + RSS, `SUBTITLES_DIR=/nonexistent`, 0 secret leaks):
  - **474** total episodes (**472** One Pace + **2** Kai: `PEN_7`, `SK_26`).
  - **472/472** One Pace episodes RSS-enriched.
  - **12** Extended Cut variants (`AR_5`, `AR_10`, `EH_8`, `EH_13`, `EH_14`, `EH_19`, `EH_21`, `RM_2`, `WA_2`, `WA_49`, `WA_55`, `WA_62`).
  - **21/21** Arabasta episodes with real titles/overviews; **8/8** `WA_5..12` resolved; **0** `AL_22`/`AL_23` Kai duplicates.
  - **3** genuine upstream CRC mismatches warned & skipped (`SK_14`, `PEN_5`, `PH_13`).
- **Legacy baseline (from [`PLAN.md`](./PLAN.md) §3.3):** Legacy `/home/vasu/personal/onepace-stremio-debrid` contains `463` meta videos, `465` stream files (`4` orphans: `BA_9`, `SK_26`, `SK_27`, `SK_28`), and `2` meta videos without streams (`PH_13`, `WA_1`).
- **Subtitles checkout:** `SUBTITLES_DIR` was absent during the scratch run (`/nonexistent`); re-run with `one-pace-public-subtitles` present to verify `.srt` generation parity.
