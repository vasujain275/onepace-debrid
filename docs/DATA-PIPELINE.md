# Data Pipeline & Ingest Status

This document distinguishes the **implemented** Slice 2.1 ingest layer from **planned** enrichment, subtitle, Kai, and runner components.

## Implementation Status

- **Implemented (Slice 2.1):**
  - [`internal/scraper/types.go`](../internal/scraper/types.go) — Shared spreadsheet/URL constants and DTOs (`SheetDownload`, `SheetEpisode`, `EpisodeMetadata`, `TorrentFile`, `TorrentInfo`, `RSSItem`).
  - [`internal/scraper/sheets.go`](../internal/scraper/sheets.go) — Google Sheets REST v4 client (`SheetsClient`, `ParseReleaseDate`).
  - [`internal/scraper/nyaa.go`](../internal/scraper/nyaa.go) — Rate-limited Nyaa resolver and atomic bidirectional `cache/nyaa.json` cache (`NyaaClient`).
  - [`internal/scraper/torrent.go`](../internal/scraper/torrent.go) — Pure-Go bencode decoder, SHA-1 `infoHash` computation, tracker extraction, CRC32 file matcher, and atomic `.torrent` fetcher/cache (`ParseTorrent`, `MatchCRC32`, `TorrentFetcher`).
- **Planned (Slice 2.2):** One Pace RSS enrichment (`internal/scraper/rss.go`).
- **Planned (Slice 2.3):** Subtitles `ffmpeg` converter (`internal/scraper/subtitles.go`), Kai gap-filler (`internal/scraper/kai.go`), scrape runner (`internal/scraper/runner.go`), and `onepace scrape` CLI wiring in `cmd/onepace/main.go`.

---

## Constants & DTOs (Implemented)

Source: [`internal/scraper/types.go`](../internal/scraper/types.go)

| Constant | Value |
|---|---|
| `EpisodesSpreadsheetID` | `1HQRMJgu_zArp-sLnvFMDzOyjdsht87eFLECxMK858lA` |
| `DescriptionsSpreadsheetID` | `1M0Aa2p5x7NioaH9-u8FyHq6rH3t5s6Sccs8GoC6pHAM` |
| `DefaultSheetsBaseURL` | `https://sheets.googleapis.com/v4/spreadsheets` |
| `DefaultNyaaBaseURL` | `https://nyaa.si` |
| `DefaultRSSURL` | `https://onepace.net/en/releases/rss.xml` |

`RSSItem` is defined here as the forward contract for Slice 2.2 (`internal/scraper/rss.go` is not yet implemented).

---

## Google Sheets Ingest (Implemented)

Source: [`internal/scraper/sheets.go`](../internal/scraper/sheets.go)

- Uses plain `net/http` (no Google SDK) with a `15s` timeout against `spreadsheets.get` with `includeGridData=true` and `fields=sheets(properties.title,data.rowData.values(formattedValue,hyperlink))`.
- **Fetch flow (`SheetsClient.FetchEpisodes`):**
  1. Fetches `DESCRIPTIONS` (`A2:D`) concurrently with the `EPISODES` overview (`B2:B`); cancels the shared request context on failure.
  2. Extracts hyperlinked arc titles from overview `B2:B`, stripping trailing status tags via `\s+\((TBR|WIP)\)$`.
  3. Batch-fetches all arc tabs in one request as `'<title>'!B2:G`, escaping single quotes (`'` → `''`).
  4. Merges `EpisodeMetadata` (`Title` when non-empty, and `Overview`) onto matching `(arcName, epNum)` entries.
- **Row filtering & numbering:**
  - Episode numbers come from raw row index (`rowIdx + 1`).
  - Rows without a torrent hyperlink in column `G` (index `5` within `B2:G`) are skipped, and episodes whose title matches ` \(G8\)$` are skipped — both preserve raw row-index numbering for subsequent rows.
- **Date parsing:** `ParseReleaseDate` tries common ISO, slash, and English month layouts and returns zero `time.Time` on empty or unparseable values.
- **Secret safety:** `SheetsClient.redact` applies `logging.RedactAuth`, strips `key=<value>` query params, and replaces raw or URL-escaped `APIKey` occurrences with `[REDACTED]` in all error messages.

---

## Nyaa Lookup & Cache (Implemented)

Source: [`internal/scraper/nyaa.go`](../internal/scraper/nyaa.go)

- `NyaaClient` (default `15s` HTTP timeout, `4 MiB` response read cap, `1 req/s` context-aware rate limiter, `User-Agent: onepace-debrid/1.0`) supports:
  - `<BaseURL>/view/<id>` — extracts `<kbd>([0-9a-fA-F]{40})</kbd>` from HTML.
  - `<BaseURL>/?q=<hash>` — follows redirects to `<BaseURL>/view/<id>`, validates `<kbd>` hash matches `queryHash` when 40 hex chars (falling back to the 40-hex query hash if `<kbd>` is absent).
  - `LookupIDByHash(ctx, infoHash)` and `DownloadURL(nyaaID)` (`<BaseURL>/download/<id>.torrent`).
- All cached keys and values are normalized lowercase.
- **Persistence:** Bidirectional mapping (`nyaaID -> infoHash` and `infoHash -> nyaaID`) stored in `<CacheDir>/nyaa.json`, guarded by a `sync.Mutex` and written atomically via temp file + `chmod 0644` + `os.Rename` (`writeFileAtomic`).
- Failed HTTP requests, non-200 responses, missing redirects, hash mismatches, and unresolvable missing `<kbd>` hashes (non-40-hex searches or `/view/` pages) are never cached.

---

## Torrent Bencode Parser & Fetcher (Implemented)

Source: [`internal/scraper/torrent.go`](../internal/scraper/torrent.go)

- **Pure-Go stdlib bencode decoder** (`ParseTorrent`):
  - Zero external bencode dependencies (`CGO_ENABLED=0` friendly).
  - Enforces max nesting depth `64`, rejects leading zeros in ints/string lengths, trailing bytes, non-string dict keys, and negative lengths.
  - Captures the exact raw `info` dictionary byte span to compute lowercase SHA-1 `infoHash`.
  - Supports both multi-file torrents (`info.files`, joining `path[]` segments with `/`) and single-file torrents (`info.length`, `Index: 0`, `Name: info.name`).
  - Flattens and deduplicates tracker URLs from `announce` and `announce-list` tiers while preserving order.
- **CRC32 matching (`MatchCRC32`):**
  - Case-insensitive suffix match against `[<crc32>].mkv`.
  - Returns `fileIdx = nil` for single-file torrents and `&file.Index` for multi-file torrents.
- **Fetching & caching (`TorrentFetcher.Fetch`):**
  - Validates non-empty `infoHash` is exactly 40 hex chars (normalized lowercase).
  - Reads `<CacheDir>/<infoHash>.torrent` first and verifies the parsed `infoHash` matches.
  - Otherwise tries provided direct `downloadURLs` in order (rate-limited at `1 req/s`, `15s` timeout, `16 MiB` max file size), verifies `infoHash` when non-empty, and caches exact raw bytes atomically via `writeFileAtomic`.

---

## Planned Pipeline Stages (Not Yet Implemented)

- **RSS Enrichment (Slice 2.2 — `internal/scraper/rss.go`):** Fetch and parse `https://onepace.net/en/releases/rss.xml` using stdlib `encoding/xml` to extract resolution, audio/subtitle tracks, dubtitles, manga chapters, anime episodes, `cut` (`regular` / `extended`), CRC32, `infoHash`, trackers, and direct `.torrent` URLs; gracefully degrade on HTTP/XML errors.
- **Subtitles Converter (Slice 2.3 — `internal/scraper/subtitles.go`):** Convert `.ass` subtitles to `.srt` via `ffmpeg`, strip `{...}` ASS tags, map legacy language names, emit relative `static/<id>_<lang>.srt` paths, deduplicate languages, and remove stale `.srt` files.
- **Kai Gap-Filler (Slice 2.3 — `internal/scraper/kai.go`):** Port anime range parsing (`Episode of ...` specials and movie skip rules) and fill uncovered episodes from `config/kai.json` with `source: "kai"`.
- **Scrape Runner & CLI Wiring (Slice 2.3 — `internal/scraper/runner.go`, `cmd/onepace/main.go`):** Orchestrate Sheets + optional RSS + torrent matching + extended cuts + subtitles + Kai, validate invariants, atomically write `data/index.json` and `meta/series/onepace.json`, and wire `onepace scrape` to env vars (`GOOGLE_API_KEY`, `SUBTITLES_DIR`, `RSS_URL`, `RSS_ENABLED`, `DATA_DIR`).
