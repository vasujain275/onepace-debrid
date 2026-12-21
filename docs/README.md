# `onepace-debrid` Documentation

## Current Status

**Slice 4.1 complete** — Repository scaffold, CLI entrypoint (`version`, `scrape`, and `serve` all working), core `env` / `logging` / `catalog` type contracts, seed JSON files, local tooling, stateless `internal/security` config tokens (AES-256-GCM + domain-separated HMAC-SHA256), the full `internal/scraper` pipeline (Google Sheets, Nyaa, pure-Go `.torrent` bencode parser/fetcher, One Pace RSS enrichment + extended cuts, `ffmpeg` ASS→SRT converter, Kai gap-filler, and atomic scrape runner), the `internal/debrid` layer (`Provider` interface, `infoHash`-keyed TTL cache, 5-step `MatchFile`, and TorBox REST v1 client with `requestdl?redirect=false` and key-scrubbed errors), the lock-free `atomic.Pointer` catalog snapshot `Store` (`internal/catalog/store.go`), the embedded `caching.mp4` status video (`internal/assets`), the HTTP middleware layer (`internal/middleware`: CORS, `NoStoreNoReferrer`, redacted request logger, `ClientIP`, per-IP token-bucket `RateLimiter`), the Stremio/Nuvio addon server (`internal/addon`: manifest, catalog, meta, streams, lazy `/play`, `/static/*`, `/assets/caching.mp4`, `/healthz`, `POST /admin/reload`), and `cmd/onepace/api.go` (`SIGHUP` reload, `CONFIG_SECRET` startup warning, `30s` graceful shutdown) are implemented. The `templ` + `htmx` configure UI (Slice 4.2), Docker/Compose/CI workflows (Slice 5.1), and E2E/QA docs (Slice 5.2) are **planned, not yet implemented**.

## Index

- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker.
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions, request lifecycle, route table, and component status.
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, TorBox/cache isolation, implemented HTTP controls, and planned configure-UI guards.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — End-to-end scraper pipeline (Sheets, Nyaa, bencode/torrent, RSS, subtitles, Kai, runner, CLI), invariants, failure modes, and parity status.
- [OPERATIONS.md](./OPERATIONS.md) — `serve` & `scrape` environment variables, startup warnings, `SIGHUP` / `POST /admin/reload`, health check, and planned Docker/CI.
- [CODEMAP.md](./CODEMAP.md) — Package and file map covering implemented code through Slice 4.1 and planned packages.

## Planned Docs (Not Yet Created)

- `QA-CHECKLIST.md` (Slice 5.2) — Manual Stremio and Nuvio smoke checks.
