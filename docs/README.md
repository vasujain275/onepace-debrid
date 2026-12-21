# `onepace-debrid` Documentation

## Current Status

**Slice 3.2 complete (Phase 3 complete)** — Repository scaffold, CLI entrypoint (`version` and `scrape` working; `serve` is a stub), core `env` / `logging` / `catalog` type contracts, seed JSON files, local tooling, stateless `internal/security` config tokens (AES-256-GCM + domain-separated HMAC-SHA256), the full `internal/scraper` pipeline (Google Sheets, Nyaa, pure-Go `.torrent` bencode parser/fetcher, One Pace RSS enrichment + extended cuts, `ffmpeg` ASS→SRT subtitle converter, Kai gap-filler, and atomic scrape runner), the `internal/debrid` layer (`Provider` interface, `infoHash`-keyed TTL cache, 5-step `MatchFile`, and TorBox REST v1 client with `requestdl?redirect=false` and key-scrubbed errors), the lock-free `atomic.Pointer` catalog snapshot `Store` (`internal/catalog/store.go`), and the embedded `caching.mp4` status video (`internal/assets`) are implemented. HTTP server, `SIGHUP`/`/admin/reload` triggers, middleware, addon routes, `templ` + `htmx` UI, Docker, CI workflows, and E2E/QA docs are **planned, not yet implemented**.

## Index

- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker.
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions and truth-first component status (implemented vs. planned).
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, TorBox/cache secret isolation, and planned HTTP controls.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — End-to-end scraper pipeline (Sheets, Nyaa, bencode/torrent, RSS, subtitles, Kai, runner, CLI), invariants, failure modes, and parity status.
- [CODEMAP.md](./CODEMAP.md) — Package and file map covering implemented code through Slice 3.2 and planned packages.

## Planned Docs (Not Yet Created)

- `OPERATIONS.md` (Slices 4.1, 5.1) — Environment variables, reload lifecycle, Docker, and GitHub Actions.
- `QA-CHECKLIST.md` (Slice 5.2) — Manual Stremio and Nuvio smoke checks.
