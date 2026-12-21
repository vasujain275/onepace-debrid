# `onepace-debrid` Documentation

## Current Status

**Slice 1.1 complete** — Repository scaffold, CLI entrypoint (`version` working; `serve` and `scrape` are stubs), core `env` / `logging` / `catalog` type contracts, seed JSON files, and local tooling are implemented. All other components (security tokens, scraper, TorBox client, HTTP server, `templ` + `htmx` UI, Docker, and CI workflows) are **planned, not yet implemented**.

## Index

- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker.
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions and truth-first component status (implemented vs. planned).

## Planned Docs (Not Yet Created)

- `SECURITY.md` (Slice 1.2) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, and TorBox key isolation.
- `DATA-PIPELINE.md` (Slices 2.1–2.3) — Google Sheets, Nyaa, torrent parsing, RSS enrichment, subtitles, and Kai fallback.
- `CODEMAP.md` (Slices 2.3–4.2) — Package and file map.
- `OPERATIONS.md` (Slices 4.1, 5.1) — Environment variables, reload lifecycle, Docker, and GitHub Actions.
- `QA-CHECKLIST.md` (Slice 5.2) — Manual Stremio and Nuvio smoke checks.
