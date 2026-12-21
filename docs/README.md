# `onepace-debrid` Documentation

## Current Status

**Slice 2.2 complete** — Repository scaffold, CLI entrypoint (`version` working; `serve` and `scrape` are stubs), core `env` / `logging` / `catalog` type contracts, seed JSON files, local tooling, stateless `internal/security` config tokens (AES-256-GCM + domain-separated HMAC-SHA256), the Slice 2.1 scraper ingest layer (Google Sheets, Nyaa, and pure-Go `.torrent` bencode parser/fetcher), and the Slice 2.2 One Pace RSS enrichment layer (`internal/scraper/rss.go`) are implemented. Subtitles, Kai gap-filling, scrape runner, TorBox client, HTTP server, `templ` + `htmx` UI, Docker, and CI workflows are **planned, not yet implemented**.

## Index

- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker.
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions and truth-first component status (implemented vs. planned).
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, secret isolation, and planned HTTP/debrid controls.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — Implemented Slice 2.1–2.2 ingest and RSS enrichment layers (Sheets, Nyaa, bencode/torrent, RSS) and planned subtitle, Kai, and runner stages.

## Planned Docs (Not Yet Created)

- `CODEMAP.md` (Slices 2.3–4.2) — Package and file map.
- `OPERATIONS.md` (Slices 4.1, 5.1) — Environment variables, reload lifecycle, Docker, and GitHub Actions.
- `QA-CHECKLIST.md` (Slice 5.2) — Manual Stremio and Nuvio smoke checks.
