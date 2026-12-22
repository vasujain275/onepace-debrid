# Architecture — `onepace-debrid`

> **Status:** `v0.3.1` live on `https://onepace.vasujain.me` with static catalog feed on `https://onepace-data.vasujain.me`.

## 1. Locked-In Architectural Decisions

| Area | Decision | Status | Rationale |
|---|---|---|---|
| **Runtime & Binary** | All-Go (Go 1.26.0), single `onepace` binary with `serve`, `scrape`, and `version` subcommands (`CGO_ENABLED=0` static build) | **Implemented** (`version`, `scrape`, `serve`) | Low memory footprint, single container artifact, shared types between scraper and server with zero schema drift. |
| **Database & Storage** | No database. Immutable JSON snapshot (`data/index.json`, `meta/series/onepace.json`, `catalog/series/seriesCatalog.json`, `static/*.srt`) | **Implemented** (`atomic.Pointer` `Store`, `SIGHUP`, `POST /admin/reload`) | Entire catalog fits in `<1 MB`; zero migrations, zero CGO, zero external DB outage surface. |
| **HTTP Router** | `github.com/go-chi/chi/v5` (`v5.5.0`, direct dependency) | **Implemented** (`cmd/onepace/api.go`, `internal/addon/handler.go`, `internal/configure/handler.go`) | Lightweight stdlib-compatible routing and middleware composition. |
| **Logging & Redaction** | stdlib `log/slog` (`json`/`text`) with `RedactURL` and `RedactAuth` | **Implemented** (`internal/logging`, `middleware.RequestLogger`) | Structured logs without external deps; masks `/c/<token>`, query/fragment strings, `Bearer` headers, and `token=` params. |
| **Dependency Injection** | Manual wiring in `cmd/onepace/api.go` | **Implemented** (`Application` + `NewApplication`) | Explicit, small dependency graph with no reflection/container framework overhead. |
| **Debrid & Playback** | Thin `debrid.Provider` interface; **TorBox-only in v1**. Stream tiers ordered **`TorBox → Pixeldrain ([PD]) → P2P`**. Lazy `/play` resolution (no `createtorrent` during `/stream`); `requestdl` called with `redirect=false` returning an empty-body `302` to signed CDN URL; uncached downloads redirect to embedded `caching.mp4` while pending. `[PD]` emits direct HTTPS `https://pixeldrain.net/api/file/<id>` streams when resolved | **Implemented** (`internal/debrid`, TorBox client, `internal/assets`, `/stream` & `/play` routes) | Prevents account pollution while browsing, adds direct HTTPS fallback, supports test fakes/future providers, and keeps raw user API keys out of `Location` headers and logs. |
| **User Config & Security** | Stateless `/c/{token}/...` URLs: `v1p.` base64url JSON in dev, `v1e.` AES-256-GCM when `CONFIG_SECRET` is set. Optional `ADDON_PASSWORD` gates `/configure` generation and HMAC-SHA256 signs tokens. No server-side `TORBOX_API_KEY` | **Implemented** (`internal/security`, addon & configure HTTP token/password guards) | Multi-user isolation with zero server-side secret storage and no shared public quota drain. |
| **Web UI** | Go `templ` (`v0.3.1118`) + vendored `htmx` v2.0.4 + embedded CSS (One Piece Grand Line dark theme; zero external JS/CSS/font CDNs; no Node/npm build) | **Implemented** (Slice 4.2, `internal/configure/`) | Type-safe templates compiled directly into the Go binary with interactive key verification and Wanted-poster install card generation. |
| **Data Sources & Freshness** | 5 live sources: Google Sheets canonical metadata + `onepace.net/en/releases/rss.xml` + `onepace.net/en/watch` (Pixeldrain IDs) + TVMaze anime `id=1505` (thumbnails) + `one-pace-public-subtitles` (`20 MiB` post-strip cap) + `config/kai.json` gap-filler; `cf-pages/assets/one-pace-logo.svg` served via CF Pages (`CORS *`). 6-hour GitHub Actions scrape deploys to `https://onepace-data.vasujain.me` | **Implemented** (`internal/scraper`, `.github/workflows/scrape.yml`, `cf-pages/`) | Keeps serving container static and free of `GOOGLE_API_KEY` / `ffmpeg` runtime dependencies. |
| **Clients & Identity** | Stremio (`stremio://`) + Nuvio (`https://`), manifest ID `dev.vasujain.onepace-debrid` | **Implemented** (addon protocol Slice 4.1 + configure UI Slice 4.2) | Standard Stremio addon protocol; distinct ID avoids colliding with upstream addon. |

## 2. Request Lifecycle & Route Table (Slices 4.1–4.2)

Global middleware stack wired in [`cmd/onepace/api.go`](../cmd/onepace/api.go) (`configureHandler` is mounted before `addonHandler`):

1. `chimw.Recoverer` — catches panics cleanly.
2. `middleware.CORS` — sets `Access-Control-Allow-Origin: *`, `Access-Control-Allow-Methods: GET, POST, OPTIONS`, `Access-Control-Allow-Headers: Content-Type, Authorization`; short-circuits `OPTIONS` with `204`.
3. `middleware.RequestLogger(logger)` — logs `method`, `logging.RedactURL(r.URL.RequestURI())`, `status`, `bytes`, and `duration_ms` (never raw tokens, query strings, or `Authorization` headers).

| Route | Middleware / Guard | Behavior |
|---|---|---|
| `GET /` | Global only | `302` redirect → `/configure`. |
| `GET /ui/*` | Global only | Serves embedded `htmx.min.js` v2.0.4 (50 KB) and `styles.css` (26 KB) from `configure.StaticFS` (`Cache-Control: public, max-age=3600`, path traversal blocked). |
| `GET /configure` | `NoStoreNoReferrer` | Renders One Piece Grand Line `templ` configure form (`templates.ConfigurePage`). |
| `GET /c/{token}/configure` | `NoStoreNoReferrer` | Edit mode via `DecodeForEdit(token)` (non-secret toggles + masked TorBox key; never pre-fills raw key or `ADDON_PASSWORD`; `403` on invalid/undecryptable token). |
| `POST /api/configure/verify` | `NoStoreNoReferrer`, `ConfigureLimiter` (`RATE_LIMIT_CONFIGURE_RPM=20`) | `16 KiB` body cap; verifies TorBox key via `Debrid.VerifyKey` and returns HTMX `VerifyBadge` partial (HTMX swaps 4xx/5xx responses). |
| `POST /api/configure/generate` | `NoStoreNoReferrer`, `ConfigureLimiter` (`RATE_LIMIT_CONFIGURE_RPM=20`) | `16 KiB` body cap; enforces `ADDON_PASSWORD` (`401`), supports keeping existing token key, mints `/c/{token}/manifest.json`, returns Wanted-poster `InstallCard` partial. |
| `GET /healthz` | Global only | `200 {"status":"ok","episodes":N,"loadedAt":"..."}` |
| `GET /manifest.json` | Global only | Keyless manifest (`id: dev.vasujain.onepace-debrid`, `configurationRequired: true` if `ADDON_PASSWORD` set, else `false`). Per-resource `idPrefixes`: `meta` → `["onepace"]`, `stream` → 37 arc prefixes from `config/arcs.json` with trailing `_` (e.g. `AL_`, `RO_`, `WA_`). |
| `GET /static/*` | Global only | Serves files under `<DATA_DIR>/static` with `Access-Control-Allow-Origin: *`, `Cache-Control: public, max-age=86400`, Range support (`http.ServeContent`), no directory listing or path traversal. |
| `GET /assets/caching.mp4` | Global only | Serves embedded `caching.mp4` (`video/mp4`, `Access-Control-Allow-Origin: *`, Range support). |
| `POST /admin/reload` | Constant-time Bearer `ADMIN_RELOAD_TOKEN` | `404` when token unset; `401` on invalid auth; atomically reloads `Store` (`200` on success, `500` on error preserving prior snapshot). |
| `GET /c/{token}/manifest.json` | `tokenAuthMiddleware` (`403` invalid/unsigned) | Configured addon manifest (`configurationRequired: false`; per-resource `idPrefixes`: `meta: ["onepace"]`, `stream:` 37 arc prefixes from `config/arcs.json`). |
| `GET /c/{token}/catalog/series/seriesCatalog.json` | `tokenAuthMiddleware` | Series catalog payload. |
| `GET /c/{token}/catalog/series/seriesCatalog/{extra}` | `tokenAuthMiddleware` | Filtered series catalog (supports `search=<q>` extra, trimming `.json`). |
| `GET /c/{token}/meta/series/onepace.json` | `tokenAuthMiddleware` | Full One Pace series metadata and `videos[]`. |
| `GET /c/{token}/stream/series/{id}` | `tokenAuthMiddleware` | Checks `debrid.Cache` + `CheckCached` for misses when TorBox key set; emits ordered **`TorBox → Pixeldrain → P2P`** tiers: TorBox lazy `/play` streams (`[TB+]`, `[TB DL]`, or `[TB?]`), `[PD]` direct HTTPS (`https://pixeldrain.net/api/file/<id>` when `PixeldrainID` is present), and optional `[P2P]` fallback; rewrites subtitle URLs against `BaseURL` (or `SUBTITLE_BASE_URL`). |
| `GET /c/{token}/play/{episodeID}` | `tokenAuthMiddleware`, `NoStoreNoReferrer`, `PlayLimiter` (`429 Retry-After: 60`) | Query `?variant=regular\|extended`. Lazy: `ListTorrents` reuse → else `CreateTorrent` → `GetTorrent` → if not ready `302 /assets/caching.mp4` → `MatchFile` → `RequestDownloadLink` (`redirect=false`) + `validateDownloadURL` (non-`/requestdl` HTTP(S) check; TorBox CDN `?token=` required live and redacted from logs/errors) → empty-body `302` (`Location` header + `w.WriteHeader(302)`, `no-store`, `no-referrer`). |
| Unprefixed `/catalog/series/seriesCatalog.json`, `/catalog/series/seriesCatalog/{extra}`, `/meta/series/onepace.json`, `/stream/series/{id}` | `keylessAuthMiddleware` | Uses `DefaultUserConfig()` when `ADDON_PASSWORD` is unset; returns `403 {"error":"configuration required"}` when `ADDON_PASSWORD` is set. |

Server lifecycle: `ReadHeaderTimeout: 10s`, `WriteTimeout: 30s`, `IdleTimeout: 120s`, `SIGHUP` reloads `Store` in place, `SIGINT`/`SIGTERM` drains requests with a `30s` shutdown timeout, and `ConfigureLimiter.Stop()` + `PlayLimiter.Stop()` stop cleanup goroutines.

## 3. Implemented (Through Slice 4.2)

- **Foundation (Slice 1.1):** `go.mod` / `go.sum`, `cmd/onepace/main.go` (`version`), `internal/env`, `internal/logging` (`slog` + `RedactURL`/`RedactAuth`), `internal/catalog/types.go`, seed files (`config/arcs.json`, `config/kai.json`, `catalog/series/seriesCatalog.json`), and local tooling (`Taskfile.yaml`, `.env.example`, `.air.toml`, `.gitignore`).
- **Security (Slice 1.2):** `internal/security` (`UserConfig`, `ConfigCodec` for `v1p.`/`v1e.`, AES-256-GCM, domain-separated HMAC-SHA256 signing, constant-time `ADDON_PASSWORD` comparison, masked edit decoding).
- **Scraper Pipeline (Slices 2.1–2.3 + live-upstream fix):** `internal/scraper` + `onepace scrape` (Google Sheets REST v4 with plain-text CRC32 rows & `Alabasta`→`Arabasta` alias, rate-limited Nyaa + atomic `cache/nyaa.json`, pure-Go bencode `.torrent` parsing, One Pace RSS enrichment skipping `outdated` items + short ` Extended` suffix + lazy `batchIndex` + extended cuts, `ffmpeg` ASS→SRT converter, NBSP-normalized Kai gap-filler, atomic JSON output writes).
- **Debrid Layer (Slice 3.1):** `internal/debrid` (`Provider` interface, `infoHash`-keyed TTL `Cache`, 5-step `MatchFile`) and `internal/debrid/torbox` (REST v1 client with `requestdl?redirect=false`, redirect suppression, and key-scrubbed errors).
- **In-Memory Snapshot Store & Status Asset (Slice 3.2):** `internal/catalog/store.go` (`atomic.Pointer[snapshot]`, nil-safe reads, failed-reload preservation) and `internal/assets/assets.go` (embedded 19,910-byte `caching.mp4`).
- **HTTP Server, Middleware & Addon Routes (Slice 4.1):**
  - `internal/middleware/` (`CORS`, `NoStoreNoReferrer`, `RequestLogger`, `ClientIP`, per-IP token-bucket `RateLimiter` with idle cleanup and idempotent `Stop()`).
  - `internal/addon/` (`ManifestID`, `Service`, `Handler`, integration tests in `addon_test.go`).
  - `cmd/onepace/api.go` + `cmd/onepace/main.go` (`serve` wired with `CONFIG_SECRET` startup warning, `TRUST_PROXY=true`, `RATE_LIMIT_PLAY_RPM=60`, `RATE_LIMIT_CONFIGURE_RPM=20`, `SIGHUP` reload, `30s` graceful shutdown, `ConfigureLimiter.Stop()` + `PlayLimiter.Stop()`).
- **Configure Web UI (Slice 4.2):**
  - `internal/configure/` (`StaticFS`, `VerifyRequest`, `GenerateRequest`, `Service`, `Handler`, `configure_test.go`).
  - Vendored `htmx.min.js` v2.0.4 (50 KB) + `styles.css` (26 KB) embedded via `//go:embed static/*`; zero external JS/CSS/font CDNs.
  - One Piece Grand Line themed `templ` templates (`layout.templ`, `configure.templ`, `partials.templ` + generated `*_templ.go`) with 5 inline Straw Hat crew medallions (Luffy, Zoro, Nami, Sanji, Chopper), desktop margin watermarks, Thousand Sunny footer crest, Wanted-poster `InstallCard`, and HTMX 4xx/5xx swap config.
  - Visually verified in browser on desktop (1280×800) and mobile (375×812) with 0 console errors, 0 failed requests, and 0 overflow.

## 4. Deployment & Verification (`v0.3.1`)

- **Container & CI:** Multi-stage static `Dockerfile` (`17 MB`, UID `10001`), `docker-compose.yaml`, `ci.yml`, `scrape.yml` (6-hour Cloudflare Pages Direct Upload to `https://onepace-data.vasujain.me` including `cf-pages/assets/one-pace-logo.svg` with `CORS *`), and `release-version.yml`.
- **Series Logo:** Hosted on Cloudflare Pages at `https://onepace-data.vasujain.me/assets/one-pace-logo.svg` (`Access-Control-Allow-Origin: *`).
- **Verification:** Compiled-router E2E suite (`internal/addon/e2e_test.go`), live TorBox E2E verification, browser visual QA, and manual Stremio/Nuvio checks in [`QA-CHECKLIST.md`](./QA-CHECKLIST.md).
