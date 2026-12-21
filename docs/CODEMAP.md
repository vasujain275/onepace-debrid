# Code Map — `onepace-debrid`

> **Status:** Covers implemented packages through **Slice 3.2 (Phase 3 complete)**. Unbuilt slices are listed separately under [Planned Packages](#planned-packages-not-yet-implemented).

## Repository Root

| File / Directory | Purpose |
|---|---|
| `go.mod`, `go.sum` | Module `github.com/vasujain275/onepace-debrid` (Go 1.25, `godotenv` direct, `chi/v5` indirect until Slice 4.1). |
| `Taskfile.yaml`, `.air.toml`, `.env.example`, `.gitignore` | Local task runner, live-reload config, env template, and ignore rules (`bin/`, `cache/`, `.env`, `scripts/subtitles/`). |
| `config/arcs.json` | Seeded ordered arc-title → episode-ID-prefix map (37 arcs; JSON key order defines `season` numbers). |
| `config/kai.json` | Seeded One Piece Kai batch dataset (83 entries; placeholder `"Natural Born King"` at index `66` preserves `fileIdx`). |
| `catalog/series/seriesCatalog.json` | Seeded Stremio series catalog payload. |

## Implemented Packages

### CLI Entrypoint (`cmd/onepace/`)

| File | Responsibility & Key Symbols |
|---|---|
| [`cmd/onepace/main.go`](../cmd/onepace/main.go) | Loads optional `.env`; implements `version` and `scrape` (`GOOGLE_API_KEY`, `DATA_DIR`, `SUBTITLES_DIR`, `RSS_URL`, `RSS_ENABLED`, `LOG_LEVEL`, `LOG_FORMAT`, `SIGINT`/`SIGTERM`). `serve` is a stub pending Slice 4.1. |

### `internal/env`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/env/env.go`](../internal/env/env.go) | Typed environment readers: `GetString`, `GetInt`, `GetBool`, `GetDuration`, `RequireString`. |
| [`internal/env/env_test.go`](../internal/env/env_test.go) | Table-driven unit tests for all env helpers. |

### `internal/logging`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/logging/logger.go`](../internal/logging/logger.go) | `slog` setup: `ParseLevel`, `New` (`json` or `text`). |
| [`internal/logging/redact.go`](../internal/logging/redact.go) | Secret/token scrubbing: `RedactURL` (masks `/c/<token>` and query/fragment strings), `RedactAuth` (masks `Bearer` headers and `token=` params). |
| [`internal/logging/redact_test.go`](../internal/logging/redact_test.go) | Unit tests for URL and auth redaction. |

### `internal/catalog`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/catalog/types.go`](../internal/catalog/types.go) | Shared JSON contracts for scraper and server: `Index`, `EpisodeEntry`, `StreamVariant`, `SubtitleRef`, `CatalogResponse`, `CatalogItem`, `MetaResponse`, `Meta`, `Video`. |
| [`internal/catalog/store.go`](../internal/catalog/store.go) | `Store` backed by `atomic.Pointer[snapshot]`, `NewStore`, `Load(dataDir)` (reads `catalog/series/seriesCatalog.json`, `meta/series/onepace.json`, `data/index.json`; validates non-empty `Episodes`; preserves previous snapshot on failed reload), lock-free nil-safe reads (`Catalog`, `Meta`, `Episode`, `Variant`, `Stats`, `Loaded`), sentinels `ErrNotLoaded`, `ErrEmptyIndex`. |
| [`internal/catalog/store_test.go`](../internal/catalog/store_test.go) | Unit tests covering loading, atomic swap/failed-reload preservation, concurrent reads/reloads, search filtering, and variant fallback. |

### `internal/assets`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/assets/assets.go`](../internal/assets/assets.go) | Embeds `caching.mp4` via `//go:embed caching.mp4` as `CachingMP4 []byte`. |
| [`internal/assets/caching.mp4`](../internal/assets/caching.mp4) | Status video (`19,910` bytes, 6s 1280×720 H.264 + silent AAC, faststart `moov` before `mdat`, Grand Line `#0B1320`/`#C81E1E`/`#EAB308`/`#F2E6C9` card). |
| [`internal/assets/assets_test.go`](../internal/assets/assets_test.go) | Validates embedded MP4 payload. |

### `internal/security`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/security/config_token.go`](../internal/security/config_token.go) | `SeedMode`, `UserConfig`, `EditableConfig`, `DefaultUserConfig`, `ParseSecret`, `UserConfig.Validate`, `ConfigCodec` (`v1p.` base64url / `v1e.` AES-256-GCM + optional HMAC suffix), `DecodeForEdit`, `maskTorBoxKey`. |
| [`internal/security/hmac.go`](../internal/security/hmac.go) | Domain-separated HMAC-SHA256 signing/verification (`deriveHMACKey`, `signPayload`, `verifyPayloadSignature`) and `constantTimePasswordMatch`. |
| [`internal/security/errors.go`](../internal/security/errors.go) | Sentinel error definitions for token/secret validation failures. |
| [`internal/security/security_test.go`](../internal/security/security_test.go) | Table-driven tests covering encryption, tampering, HMAC enforcement, password checks, validation, and masked edit decoding. |

### `internal/scraper`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/scraper/types.go`](../internal/scraper/types.go) | Spreadsheet/URL constants and DTOs (`SheetDownload`, `SheetEpisode`, `EpisodeMetadata`, `TorrentFile`, `TorrentInfo`, `RSSItem`). |
| [`internal/scraper/sheets.go`](../internal/scraper/sheets.go) | Google Sheets REST v4 client (`SheetsClient`, `FetchEpisodes`, `ParseReleaseDate`, secret redaction). |
| [`internal/scraper/nyaa.go`](../internal/scraper/nyaa.go) | Rate-limited Nyaa resolver (`NyaaClient`) and atomic bidirectional `cache/nyaa.json` persistence (`writeFileAtomic`). |
| [`internal/scraper/torrent.go`](../internal/scraper/torrent.go) | Pure-Go bencode decoder (`ParseTorrent`), SHA-1 `infoHash`, tracker extraction, `MatchCRC32`, and atomic `TorrentFetcher`. |
| [`internal/scraper/rss.go`](../internal/scraper/rss.go) | One Pace RSS XML parser/indexer (`ParseRSS`, `RSSIndex`, `EpisodeCutKey`, `LookupByEpisode`, `LookupExtendedCut`) and gracefully degrading `RSSClient`. |
| [`internal/scraper/subtitles.go`](../internal/scraper/subtitles.go) | `ffmpeg` ASS→SRT converter (`SubtitleConverter`, `FFmpegRunner`, 12 `LangCodes`), `StripASSTags`, relative `static/` paths, and `CleanStaleSubtitles`. |
| [`internal/scraper/kai.go`](../internal/scraper/kai.go) | `KaiEpisode`, `KaiDataset`, `LoadKaiDataset`, `LoadArcPrefixes`, and legacy-parity `GetCoveredAnimeEpisodes`. |
| [`internal/scraper/runner.go`](../internal/scraper/runner.go) | End-to-end orchestrator (`Run`, `ScrapeOptions`, `ScrapeSummary`, `parseArcOrder`, extended cuts, Kai gap-fill, atomic `data/index.json` + `meta/series/onepace.json` writes). |
| `internal/scraper/*_test.go` + `testdata/rss_sample.xml` | Unit tests for Sheets, Nyaa, torrent bencode, RSS, subtitles, Kai, and runner orchestration. |

### `internal/debrid`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/debrid/types.go`](../internal/debrid/types.go) | `Provider` interface, `SeedMode` (`1`/`2`/`3`), `CachedResult`, `TorrentFile`, `TorrentInfo`, sentinels (`ErrUnauthorized`, `ErrRateLimited`, `ErrNotCached`, `ErrNotReady`, `ErrFileNotFound`). |
| [`internal/debrid/cache.go`](../internal/debrid/cache.go) | Thread-safe `Cache` keyed solely by lowercase `infoHash` (never API key); default `5m` cached / `1m` uncached TTLs, max `4096` entries with expired-then-oldest eviction. |
| [`internal/debrid/matcher.go`](../internal/debrid/matcher.go) | 5-step `MatchFile` (`[CRC32]` → basename → unique `FileSize` → single-file → `FileIdx` bounds → `ErrFileNotFound`). |
| [`internal/debrid/cache_test.go`](../internal/debrid/cache_test.go), [`internal/debrid/matcher_test.go`](../internal/debrid/matcher_test.go) | Unit tests for cache TTL/eviction/normalization and all `MatchFile` branches. |

### `internal/debrid/torbox`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/debrid/torbox/client.go`](../internal/debrid/torbox/client.go) | TorBox REST v1 `Client` (`VerifyKey`, `CheckCached` in batches of `100`, `ListTorrents`, `GetTorrent`, multipart `CreateTorrent` w/ `DOWNLOAD_NOT_CACHED`→`ErrNotCached`, `RequestDownloadLink` w/ `redirect=false` and redirect suppression, `15s` timeout, `16 MiB` response cap, `scrub()`, non-wrapping `wrapNetErr`). |
| [`internal/debrid/torbox/client_test.go`](../internal/debrid/torbox/client_test.go) | `httptest` unit tests covering batching, error mapping, `redirect=false`, and zero API-key leakage. |

## Documentation (`docs/`)

| File | Purpose |
|---|---|
| [`docs/README.md`](./README.md) | Documentation index and current slice status. |
| [`docs/PLAN.md`](./PLAN.md) | Master implementation plan, shared contracts, and slice completion tracker. |
| [`docs/ARCHITECTURE.md`](./ARCHITECTURE.md) | Architectural decisions and component status. |
| [`docs/SECURITY.md`](./SECURITY.md) | Config token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, TorBox/cache isolation, and planned HTTP controls. |
| [`docs/DATA-PIPELINE.md`](./DATA-PIPELINE.md) | End-to-end scraper pipeline, invariants, failure modes, and parity status. |
| [`docs/CODEMAP.md`](./CODEMAP.md) | This file. |

## Planned Packages (Not Yet Implemented)

| Slice | Path | Planned Role |
|---|---|---|
| 4.1 | `internal/middleware/`, `internal/addon/`, `cmd/onepace/api.go` | `chi` HTTP server, CORS, redacted request logger, rate limiter, Stremio/Nuvio endpoints, lazy `/play`, `SIGHUP` + `/admin/reload`. |
| 4.2 | `internal/configure/` | One Piece `templ` + vendored `htmx` configure UI and embedded CSS/JS assets. |
| 5.1 | `Dockerfile`, `docker-compose.yaml`, `.github/workflows/` | Multi-stage static image, compose setup, CI checks, and hourly scrape workflow. |
| 5.2 | E2E tests, `docs/QA-CHECKLIST.md` | End-to-end acceptance suite and manual Stremio/Nuvio QA docs. |
