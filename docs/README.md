# `onepace-debrid` Documentation

## Current Status

**`v0.3.1` live** at [`https://onepace.vasujain.me`](https://onepace.vasujain.me) with static catalog & assets hosted on Cloudflare Pages at [`https://onepace-data.vasujain.me`](https://onepace-data.vasujain.me) (`one-pace-logo.svg`, `CORS *`).

Single Go `1.26.0` binary (`onepace` with `serve`, `scrape`, `version`), `chi/v5`, `templ v0.3.1118`, vendored `htmx v2.0.4`, zero database, zero Node/npm build, stateless `internal/security` config tokens (`v1e.` AES-256-GCM + HMAC-SHA256), 5-source `internal/scraper` pipeline (Google Sheets, `onepace.net/en/releases/rss.xml`, `onepace.net/en/watch` Pixeldrain IDs via incremental `cache/pixeldrain.json`, TVMaze anime `id=1505` with **475/475** thumbnails, and `one-pace/one-pace-public-subtitles` with `20 MiB` post-strip cap), ordered **`TorBox → Pixeldrain ([PD]) → P2P`** stream tiers, per-resource manifest `idPrefixes` (`meta: ["onepace"]`, `stream:` 37 arc prefixes), empty-body `302` redirect on `/play`, lock-free `atomic.Pointer` catalog `Store`, embedded `caching.mp4`, Grand Line configure UI (`internal/configure`), `17 MB` non-root Docker image, 6-hour scrape/Pages workflow, and compiled-router E2E tests (`internal/addon/e2e_test.go`).

Real-device Stremio (Desktop/Android/Web/iOS) and Nuvio playback remain manual checks in [QA-CHECKLIST.md](./QA-CHECKLIST.md).

## Index

- [../README.md](../README.md) — User-facing overview, credits, hosted instance install, screenshots, and doc links.
- [SELF-HOSTING.md](./SELF-HOSTING.md) — Docker/GHCR self-hosting, Docker Compose, catalog mounts, and `VERSION`-based releases.
- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker (11/11 `[x]`).
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions, request lifecycle, route table, and component status.
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD` (strict base64 HMAC), TorBox CDN `?token=` live finding, redaction, and HTTP/container controls.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — End-to-end scraper pipeline, live-upstream fixes, invariants, failure modes, and Live Parity v3 status.
- [OPERATIONS.md](./OPERATIONS.md) — `serve` & `scrape` environment variables, startup warnings, `SIGHUP` / `POST /admin/reload`, `task templ`, health check, Docker/Compose, GitHub Actions, and reverse-proxy HTTPS checklist.
- [CODEMAP.md](./CODEMAP.md) — Package and file map.
- [QA-CHECKLIST.md](./QA-CHECKLIST.md) — Manual Stremio (Desktop/Android/Web/iOS) and Nuvio smoke checks.
