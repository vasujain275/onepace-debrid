# `onepace-debrid` Documentation

## Current Status

**Slice 4.2 complete** (plus live-upstream scraper fix) — Repository scaffold, CLI entrypoint (`version`, `scrape`, `serve`), core `env` / `logging` / `catalog` contracts, seed JSON files, local tooling (`task templ`), stateless `internal/security` config tokens (AES-256-GCM + domain-separated HMAC-SHA256), the full `internal/scraper` pipeline (Live Parity v3 verified: 474 episodes — 472 One Pace + 2 Kai, 472/472 RSS-enriched, 12 Extended Cuts), the `internal/debrid` layer (`Provider`, `infoHash`-keyed TTL cache, 5-step `MatchFile`, TorBox REST v1 client with `requestdl?redirect=false`), the lock-free `atomic.Pointer` catalog snapshot `Store`, embedded `caching.mp4`, `internal/middleware`, the Stremio/Nuvio addon server (`internal/addon`), `cmd/onepace/api.go` (`TRUST_PROXY=true`, `RATE_LIMIT_PLAY_RPM=60`, `RATE_LIMIT_CONFIGURE_RPM=20`, `SIGHUP` reload, `30s` graceful shutdown), and the One Piece Grand Line `templ` + vendored `htmx` configure UI (`internal/configure`, zero external CDNs) are implemented. Docker/Compose/CI workflows (Slice 5.1) and E2E/QA docs (Slice 5.2) are **planned, not yet implemented**.

## Index

- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker.
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions, request lifecycle, route table, and component status.
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD`, TorBox/cache isolation, and addon/configure HTTP controls.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — End-to-end scraper pipeline, live-upstream fixes, invariants, failure modes, and Live Parity v3 status.
- [OPERATIONS.md](./OPERATIONS.md) — `serve` & `scrape` environment variables, startup warnings, `SIGHUP` / `POST /admin/reload`, `task templ`, health check, and planned Docker/CI.
- [CODEMAP.md](./CODEMAP.md) — Package and file map covering implemented code through Slice 4.2 and planned packages.

## Planned Docs (Not Yet Created)

- `QA-CHECKLIST.md` (Slice 5.2) — Manual Stremio and Nuvio smoke checks.
