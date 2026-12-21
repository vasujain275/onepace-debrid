# onepace-debrid

Self-hosted Stremio and Nuvio addon for **One Pace** (plus **One Piece Kai** gap-fill episodes and **Extended Cut** variants) with optional per-user **TorBox** debrid streaming and keyless **P2P** fallback.

- **Single Go binary (`onepace`):** `serve`, `scrape`, and `version` subcommands — Go `1.26.0`, `chi/v5`, `templ v0.3.1118`, vendored `htmx v2.0.4`.
- **Zero database, zero Node/npm build:** Serves immutable JSON snapshots (`data/`, `meta/`, `catalog/`) behind `atomic.Pointer` with zero-downtime `SIGHUP` or `POST /admin/reload` reloads.
- **Tiny footprint:** `17 MB` static Docker image (`golang:1.26-alpine` → `alpine:3.21`, non-root UID `10001`, no `ffmpeg` or `GOOGLE_API_KEY` at runtime), **`6.852 MiB` idle RSS** with 474 episodes loaded.
- **Stateless multi-user security:** Per-user config lives inside `/c/{token}/...` (optional `CONFIG_SECRET` AES-256-GCM encryption + optional `ADDON_PASSWORD` HMAC-SHA256 signing). No server-side `TORBOX_API_KEY`.
- **Manifest ID:** `dev.vasujain.onepace-debrid` (does not collide with upstream `sh.arl.onepace-stremio`).

---

## Features

- **474-episode live-parity catalog:** 472 One Pace + 2 One Piece Kai gap-fill episodes, 472/472 RSS-enriched, 12 Extended Cut variants (`regular` + `extended` streams), 21/21 Arabasta titles/overviews, 8/8 `WA_5..12` (verified live with `GOOGLE_API_KEY` and `SUBTITLES_DIR=/nonexistent`; 3 upstream CRC mismatches warned: `SK_14`, `PEN_5`, `PH_13`).
- **Lazy TorBox playback:** `/stream` checks cache status only (`[TB+]` cached, `[TB DL]` uncached when enabled) and never creates torrents while browsing. `/play` reuses or queues the torrent, redirects to embedded `caching.mp4` while downloading, and `302` redirects to the TorBox CDN URL once complete.
- **Optional P2P fallback:** Works keyless out of the box or with P2P fallback enabled alongside TorBox.
- **Grand Line Configure UI:** Embedded dark nautical `templ` + `htmx` interface at `/configure` (zero external JS/CSS/font CDNs) featuring 5 Straw Hat crew medallions (Luffy, Zoro, Nami, Sanji, Chopper), desktop watermarks, Thousand Sunny crest, live TorBox key check, and a Wanted-poster install card.

---

## Installing in Stremio & Nuvio

Open your instance's `/configure` page (e.g. `https://onepace.example.com/configure`), optionally enter your TorBox API key and preferences, and generate your install card:

- **Stremio (1-click):** Click **Install in Stremio** (`stremio://...` link).
- **Nuvio:** Copy the generated `https://.../c/{token}/manifest.json` URL and add it as an addon in Nuvio.

> **Nuvio warning:** Do **not** also configure TorBox inside Nuvio's native debrid settings when using this addon's TorBox stream URLs. Double-configuring can interfere with playback URLs and resolution.

*(If `ADDON_PASSWORD` is unset, keyless P2P users can also install the bare `/manifest.json` directly.)*

---

## Self-Hosting with Docker

```sh
cp .env.example .env
# Generate a 32-byte encryption key for v1e. AES-256-GCM config tokens:
openssl rand -base64 32
```

Set at minimum in `.env`:

```env
CONFIG_SECRET=<paste-32-byte-base64-key>
# Optional: gate /configure generation & HMAC-sign all /c/{token}/* URLs
ADDON_PASSWORD=
# Optional: enable authenticated POST /admin/reload
ADMIN_RELOAD_TOKEN=
# Optional: canonical base URL behind a reverse proxy
PUBLIC_URL=https://onepace.example.com
```

> **Fresh clone prerequisite:** `data/index.json` and `meta/series/onepace.json` are not yet committed in the repository. Before `docker compose up -d --build` will serve `/healthz`, run `onepace scrape` (see [Scraping & Subtitles](#scraping--subtitles)), wait for `.github/workflows/scrape.yml` to commit them, or mount pre-generated `data/` and `meta/` read-only.

Build and run:

```sh
docker compose up -d --build
curl -fsS http://127.0.0.1:8080/healthz
```

`docker-compose.yaml` binds port `8080`, runs as UID `10001`, and includes commented bind mounts if you want to mount updated `data/`, `meta/`, `catalog/`, and `static/` artifacts read-only from the host.

> **Privacy note:** TorBox's `requestdl?redirect=false` returns signed CDN URLs (`https://nexus-*.tb-cdn.{pw,st}/...?token=<USER_API_KEY>`) that require `?token=` to stream (`206` with it, `400` without it). Serve behind HTTPS and never expose raw `/c/{token}/...` links or client redirect URLs publicly. Server logs, errors, and config tokens strictly redact secrets; `302` responses include `Cache-Control: no-store` and `Referrer-Policy: no-referrer`.

See [docs/OPERATIONS.md](docs/OPERATIONS.md) for all environment variables, reverse-proxy HTTPS setup, `SIGHUP`, and `POST /admin/reload`.

---

## Scraping & Subtitles

`onepace scrape` is **not** required inside the serving container. It runs automatically every hour via [`.github/workflows/scrape.yml`](.github/workflows/scrape.yml), which checks out `one-pace/one-pace-public-subtitles`, installs `ffmpeg`, runs `go run ./cmd/onepace scrape`, commits changed artifacts, and optionally calls `RELOAD_URL` with `ADMIN_RELOAD_TOKEN`.

To run locally:

```sh
GOOGLE_API_KEY=<key> \
SUBTITLES_DIR=./scripts/subtitles/main/Release/Final\ Subs \
RSS_ENABLED=true \
go run ./cmd/onepace scrape
```

- Live `.ass` → `.srt` subtitle conversion requires `ffmpeg` and a local checkout of [`one-pace/one-pace-public-subtitles`](https://github.com/one-pace/one-pace-public-subtitles) at `SUBTITLES_DIR` (if absent, scraping still succeeds without generated `.srt` files).
- One Pace RSS enrichment (`https://onepace.net/en/releases/rss.xml`) gracefully degrades with a warning on upstream errors or format drift.

---

## Local Development & Verification

```sh
task templ                    # Regenerate *_templ.go when editing templates
go run ./cmd/onepace serve    # Start HTTP server (reads .env if present)
go run ./cmd/onepace version  # Print build version
go test -race ./...           # Unit tests + compiled-router E2E suite
go build -o bin/onepace ./cmd/onepace
```

---

## Verification Status (v1.0)

- **Automated E2E suite ([`internal/addon/e2e_test.go`](internal/addon/e2e_test.go)):** 7 `TestE2E*` functions (12 leaf cases) covering keyless mode, cached/reuse playback, uncached→`caching.mp4`→completed, cached-only fallback, Extended Cut variants, `ADDON_PASSWORD`, `CONFIG_SECRET` (`v1e.`), concurrent `/play` + `/admin/reload` under `-race`, and combined route coexistence.
- **Live TorBox E2E (`allow_uncached=false`, zero secret leaks):** `VerifyKey` `200`, `v1e.` token, `RO_1` `[TB+]` + `[P2P]`, `WA_62` regular + extended cut (4 streams), `PEN_7` Kai, `/play/RO_1?variant=regular` → `302` (`nexus-290.weur.tb-cdn.st`, `no-store`/`no-referrer`, non-`/requestdl`) → `206 Partial Content` (16 real bytes, `Accept-Ranges: bytes`), server logs with `0` keys / `0` raw tokens / `/c/[REDACTED]`.
- **Browser UI QA:** Verified desktop (`1280×800`) and mobile (`375×812`) with 0 console errors, 0 failed requests, and 0 horizontal overflow.
- **Manual client playback:** Stremio (Desktop/Android/Web/iOS) and Nuvio real-device playback have **not** been tested here — track them in [docs/QA-CHECKLIST.md](docs/QA-CHECKLIST.md).

---

## Documentation

- [docs/README.md](docs/README.md) — Documentation index
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — Architecture & route table
- [docs/SECURITY.md](docs/SECURITY.md) — Token format, HMAC, redaction & TorBox CDN findings
- [docs/DATA-PIPELINE.md](docs/DATA-PIPELINE.md) — Scraper pipeline, RSS enrichment & parity notes
- [docs/OPERATIONS.md](docs/OPERATIONS.md) — Configuration, Docker, CI/CD & reload operations
- [docs/CODEMAP.md](docs/CODEMAP.md) — Package & file map
- [docs/QA-CHECKLIST.md](docs/QA-CHECKLIST.md) — Manual Stremio & Nuvio smoke checks

---

## Credits

- **One Pace volunteer team** — editing, subtitling, releases, and `one-pace/one-pace-public-subtitles`.
- Upstream addon inspirations and prior art: **`au2001`**, **`fedew04`**, and **`roshank231`**.
