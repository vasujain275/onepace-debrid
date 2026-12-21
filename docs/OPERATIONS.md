# Operations — `onepace-debrid`

> **Status:** Covers `onepace serve`, `onepace scrape`, the Configure UI, remote static data sync, Cloudflare Pages publishing, Docker/Compose, and GitHub Actions workflows (`v0.2.0`).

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
| `DATA_DIR` | `.` | `.` | Local directory for `data/index.json`, `meta/series/onepace.json`, `catalog/series/seriesCatalog.json`, and `static/` (also used as warm-start fallback and best-effort cache when `REMOTE_DATA_URL` is set). |
| `REMOTE_DATA_URL` | `""` | `https://onepace-data.vasujain.me` | Optional static CDN data feed (Cloudflare Pages). When set, syncs `version.json` + SHA-256-verified JSON artifacts via `ETag` and sets subtitle base URL to this origin. Empty = local `DATA_DIR` only. |
| `REMOTE_SYNC_INTERVAL` | `6h` | `6h` | Poll interval for `version.json` (plus random jitter up to `min(5m, interval/20)`). Values `<= 0` disable background polling. |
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
- **Missing/empty catalog:** When `REMOTE_DATA_URL` is unset, `store.Load(DATA_DIR)` must succeed or startup aborts. When `REMOTE_DATA_URL` is set, startup warm-loads `DATA_DIR` if present, runs an initial `RemoteSyncer.Sync` (`30s` timeout), and aborts only if neither succeeds.
- **HTTP server timeouts:** `ReadHeaderTimeout: 10s`, `WriteTimeout: 30s`, `IdleTimeout: 120s`.
- **Graceful shutdown:** On `SIGINT` / `SIGTERM`, `srv.Shutdown` drains in-flight requests for up to `30s`, and `ConfigureLimiter.Stop()` + `PlayLimiter.Stop()` halt rate-limiter cleanup goroutines.

## Zero-Downtime Catalog Reload

Both reload mechanisms call `RemoteSyncer.Sync` (when `REMOTE_DATA_URL` is set) or `Store.Load(DATA_DIR)` (local-only mode) and atomically swap the in-memory snapshot via `atomic.Pointer`. If reading, decoding, digest verification, or validation fails, the previous snapshot stays live.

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

## Docker & Compose Deployment

[`Dockerfile`](../Dockerfile) builds a static multi-stage image (`golang:1.26-alpine` → `alpine:3.21`, `CGO_ENABLED=0`, `ca-certificates`, non-root UID/GID `10001`). It omits `ffmpeg` and `GOOGLE_API_KEY`, exposes `8080`, defaults `HOST=0.0.0.0` / `PORT=8080` / `DATA_DIR=/app`, and defines a `HEALTHCHECK` against `/healthz`. Verified image size is **`17MB`** with **`6.852MiB`** idle RSS (474 episodes loaded).

[`.dockerignore`](../.dockerignore) excludes `.git`, `.github`, `.env`, `.env.*`, `bin/`, `cache/`, `scripts/subtitles/`, `docs/`, `tmp/`, `*.tmp`, `*.log`, `.DS_Store`, and `node_modules/`.

[`docker-compose.yaml`](../docker-compose.yaml) builds `onepace-debrid:local`, loads `.env` optionally (`required: false`), maps `8080:8080`, and includes commented `:ro` bind mounts for `data/`, `meta/`, `catalog/`, and `static/` for live reload without rebuilding.

```sh
docker compose up -d --build
```

## Cloudflare Pages Data Feed

- **[`wrangler.toml`](../wrangler.toml)** configures the `onepace-data` Cloudflare Pages project with `pages_build_output_dir = "./dist-pages"`.
- **[`cf-pages/`](../cf-pages/)** holds static publishing assets copied into `dist-pages/` (`_headers` and `index.html`).

## GitHub Actions Workflows

- **[`.github/workflows/ci.yml`](../.github/workflows/ci.yml)** (`permissions: contents: read`): runs on push to `main` and PRs. Installs `templ` `v0.3.1118` and verifies zero drift on `*_templ.go`, checks `gofmt`, runs `go vet ./...`, `go test -race ./...`, `CGO_ENABLED=0 go build`, and `docker build -t onepace-debrid:ci .`.
- **[`.github/workflows/scrape.yml`](../.github/workflows/scrape.yml)** (`permissions: contents: read, deployments: write`): runs every 6 hours (`0 */6 * * *`) and on `workflow_dispatch`. Checks out `one-pace/one-pace-public-subtitles` with `persist-credentials: false`, sets up Go `1.26` and FFmpeg, caches `cache/`, runs `go run ./cmd/onepace scrape` using `secrets.GOOGLE_API_KEY`, assembles `dist-pages/` (requiring `version.json`, `data/index.json`, `meta/series/onepace.json`, plus `catalog/`, optional `static/`, and `cf-pages/{_headers,index.html}`), deploys via Cloudflare Pages Direct Upload (`cloudflare/wrangler-action@v3`) when `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` are set (otherwise logs a notice), and optionally triggers `POST $RELOAD_URL` passing `Authorization: Bearer $ADMIN_RELOAD_TOKEN` via `stdin` (`curl -H @-`).
- **[`.github/workflows/release-version.yml`](../.github/workflows/release-version.yml)** (`permissions: contents: write, packages: write`): runs on push to `main` touching [`VERSION`](../VERSION) (currently `v0.2.0`) and on `workflow_dispatch`. Validates `VERSION` matches `HEAD:VERSION` and semver format, builds and pushes multi-arch (`linux/amd64,linux/arm64`) `ghcr.io/<owner>/<repo>:<version>` with `VERSION` build-arg, creates/verifies the annotated git tag, publishes a GitHub Release, and promotes `:latest` for stable `vX.Y.Z` releases matching `main`.

### Secrets

For `scrape.yml` setup, see [SELF-HOSTING.md](./SELF-HOSTING.md#setting-up-your-own-scraper--cloudflare-pages-feed):

- **`GOOGLE_API_KEY`**: Enable Google Sheets API, then **APIs & Services → Credentials → `+ Create Credentials` → `API key`** (skip/cancel the "Which API / User data / Application data" wizard), restricted to Google Sheets API.
- **`CLOUDFLARE_API_TOKEN`**: Profile → **API Tokens → Create Token → Start from scratch → Start with an Account policy** → **`Developer Platform → Cloudflare Pages → Edit`** (add User policy `User Details → Read` only on Wrangler code `10000`).
- **`CLOUDFLARE_ACCOUNT_ID`**: Dashboard → **Workers & Pages → Account Details**.
- **`RELOAD_URL` + `ADMIN_RELOAD_TOKEN`** *(optional)*: Instant `POST /admin/reload` webhook after deploy.

## Reverse-Proxy HTTPS Checklist

- Terminate TLS at your reverse proxy (Caddy/Nginx/Cloudflare/Fly) and set `PUBLIC_URL` (e.g. `https://onepace.example.com`) so subtitle URLs always use the canonical origin.
- Keep `TRUST_PROXY=true` **only** behind a proxy that strips/overwrites client-supplied `X-Forwarded-*` headers; otherwise set `TRUST_PROXY=false` to prevent IP/host spoofing.
- Generate and set `CONFIG_SECRET` via `openssl rand -base64 32` so config tokens use AES-256-GCM (`v1e.`) instead of unencrypted `v1p.` dev tokens.
- Optionally set `ADDON_PASSWORD` to gate `/configure` generation and HMAC-sign `/c/{token}/*` routes, and `ADMIN_RELOAD_TOKEN` if using `scrape.yml`'s reload webhook.
