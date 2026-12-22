# Code Map — `onepace-debrid`

> **Status:** Covers implemented packages, Cloudflare Pages static feed & logo assets, Docker, and GitHub Actions workflows (`v0.3.1`).

## Repository Root

| File / Directory | Purpose |
|---|---|
| `go.mod`, `go.sum` | Module `github.com/vasujain275/onepace-debrid` (Go `1.26.0`; `godotenv` `v1.5.1`, `github.com/a-h/templ` `v0.3.1118`, and `github.com/go-chi/chi/v5` `v5.5.0` direct). |
| `Taskfile.yaml`, `.air.toml`, `.env.example`, `.gitignore` | Local task runner, live-reload config, env template, and ignore rules (`bin/`, `cache/`, `.env`, `scripts/subtitles/`). |
| `Dockerfile`, `.dockerignore`, `docker-compose.yaml` | Multi-stage static image (`golang:1.26-alpine` → `alpine:3.21`, UID `10001`, `/healthz`, `17MB`), build exclusions, and Compose service definition. |
| `VERSION` | Single-line release version (`v0.3.1`); changes on `main` trigger GHCR release automation. |
| `wrangler.toml`, `cf-pages/`, `cf-pages/assets/` | Cloudflare Pages project config (`onepace-data`, output `./dist-pages`), static headers/index (`_headers`, `index.html`), and `cf-pages/assets/one-pace-logo.svg` (`CORS *`). |
| `.github/workflows/ci.yml`, `.github/workflows/scrape.yml`, `.github/workflows/release-version.yml` | CI verification (`contents: read`: `templ` drift, `gofmt`, `vet`, `-race`, build, Docker), 6-hour catalog scrape & Cloudflare Pages Direct Upload (`contents: read, deployments: write`, FFmpeg, optional `stdin` Bearer reload webhook), and versioned multi-arch GHCR release (`linux/amd64,linux/arm64`, annotated tag, GitHub Release, stable `:latest` promotion). |
| `config/arcs.json` | Seeded ordered arc-title → episode-ID-prefix map (37 arcs; JSON key order defines `season` numbers). |
| `config/kai.json` | Seeded One Piece Kai batch dataset (83 entries; placeholder `"Natural Born King"` at index `66` preserves `fileIdx`). |
| `catalog/series/seriesCatalog.json` | Seeded Stremio series catalog payload. |

## Implemented Packages

### CLI Entrypoint (`cmd/onepace/`)

| File | Responsibility & Key Symbols |
|---|---|
| [`cmd/onepace/main.go`](../cmd/onepace/main.go) | Loads optional `.env`; implements `version`, `serve` (calls `NewApplication` + `app.Run` with `SIGINT`/`SIGTERM`), and `scrape` (`GOOGLE_API_KEY`, `DATA_DIR`, `SUBTITLES_DIR`, `RSS_URL`, `RSS_ENABLED`, `LOG_LEVEL`, `LOG_FORMAT`, `SIGINT`/`SIGTERM`). |
| [`cmd/onepace/api.go`](../cmd/onepace/api.go) | `Application`, `NewApplication(version)` (env config with `TRUST_PROXY=true`, `RATE_LIMIT_PLAY_RPM=60`, `RATE_LIMIT_CONFIGURE_RPM=20`, `REMOTE_DATA_URL`, `REMOTE_SYNC_INTERVAL=6h`; `CONFIG_SECRET` warning, optional local warm-load + `RemoteSyncer.Sync` / `Store.Load`, `torbox.Client`, `debrid.Cache`, `ConfigureLimiter`, `PlayLimiter`, `configureHandler` mounted before `addonHandler`), and `Run(ctx)` (background `RemoteSyncer.Start`, `SIGHUP` reload, `10s`/`30s`/`120s` timeouts, `30s` graceful shutdown, `ConfigureLimiter.Stop()`, `PlayLimiter.Stop()`). |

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
| [`internal/catalog/store.go`](../internal/catalog/store.go) | `Store` backed by `atomic.Pointer[snapshot]`, `NewStore`, `Load(dataDir)` and `LoadBytes(catalog, meta, index)` (validates non-empty `Episodes`; preserves previous snapshot on failed reload), lock-free nil-safe reads (`Catalog`, `Meta`, `Episode`, `Variant`, `Stats`, `Loaded`), sentinels `ErrNotLoaded`, `ErrEmptyIndex`. |
| [`internal/catalog/store_test.go`](../internal/catalog/store_test.go) | Unit tests covering loading, atomic swap/failed-reload preservation, concurrent reads/reloads, search filtering, and variant fallback. |
| [`internal/catalog/remote.go`](../internal/catalog/remote.go) | `RemoteManifest`, `RemoteManifestFile`, `RemoteSyncer` (`NewRemoteSyncer`, `Sync`, `Start`): fetches `version.json` with `If-None-Match` (`ETag`), verifies lowercase SHA-256 digests, hot-swaps `Store.LoadBytes`, best-effort atomic cache persistence to `CacheDir`, and jittered polling loop. |
| [`internal/catalog/remote_test.go`](../internal/catalog/remote_test.go) | Unit tests covering `ETag` `304`, SHA-256 verification/mismatch preservation, manifest validation, cache writes, and `Start` cancellation. |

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
| [`internal/scraper/sheets.go`](../internal/scraper/sheets.go) | Google Sheets REST v4 client (`SheetsClient`, `FetchEpisodes`, `ParseReleaseDate`, `lookupArcMeta` w/ `arcAliases`, plain-text `CRC32` row retention, secret redaction). |
| [`internal/scraper/nyaa.go`](../internal/scraper/nyaa.go) | Rate-limited Nyaa resolver (`NyaaClient`) and atomic bidirectional `cache/nyaa.json` persistence (`writeFileAtomic`). |
| [`internal/scraper/torrent.go`](../internal/scraper/torrent.go) | Pure-Go bencode decoder (`ParseTorrent`), SHA-1 `infoHash`, tracker extraction, `MatchCRC32`, and atomic `TorrentFetcher`. |
| [`internal/scraper/rss.go`](../internal/scraper/rss.go) | One Pace RSS XML parser/indexer (`ParseRSS`, `RSSIndex`, `EpisodeCutKey`, `LookupByEpisode`, `LookupExtendedCut`, `BatchItems`, `outdated` filtering, first-key preservation, short ` Extended` suffix, arc-batch detection) and gracefully degrading `RSSClient`. |
| [`internal/scraper/subtitles.go`](../internal/scraper/subtitles.go) | `ffmpeg` ASS→SRT converter (`SubtitleConverter`, `FFmpegRunner`, 12 `LangCodes`), `StripASSTags`, `20 MiB` post-strip cap (`maxSubtitleBytes`), relative `static/` paths, and `CleanStaleSubtitles`. |
| [`internal/scraper/watch.go`](../internal/scraper/watch.go), [`watch_test.go`](../internal/scraper/watch_test.go) | `onepace.net/en/watch` Next.js RSC parser (`ParseWatchHTML`) and rate-limited Pixeldrain redirect resolver (`WatchClient`, `500ms` delay, `429` retry w/ overflow-safe `Retry-After`, atomic `cache/pixeldrain.json`) + unit tests. |
| [`internal/scraper/thumbnails.go`](../internal/scraper/thumbnails.go), [`thumbnails_test.go`](../internal/scraper/thumbnails_test.go) | TVMaze anime `id=1505` episode thumbnail client (`TVMazeClient`, `ThumbnailSource`, `DefaultTVMazeEpisodesURL`) + unit tests. |
| [`internal/scraper/kai.go`](../internal/scraper/kai.go) | `KaiEpisode`, `KaiDataset`, `LoadKaiDataset`, `LoadArcPrefixes`, and legacy-parity `GetCoveredAnimeEpisodes` (with `\u00a0`/`\u202f` NBSP normalization). |
| [`internal/scraper/runner.go`](../internal/scraper/runner.go) | End-to-end orchestrator (`Run`, `ScrapeOptions`, `ScrapeSummary`, `parseArcOrder`, `canonicalArcName`, lazy `batchIndex`, 4-step torrent resolution, extended cuts w/ alias fallback, Kai gap-fill, atomic `data/index.json`, `meta/series/onepace.json`, and SHA-256 `version.json` writes). |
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

### `internal/middleware`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/middleware/cors.go`](../internal/middleware/cors.go) | `CORS`: sets `Access-Control-Allow-Origin: *`, `GET, POST, OPTIONS`, `Content-Type, Authorization`, and returns `204` on `OPTIONS`. |
| [`internal/middleware/security.go`](../internal/middleware/security.go) | `NoStoreNoReferrer`: sets `Cache-Control: no-store` and `Referrer-Policy: no-referrer`. |
| [`internal/middleware/logging.go`](../internal/middleware/logging.go) | `RequestLogger(logger)`: wraps `http.ResponseWriter` (preserving `Flush`/`Unwrap`), logs `method`, `logging.RedactURL(r.URL.RequestURI())`, `status`, `bytes`, `duration_ms`. |
| [`internal/middleware/ratelimit.go`](../internal/middleware/ratelimit.go) | `ClientIP(r, trustProxy)` and `RateLimiter` (`NewRateLimiter`, `Middleware` returning `429 Retry-After: 60`, idle bucket cleanup every `1m` after `5m` TTL, idempotent `Stop()`). |
| [`internal/middleware/middleware_test.go`](../internal/middleware/middleware_test.go) | Unit tests for CORS, headers, redacted logging, `ClientIP`, and rate limiting/cleanup. |

### `internal/addon`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/addon/types.go`](../internal/addon/types.go) | `ManifestID` (`dev.vasujain.onepace-debrid`), `Manifest`, `ManifestResource`, `ManifestCatalog`, `ManifestExtra`, `ManifestBehaviorHints`, `StreamResponse`, `StreamObject`, `StreamSubtitle`, `StreamBehaviorHints`. |
| [`internal/addon/service.go`](../internal/addon/service.go) | `Service` (`Manifest` w/ per-resource `idPrefixes`: `meta: ["onepace"]`, `stream:` 37 arc prefixes from `config/arcs.json`, `Catalog`, `Meta`, `Streams` ordered `TorBox → Pixeldrain [PD] → P2P`, `ResolvePlay`), `ErrKeyRequired`, `ErrNotFound`, `readyStates` check, `debrid.MatchFile`, `buildMagnet`, `rewriteSubtitles`, `containsSecret`/`scrubSecret`. |
| [`internal/addon/handler.go`](../internal/addon/handler.go) | `Handler` (`Mount`, `BaseURL`): `/healthz`, `/manifest.json`, `/c/{token}/{manifest.json,catalog/...,meta/...,stream/...,play/{episodeID}}` (empty-body `302` redirect on `/play`), conditional unprefixed keyless routes (`403` when `ADDON_PASSWORD` set), `/static/*` (`max-age=86400`, traversal/dir-listing guards), `/assets/caching.mp4` (`video/mp4`, Range), `POST /admin/reload` (`404` unset, constant-time Bearer `401`/`200`). |
| [`internal/addon/addon_test.go`](../internal/addon/addon_test.go) | Integration tests with `httptest` + fake `debrid.Provider` covering manifest, catalog search, meta, streams, lazy `/play`, auth/HMAC, rate limits, static/asset serving, reload auth, and log redaction. |

### `internal/configure`

| File | Responsibility & Key Symbols |
|---|---|
| [`internal/configure/types.go`](../internal/configure/types.go) | `StaticFS` (`//go:embed static/*`), `VerifyRequest`, `GenerateRequest`. |
| [`internal/configure/service.go`](../internal/configure/service.go) | `Service` (`Verify`, `Generate`), `modeLabel`, `toStremioURL`, `scrubSecret`. |
| [`internal/configure/handler.go`](../internal/configure/handler.go) | `Handler` (`Mount`, `BaseURL`): `GET /` (`302 /configure`), `GET /ui/*` (traversal-guarded embedded assets), `GET /configure`, `GET /c/{token}/configure`, `POST /api/configure/{verify,generate}` (`NoStoreNoReferrer`, `Limiter`, `16 KiB` cap). |
| [`internal/configure/static/htmx.min.js`](../internal/configure/static/htmx.min.js), [`styles.css`](../internal/configure/static/styles.css) | Vendored HTMX v2.0.4 (50 KB) and hand-crafted One Piece Grand Line CSS (26 KB); zero external CDNs. |
| [`internal/configure/templates/`](../internal/configure/templates/) | `layout.templ`, `configure.templ`, `partials.templ` (+ generated `*_templ.go`): 5 inline Straw Hat crew medallions (Luffy, Zoro, Nami, Sanji, Chopper), desktop margin watermarks, Thousand Sunny footer crest, Wanted-poster `InstallCard`, HTMX 4xx/5xx swap config. |
| [`internal/configure/configure_test.go`](../internal/configure/configure_test.go) | Unit/HTTP tests for key verification, token generation, `ADDON_PASSWORD` `401`, masked edit mode, security headers, rate limiting, and `/ui/*` traversal guards. |

## Documentation (`docs/`)

| File | Purpose |
|---|---|
| [`docs/README.md`](./README.md) | Documentation index and current slice status. |
| [`docs/PLAN.md`](./PLAN.md) | Master implementation plan, shared contracts, and slice completion tracker. |
| [`docs/ARCHITECTURE.md`](./ARCHITECTURE.md) | Architectural decisions, request lifecycle, route table, and component status. |
| [`docs/SECURITY.md`](./SECURITY.md) | Config token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, TorBox/cache isolation, addon & configure HTTP controls. |
| [`docs/DATA-PIPELINE.md`](./DATA-PIPELINE.md) | End-to-end scraper pipeline, live-upstream fixes, invariants, failure modes, and Live Parity v3 results. |
| [`docs/OPERATIONS.md`](./OPERATIONS.md) | Runtime env vars (`serve` & `scrape`), startup warnings, `SIGHUP` and `POST /admin/reload`, `task templ`, health check, Docker/Compose, Cloudflare Pages feed, GitHub Actions, and reverse-proxy HTTPS checklist. |
| [`docs/SELF-HOSTING.md`](./SELF-HOSTING.md) | Docker/GHCR self-hosting, Docker Compose, catalog mounts, and `VERSION`-based releases. |
| [`docs/assets/`](./assets/) | README/doc visual assets (`logos/` and `screenshots/`). |
| [`docs/CODEMAP.md`](./CODEMAP.md) | This file. |
