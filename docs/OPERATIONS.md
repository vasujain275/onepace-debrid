# Operations — `onepace-debrid`

> **Status:** Covers `onepace serve`, `onepace scrape`, the Configure UI, remote static data sync, health checks, Docker/Compose, and GitHub Actions workflows.

## CLI Subcommands

```sh
onepace version   # Print build version (defaults to "dev")
onepace serve     # Start the HTTP addon server
onepace scrape    # Fetch Sheets/RSS/Nyaa/subtitles and write catalog snapshot
```

An optional `.env` file in the working directory is loaded automatically via `godotenv.Load()` before subcommand dispatch; a missing `.env` is ignored, while parse/read errors exit non-zero.

## Environment Variables

### `onepace serve`

Code defaults come from [`cmd/onepace/api.go`](../cmd/onepace/api.go).

| Variable | Code Default | `.env.example` | Notes |
|---|---|---|---|
| `PORT` | `8080` | `8080` | TCP listen port. |
| `HOST` | `""` (all interfaces) | `0.0.0.0` | Listen address prefix (`HOST:PORT`). |
| `PUBLIC_URL` | `""` | `""` | Canonical base URL for subtitle URLs (e.g. `https://onepace.example.com`). When empty, derived from request scheme/host (and `X-Forwarded-Proto` / `X-Forwarded-Host` when `TRUST_PROXY=true`). |
| `LOG_LEVEL` | `info` | `info` | `debug` \| `info` \| `warn` \| `error`. |
| `LOG_FORMAT` | `json` | `json` | `json` \| `text` (writes to `stderr`). |
| `DATA_DIR` | `.` | `.` | Local directory for `data/index.json`, `meta/series/*.json`, `catalog/series/seriesCatalog.json`, and `static/` (also warm-start fallback when `REMOTE_DATA_URL` is set). |
| `REMOTE_DATA_URL` | `""` | `https://onepace-data.191227.xyz` | Optional static CDN data feed. When set, syncs `version.json` + SHA-256-verified JSON artifacts via `ETag` and sets subtitle base URL to this origin. Empty = local `DATA_DIR` only. |
| `REMOTE_SYNC_INTERVAL` | `6h` | `6h` | Poll interval for `version.json` (plus random jitter up to `min(5m, interval/20)`). Values `<= 0` disable background polling. |
| `TRUST_PROXY` | `true` | `true` | Enables reading `X-Forwarded-For` / `X-Real-IP` for client IP (rate limiting + debrid `user_ip`) and `X-Forwarded-Proto` / `X-Forwarded-Host` for `BaseURL`. |
| `CONFIG_SECRET` | `""` | `""` | Optional 32-byte standard base64 key (`openssl rand -base64 32`). Enables AES-256-GCM `v2e.` config tokens. Unset logs a startup `WARN` and falls back to unencrypted `v2p.` tokens. |
| `ADDON_PASSWORD` | `""` | `""` | Optional. When set, gates `/configure` generation, HMAC-SHA256-signs `/c/{token}/*` tokens, sets `configurationRequired: true` on bare `GET /manifest.json`, and returns `403` on unprefixed catalog/meta/stream routes. |
| `ADMIN_RELOAD_TOKEN` | `""` | `""` | Optional Bearer token enabling `POST /admin/reload`. When unset, the endpoint returns `404`. |
| `TORBOX_API_BASE` | `https://api.torbox.app/v1/api` | *(commented)* | Optional override for TorBox REST v1 base URL. |
| `REALDEBRID_API_BASE` | `https://api.real-debrid.com/rest/1.0` | *(commented)* | Optional override for Real-Debrid REST v1.0 base URL. |
| `ALLDEBRID_API_BASE` | `https://api.alldebrid.com/v4` | *(commented)* | Optional override for AllDebrid v4 base URL. |
| `PREMIUMIZE_API_BASE` | `https://www.premiumize.me/api` | *(commented)* | Optional override for Premiumize API base URL. |
| `DEBRIDLINK_API_BASE` | `https://debrid-link.com/api/v2` | *(commented)* | Optional override for Debrid-Link v2 API base URL. |
| `TORBOX_CACHE_TTL_CACHED` | `5m` | `5m` | TTL for cached `checkcached` entries (`<provider>:<infoHash>`-keyed). |
| `TORBOX_CACHE_TTL_UNCACHED` | `1m` | `1m` | TTL for uncached `checkcached` entries (`<provider>:<infoHash>`-keyed). |
| `RATE_LIMIT_PLAY_RPM` | `60` | `60` | Per-IP token-bucket limit (requests/min) on `GET /c/{token}/play/{episodeID}` (`maxBuckets = 10000`). Values `<= 0` disable limiting. |
| `RATE_LIMIT_CONFIGURE_RPM` | `20` | `20` | Per-IP token-bucket limit (requests/min) on `POST /api/configure/*` (returns HTMX `.error-banner` `429` when `HX-Request: true`). Values `<= 0` disable limiting. |

There are **no server-side debrid API key env vars** — each user provides their own key(s) inside the stateless `/c/{token}/...` config token or runs keyless (`Pixeldrain` / `P2P`).

### `onepace scrape`

Source: [`cmd/onepace/main.go`](../cmd/onepace/main.go)

| Variable | Default | Notes |
|---|---|---|
| `GOOGLE_API_KEY` | *(required)* | Google Sheets API v4 key; `scrape` fails immediately if unset. Not needed by `serve`. |
| `DATA_DIR` | `.` | Output root; runtime cache lives under `<DATA_DIR>/cache`. |
| `SUBTITLES_DIR` | `./scripts/subtitles/main/Release/Final Subs` | Source directory containing `.ass` subtitles. |
| `SUBTITLE_FORMAT` | `srt` | Output subtitle format: `srt`, `vtt`, or `both`. |
| `SUBTITLE_WORKERS` | `0` | Parallel subtitle conversion worker pool (`<= 0` uses `min(4, NumCPU)`). |
| `RSS_URL` | `https://onepace.net/en/releases/rss.xml` | One Pace RSS feed (`scraper.DefaultRSSURL`). |
| `RSS_ENABLED` | `true` | Enables/disables RSS metadata, release-ahead feed, and extended-cut enrichment. |
| `RELEASE_WINDOW_DAYS` | `7` | Days an RSS release without a Sheets row stays in the release-ahead feed (`<= 0` disables age cutoff). |
| `WATCH_URL` | `https://onepace.net/en/watch` | One Pace watch page URL for Pixeldrain ID discovery. |
| `WATCH_ENABLED` | `true` | Enables/disables Pixeldrain ID resolution. |
| `LOG_LEVEL` | `info` | `debug` \| `info` \| `warn` \| `error`. |
| `LOG_FORMAT` | `json` | `json` \| `text` (writes to `stderr`). |

## Startup Warnings & Timeouts

- **Unencrypted token warning:** When `CONFIG_SECRET` is empty, `NewApplication` logs:
  `CONFIG_SECRET is not set; using unencrypted v2p dev fallback for config tokens (do not use in production)` at `WARN` level.
- **Invalid `CONFIG_SECRET`:** Non-empty values that fail base64 decoding or are not 32 bytes abort startup.
- **Missing/empty catalog:** When `REMOTE_DATA_URL` is unset, `store.Load(DATA_DIR)` must succeed or startup aborts. When `REMOTE_DATA_URL` is set, startup warm-loads `DATA_DIR` if present, runs an initial `RemoteSyncer.Sync` (`30s` timeout), and aborts only if neither succeeds.
- **HTTP server timeouts:** `ReadHeaderTimeout: 10s`, `WriteTimeout: 30s`, `IdleTimeout: 120s`.
- **Graceful shutdown:** On `SIGINT` / `SIGTERM`, `srv.Shutdown` drains in-flight requests for up to `30s`, and `ConfigureLimiter.Stop()` + `PlayLimiter.Stop()` halt rate-limiter cleanup goroutines.

## Zero-Downtime Catalog Reload

Both reload mechanisms call `RemoteSyncer.Sync` (when `REMOTE_DATA_URL` is set) or `Store.Load(DATA_DIR)` (local-only mode) and atomically swap the in-memory snapshot via `atomic.Pointer`. If reading, decoding, digest verification, or validation fails, the previous snapshot stays live.

### `SIGHUP`

```sh
kill -HUP <pid>
```

Logs `"SIGHUP catalog reloaded"` with `episodes` and `loadedAt` on success, or `"SIGHUP catalog reload failed"` on error.

### `POST /admin/reload`

Enabled only when `ADMIN_RELOAD_TOKEN` is set (otherwise returns `404`). Requires `Authorization: Bearer <ADMIN_RELOAD_TOKEN>` (case-insensitive `Bearer ` prefix, constant-time token compare; returns `401` on missing/invalid auth).

```sh
curl -fsS -X POST http://localhost:8080/admin/reload \
  -H "Authorization: Bearer $ADMIN_RELOAD_TOKEN"
```

- `200 OK`: `{"status":"reloaded","episodes":<N>,"loadedAt":"<RFC3339>"}`
- `401 Unauthorized`: missing or wrong Bearer token
- `404 Not Found`: `ADMIN_RELOAD_TOKEN` is unset
- `500 Internal Server Error`: reload failed (previous snapshot preserved)

## Health Check & Readiness

```sh
curl -fsS http://localhost:8080/healthz
```

- Returns `200 OK` with `{"status":"ok","episodes":<N>,"loadedAt":"<RFC3339>"}` when `Store.Loaded()` and `episodes > 0`.
- Returns `503 Service Unavailable` with `{"status":"unavailable","episodes":0,"loadedAt":""}` when unloaded or empty.

## Playback Error Diagnostics

`GET /c/{token}/play/{episodeID}` supports content-negotiated error responses:
- **Default (video players):** `302` redirect to `/assets/<clip>.mp4` (`caching.mp4`, `auth_error.mp4`, `quota_exceeded.mp4`, `rate_limited.mp4`, `uncached_disabled.mp4`, `not_found.mp4`, `provider_error.mp4`) with header `X-OnePace-Error`.
- **Programmatic clients (`?errors=http` or `Accept: application/json`):** Returns JSON `{"error":"<code>","message":"..."}` with the matching HTTP status (`202`, `401`, `402`, `429`, `404`, `502`).

## Template Generation (`templ`)

After editing any file under `internal/configure/templates/*.templ`, regenerate and verify the `*_templ.go` files via:

```sh
templ generate ./...
templ generate -check ./...
```

## Docker & Compose Deployment

[`Dockerfile`](../Dockerfile) builds a static multi-stage image (`golang:1.26-alpine` → `alpine:3.21`, `CGO_ENABLED=0`, `ca-certificates`, non-root UID/GID `10001`). It omits `ffmpeg` and `GOOGLE_API_KEY`, exposes `8080`, defaults `HOST=0.0.0.0` / `PORT=8080` / `DATA_DIR=/app`, and defines a `HEALTHCHECK` against `/healthz`.

[`docker-compose.yaml`](../docker-compose.yaml) builds `onepace-debrid:local`, loads `.env` optionally (`required: false`), maps `8080:8080`, and supports `:ro` bind mounts for `data/`, `meta/`, `catalog/`, and `static/`.

```sh
docker compose up -d --build
```

## Reverse-Proxy HTTPS Checklist

- Terminate TLS at your reverse proxy (Caddy/Nginx/Cloudflare/Fly) and set `PUBLIC_URL` (e.g. `https://onepace.example.com`) so subtitle URLs always use the canonical origin.
- Keep `TRUST_PROXY=true` **only** behind a proxy that strips/overwrites client-supplied `X-Forwarded-*` headers; otherwise set `TRUST_PROXY=false` to prevent IP/host spoofing.
- Generate and set `CONFIG_SECRET` via `openssl rand -base64 32` so config tokens use AES-256-GCM (`v2e.`) instead of unencrypted `v2p.` dev tokens.
- Optionally set `ADDON_PASSWORD` to gate `/configure` generation and HMAC-sign `/c/{token}/*` routes, and `ADMIN_RELOAD_TOKEN` if using `scrape.yml`'s reload webhook.
