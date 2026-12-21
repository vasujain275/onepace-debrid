# Operations — `onepace-debrid`

> **Status:** Covers `onepace serve`, `onepace scrape`, and the Configure UI implemented through **Slice 4.2** (plus live-upstream scraper fix). Dockerfile/Compose/GitHub Actions (`Slice 5.1`) and E2E/QA checklists (`Slice 5.2`) are **planned, not yet implemented**.

## CLI Subcommands

```sh
onepace version   # Print build version (defaults to "dev")
onepace serve     # Start the HTTP addon server
onepace scrape    # Fetch Sheets/RSS/Nyaa/subtitles and write catalog snapshot
```

An optional `.env` file in the working directory is loaded automatically via `godotenv.Load()` before subcommand dispatch; a missing `.env` is ignored, while parse/read errors exit non-zero.

## Environment Variables

### `onepace serve`

Code defaults come from [`cmd/onepace/api.go`](../cmd/onepace/api.go). Where [`.env.example`](../.env.example) ships a different value, both are noted explicitly.

| Variable | Code Default | `.env.example` | Notes |
|---|---|---|---|
| `PORT` | `8080` | `8080` | TCP listen port. |
| `HOST` | `""` (all interfaces) | `0.0.0.0` | Listen address prefix (`HOST:PORT`). |
| `PUBLIC_URL` | `""` | `""` | Canonical base URL for subtitle URLs (e.g. `https://onepace.example.com`). When empty, derived from request scheme/host (and `X-Forwarded-Proto` / `X-Forwarded-Host` when `TRUST_PROXY=true`). |
| `LOG_LEVEL` | `info` | `info` | `debug` \| `info` \| `warn` \| `error`. |
| `LOG_FORMAT` | `json` | `json` | `json` \| `text` (writes to `stderr`). |
| `DATA_DIR` | `.` | `.` | Directory containing `data/index.json`, `meta/series/onepace.json`, `catalog/series/seriesCatalog.json`, and `static/`. |
| `TRUST_PROXY` | `true` | `true` | Enables reading `X-Forwarded-For` / `X-Real-IP` for client IP (rate limiting + TorBox `user_ip`) and `X-Forwarded-Proto` / `X-Forwarded-Host` for `BaseURL`. |
| `CONFIG_SECRET` | `""` | `""` | Optional 32-byte standard base64 key (`openssl rand -base64 32`). Enables AES-256-GCM `v1e.` config tokens. Unset logs a loud startup `WARN` and falls back to unencrypted `v1p.` tokens. |
| `ADDON_PASSWORD` | `""` | `""` | Optional. When set, HMAC-SHA256-signs `/c/{token}/*` tokens, sets `configurationRequired: true` on bare `GET /manifest.json`, and returns `403` on unprefixed catalog/meta/stream routes. |
| `ADMIN_RELOAD_TOKEN` | `""` | `""` | Optional Bearer token enabling `POST /admin/reload`. When unset, the endpoint returns `404`. |
| `TORBOX_API_BASE` | `https://api.torbox.app/v1/api` | *(unset)* | Optional override for TorBox REST v1 base URL (useful for testing/proxies). |
| `TORBOX_CACHE_TTL_CACHED` | `5m` | `5m` | TTL for cached `checkcached` entries (`infoHash`-keyed). |
| `TORBOX_CACHE_TTL_UNCACHED` | `1m` | `1m` | TTL for uncached `checkcached` entries (`infoHash`-keyed). |
| `RATE_LIMIT_PLAY_RPM` | `60` | `60` | Per-IP token-bucket limit (requests/min) on `GET /c/{token}/play/{episodeID}`. Values `<= 0` disable limiting. |
| `RATE_LIMIT_CONFIGURE_RPM` | `20` | `20` | Per-IP token-bucket limit (requests/min) on `POST /api/configure/*`. Values `<= 0` disable limiting. |

There is **no `TORBOX_API_KEY` env var** — each user provides their own key inside the `/c/{token}/...` config token or runs keyless P2P.

### `onepace scrape`

Source: [`cmd/onepace/main.go`](../cmd/onepace/main.go)

| Variable | Default | Notes |
|---|---|---|
| `GOOGLE_API_KEY` | *(required)* | Google Sheets API v4 key; `scrape` fails immediately if unset. Not needed by `serve`. |
| `DATA_DIR` | `.` | Output root; runtime cache lives under `<DATA_DIR>/cache`. |
| `SUBTITLES_DIR` | `./scripts/subtitles/main/Release/Final Subs` | Source directory containing `.ass` subtitles. |
| `RSS_URL` | `https://onepace.net/en/releases/rss.xml` | One Pace RSS feed (`scraper.DefaultRSSURL`). |
| `RSS_ENABLED` | `true` | Enables/disables RSS metadata & extended-cut enrichment. |
| `LOG_LEVEL` | `info` | `debug` \| `info` \| `warn` \| `error`. |
| `LOG_FORMAT` | `json` | `json` \| `text` (writes to `stderr`). |

## Startup Warnings & Timeouts

- **Unencrypted token warning:** When `CONFIG_SECRET` is empty, `NewApplication` logs:
  `CONFIG_SECRET is not set; using unencrypted v1p dev fallback for config tokens (do not use in production)` at `WARN` level.
- **Invalid `CONFIG_SECRET`:** Non-empty values that fail base64 decoding or are not 32 bytes abort startup.
- **Missing/empty catalog:** `store.Load(DATA_DIR)` runs at startup; missing/invalid JSON or an empty episode map aborts startup.
- **HTTP server timeouts:** `ReadHeaderTimeout: 10s`, `WriteTimeout: 30s`, `IdleTimeout: 120s`.
- **Graceful shutdown:** On `SIGINT` / `SIGTERM`, `srv.Shutdown` drains in-flight requests for up to `30s`, and `ConfigureLimiter.Stop()` + `PlayLimiter.Stop()` halt rate-limiter cleanup goroutines.

## Zero-Downtime Catalog Reload

Both reload mechanisms call `Store.Load(DATA_DIR)` and atomically swap the in-memory snapshot via `atomic.Pointer`. If reading, decoding, or validation fails, the previous snapshot stays live.

### `SIGHUP`

Send `SIGHUP` to the running `onepace serve` process:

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

## Health Check

```sh
curl -fsS http://localhost:8080/healthz
```

Returns `200 OK` with `{"status":"ok","episodes":<N>,"loadedAt":"<RFC3339>"}`.

## Template Generation (`templ`)

After editing any file under `internal/configure/templates/*.templ`, regenerate the `*_templ.go` files via:

```sh
task templ   # runs: templ generate ./internal/configure/templates
```

## Planned Operations (Not Yet Implemented)

- **Slice 5.1:** `Dockerfile`, `docker-compose.yaml`, `.github/workflows/ci.yml`, and hourly `.github/workflows/scrape.yml` (with optional `RELOAD_URL` + `ADMIN_RELOAD_TOKEN` webhook).
- **Slice 5.2:** End-to-end verification suite and `docs/QA-CHECKLIST.md`.
