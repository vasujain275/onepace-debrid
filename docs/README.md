# `onepace-debrid` Documentation

## Current Status

**Slice 2.3 complete (Phase 2 complete)** — Repository scaffold, CLI entrypoint (`version` and `scrape` working; `serve` is a stub), core `env` / `logging` / `catalog` type contracts, seed JSON files, local tooling, stateless `internal/security` config tokens (AES-256-GCM + domain-separated HMAC-SHA256), and the full `internal/scraper` pipeline (Google Sheets, Nyaa, pure-Go `.torrent` bencode parser/fetcher, One Pace RSS enrichment + extended cuts, `ffmpeg` ASS→SRT subtitle converter, Kai gap-filler, and atomic scrape runner) are implemented. TorBox client, in-memory snapshot store, HTTP server, `templ` + `htmx` UI, Docker, and CI workflows are **planned, not yet implemented**.

## Index

- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker.
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions and truth-first component status (implemented vs. planned).
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, secret isolation, and planned HTTP/debrid controls.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — End-to-end scraper pipeline (Sheets, Nyaa, bencode/torrent, RSS, subtitles, Kai, runner, CLI), invariants, failure modes, and parity status.
- [CODEMAP.md](./CODEMAP.md) — Package and file map covering implemented code through Slice 2.3 and planned packages.

## Planned Docs (Not Yet Created)

- `OPERATIONS.md` (Slices 4.1, 5.1) — Environment variables, reload lifecycle, Docker, and GitHub Actions.
- `QA-CHECKLIST.md` (Slice 5.2) — Manual Stremio and Nuvio smoke checks.
